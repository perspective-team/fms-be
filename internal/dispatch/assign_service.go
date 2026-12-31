package dispatch

// Assign from the unit detail (dump truck): Next to dump/load, Loading/Dumping now, Cancel (M:dispatch/dispatch.service.ts
// assignTarget, cancelAssign, unitAssign).

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/siteclock"
	"github.com/perspective-team/fms-be/internal/unitops"
)

const opsOrderCancelled = "order_cancelled"

// assignTarget checks an Assign and returns the keys it adds to `target` (old assignTarget). Load: another active
// fleet (loaderUnitId, label = fleet name). Dump: an active dumping area joined to the road that is not the one in
// force (dumpGeofenceId, dumpName, dumpNode).
func (s *APIService) assignTarget(ctx context.Context, in CreateOrderInput, trucks []truckRow, loaded bool) (map[string]any, error) {
	isTruck := false
	for _, t := range trucks {
		isTruck = isTruck || t.ID == in.UnitID
	}
	if !isTruck {
		return nil, apperr.BadRequest(i18n.Tr(ctx, "Penugasan hanya untuk dump truck."))
	}
	place, err := truckPlacement(ctx, s.db, in.UnitID)
	if err != nil {
		return nil, err
	}
	if in.Kind == mining.OrderNextLoad || in.Kind == mining.OrderLoadNow {
		return s.loadTarget(ctx, in, place, loaded)
	}
	return s.dumpTarget(ctx, in, place, loaded)
}

// dumpTarget is the next_dump/dump_now half of assignTarget.
func (s *APIService) dumpTarget(ctx context.Context, in CreateOrderInput, place placement, loaded bool) (map[string]any, error) {
	if place.FleetID == nil {
		return nil, apperr.Conflict(i18n.Tr(ctx, "{0} belum punya fleet. Pindahkan ke fleet dulu.", in.UnitID))
	}
	id := ""
	if in.DumpGeofenceID != nil {
		id = *in.DumpGeofenceID
	}
	area, err := dumpingArea(ctx, s.db, id)
	if err != nil {
		return nil, err
	}
	if area == nil {
		return nil, apperr.NotFound(ctx, i18n.Tr(ctx, "Dumping point"))
	}
	if !area.IsActive || area.NodeID == nil || *area.NodeID == "" {
		return nil, apperr.Conflict(i18n.Tr(ctx, "{0} tidak aktif atau belum tersambung jalan. Pilih dumping point lain.", area.Name))
	}
	if place.DumpGeofenceID != nil && area.ID == *place.DumpGeofenceID {
		return nil, apperr.Conflict(i18n.Tr(ctx, "{0} sudah dumping ke {1}.", in.UnitID, area.Name))
	}
	if mining.AssignBlocked(in.Kind, loaded) == mining.AssignBlockedEmpty {
		return nil, apperr.New(apperr.CodeUnitEmpty, i18n.Tr(ctx, "Unit kosong. Pakai Next to dump."), nil)
	}
	return map[string]any{"dumpGeofenceId": area.ID, "dumpName": area.Name, "dumpNode": *area.NodeID}, nil
}

// loadTarget is the next_load/load_now half of assignTarget (the refine made FleetID non-nil).
func (s *APIService) loadTarget(ctx context.Context, in CreateOrderInput, place placement, loaded bool) (map[string]any, error) {
	if in.FleetID != nil && place.FleetID != nil && *in.FleetID == *place.FleetID {
		return nil, apperr.Conflict(i18n.Tr(ctx, "{0} sudah loading di fleet itu.", in.UnitID))
	}
	fleets, err := boardFleets(ctx, s.db)
	if err != nil {
		return nil, err
	}
	var fl *fleetBoardRow
	for i := range fleets {
		if in.FleetID != nil && fleets[i].ID == *in.FleetID {
			fl = &fleets[i]
			break
		}
	}
	if fl == nil {
		return nil, apperr.NotFound(ctx, "Fleet")
	}
	if !fl.IsActive {
		return nil, apperr.Conflict(i18n.Tr(ctx, "{0} belum aktif. Aktifkan fleet dulu.", fl.Name))
	}
	if mining.AssignBlocked(in.Kind, loaded) == mining.AssignBlockedLoaded {
		return nil, apperr.New(apperr.CodeUnitLoaded, i18n.Tr(ctx, "Unit masih bermuatan. Dumping dulu atau pakai Next to load."), nil)
	}
	return map[string]any{"label": fl.Name}, nil
}

// cancelAudit is the `data` of the unit_assign_cancel audit row (old `{ unitId, kind, target }`).
type cancelAudit struct {
	UnitID string          `json:"unitId"`
	Kind   string          `json:"kind"`
	Target json.RawMessage `json:"target"`
}

// CancelAssign cancels a next_dump/next_load that has not applied yet (the "Menunggu ..." line of the unit detail):
// the row and its audit in one transaction, then after the commit the worker (ops order_cancelled), the board and the
// tablet (order_updated cancelled) and the simulator (cancel_order). 409 when it applied or was cancelled already, or
// is another kind (old cancelAssign).
func (s *APIService) CancelAssign(ctx context.Context, id int64, actor string) (OrderDTO, error) {
	var o *OrderDTO
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var err error
		if o, err = cancelDeferredOrder(ctx, tx, id); err != nil || o == nil {
			return err
		}
		target := o.Target.raw
		if len(target) == 0 {
			target = []byte("null")
		}
		data, err := jsjson.Marshal(cancelAudit{UnitID: o.UnitID, Kind: o.Kind, Target: target})
		if err != nil {
			return fmt.Errorf("dispatch: audit data of order %d: %w", id, err)
		}
		return auditOrder(ctx, tx, actor, auditUnitAssignCancel, id, data)
	})
	if err != nil {
		return OrderDTO{}, err
	}
	if o == nil {
		return OrderDTO{}, apperr.Conflict(i18n.Tr(ctx, "Penugasan ini sudah berlaku atau sudah dibatalkan."))
	}
	return *o, AnnounceCancelled(context.WithoutCancel(ctx), s.rdb, o.ID, o.UnitID, actor, siteclock.Now(ctx, s.rdb))
}

// AnnounceCancelled tells everyone that a committed change cancelled an order, in the old order: the worker, the board
// and the unit's tablet, the simulator.
func AnnounceCancelled(ctx context.Context, rdb redis.Cmdable, id int64, unitID, actor string, at time.Time) error {
	err := unitops.PublishOps(ctx, rdb, realtime.OpsOrderCancelled{
		OpsBase: realtime.OpsBase{TS: jsjson.ISO(at), Actor: actor, Type: opsOrderCancelled}, UnitID: unitID, OrderID: id,
	})
	if err != nil {
		return fmt.Errorf("dispatch: order_cancelled %d: %w", id, err)
	}
	ev := realtime.Event{Type: eventOrderUpdate, Data: orderUpdate{ID: id, UnitID: unitID, Status: statusCancelled}}
	if err := realtime.Publish(ctx, rdb, ev, unitID); err != nil {
		return fmt.Errorf("dispatch: order_updated %d: %w", id, err)
	}
	if err := unitops.SendSimCancelOrder(ctx, rdb, unitID, id); err != nil {
		return fmt.Errorf("dispatch: cmd:sim cancel_order %d: %w", id, err)
	}
	return nil
}

// AssignFleetDTO is an active fleet the Assign dialog offers.
type AssignFleetDTO struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	LoadName     string `json:"loadName"`
	MaterialName string `json:"materialName"`
}

// UnitAssignDTO is the truck's assignment (fleet, dump in force, pending Assign) and the choices of the dialog.
type UnitAssignDTO struct {
	Assignment TabletAssignment `json:"assignment"`
	Dumps      []AssignDumpDTO  `json:"dumps"`
	Fleets     []AssignFleetDTO `json:"fleets"`
}

// UnitAssign is GET /api/dispatch/assign/{unitId} (old unitAssign). An unknown unit gets the empty assignment.
func (s *APIService) UnitAssign(ctx context.Context, unitID string) (UnitAssignDTO, error) {
	a, err := AssignmentFor(ctx, s.db, unitID)
	if err != nil {
		return UnitAssignDTO{}, err
	}
	dumps, err := dumpingAreas(ctx, s.db)
	if err != nil {
		return UnitAssignDTO{}, err
	}
	fleets, err := boardFleets(ctx, s.db)
	if err != nil {
		return UnitAssignDTO{}, err
	}
	out := UnitAssignDTO{Assignment: a, Dumps: dumps, Fleets: []AssignFleetDTO{}}
	for _, f := range fleets {
		if f.IsActive {
			out.Fleets = append(out.Fleets, AssignFleetDTO{ID: f.ID, Name: f.Name, LoadName: f.LoadName, MaterialName: f.MaterialName})
		}
	}
	return out, nil
}
