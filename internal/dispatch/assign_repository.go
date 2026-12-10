package dispatch

// SQL of the unit Assign (db/queries/dispatch_assign.sql): M:dispatch/dispatch.repository.ts cancelDeferredOrder,
// auditOrder, dumpingArea, truckPlacement, dumpingAreas and DB:assignments.ts pendingAssignFor.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/jackc/pgx/v5"

	"github.com/perspective-team/fms-be/internal/dbgen"
)

// Audit actions of the unit Assign.
const (
	auditUnitAssign       = "unit_assign"
	auditUnitAssignCancel = "unit_assign_cancel"
)

// cancelDeferredOrder cancels a next_dump/next_load that has not applied yet; nil when it already applied, was
// cancelled, or is another kind.
func cancelDeferredOrder(ctx context.Context, db DBTX, id int64) (*OrderDTO, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := dbgen.New(db).DispatchAssignCancelDeferred(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // nothing to cancel (old null)
	}
	if err != nil {
		return nil, fmt.Errorf("dispatch: cancel deferred order %d: %w", id, err)
	}
	o := toOrderDTO(dbgen.DispatchApiOrderRow(r))
	return &o, nil
}

// auditOrder writes the audit row of an Assign or its cancel; data is the JSON object.
func auditOrder(ctx context.Context, db DBTX, actor, action string, orderID int64, data []byte) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	err := dbgen.New(db).DispatchAssignAudit(ctx, dbgen.DispatchAssignAuditParams{
		Actor: &actor, Action: action, EntityID: strconv.FormatInt(orderID, 10), Data: data,
	})
	if err != nil {
		return fmt.Errorf("dispatch: audit %s of order %d: %w", action, orderID, err)
	}
	return nil
}

// dumpArea is a dumping area, active or not.
type dumpArea = dbgen.DispatchAssignDumpingAreaRow

// dumpingArea is the dumping area with the id; nil when there is none of type dumping.
func dumpingArea(ctx context.Context, db DBTX, id string) (*dumpArea, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := dbgen.New(db).DispatchAssignDumpingArea(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // no such dumping area (old null)
	}
	if err != nil {
		return nil, fmt.Errorf("dispatch: dumping area %s: %w", id, err)
	}
	return &r, nil
}

// placement is the truck's fleet now and the dumping area in force (its own Assign area, else the fleet's).
type placement struct{ FleetID, DumpGeofenceID *string }

// truckPlacement reads it; both nil when the truck has no open assignment.
func truckPlacement(ctx context.Context, db DBTX, unitID string) (placement, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := dbgen.New(db).DispatchAssignTruckPlacement(ctx, unitID)
	if errors.Is(err, pgx.ErrNoRows) {
		return placement{}, nil
	}
	if err != nil {
		return placement{}, fmt.Errorf("dispatch: placement of %s: %w", unitID, err)
	}
	p := placement{FleetID: r.FleetID, DumpGeofenceID: r.OwnDumpGeofenceID}
	if p.DumpGeofenceID == nil {
		p.DumpGeofenceID = r.FleetDumpGeofenceID
	}
	return p, nil
}

// AssignDumpDTO is a choice of the Assign dialog: an active dumping area joined to the road.
type AssignDumpDTO struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// dumpingAreas are the choices, by name; never nil.
func dumpingAreas(ctx context.Context, db DBTX) ([]AssignDumpDTO, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).DispatchAssignDumpingAreas(ctx)
	if err != nil {
		return nil, fmt.Errorf("dispatch: dumping areas: %w", err)
	}
	out := make([]AssignDumpDTO, len(rows))
	for i, r := range rows {
		out[i] = AssignDumpDTO(r)
	}
	return out, nil
}

// PendingAssign is an Assign order that has not applied yet (S:assignment.ts PendingAssign): dumpName for
// next_dump, loaderUnitId and fleetName for next_load.
type PendingAssign struct {
	ID           int64   `json:"id"`
	Kind         string  `json:"kind"`
	Status       string  `json:"status"`
	DumpName     *string `json:"dumpName"`
	LoaderUnitID *string `json:"loaderUnitId"`
	FleetName    *string `json:"fleetName"`
}

// pendingAssignFor is the newest next_dump/next_load of the unit still `sent` or `in_progress`; nil when none.
func pendingAssignFor(ctx context.Context, db DBTX, unitID string) (*PendingAssign, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := dbgen.New(db).DispatchAssignPending(ctx, unitID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // no pending Assign (old null)
	}
	if err != nil {
		return nil, fmt.Errorf("dispatch: pending assign of %s: %w", unitID, err)
	}
	// shortcut: a non-string value in target reads as null here, old passed it through; createOrder writes strings.
	var t struct {
		DumpName     *string `json:"dumpName"`
		LoaderUnitID *string `json:"loaderUnitId"`
		Label        *string `json:"label"`
	}
	_ = json.Unmarshal(r.Target, &t)
	return &PendingAssign{
		ID: r.ID, Kind: r.Kind, Status: r.Status, DumpName: t.DumpName, LoaderUnitID: t.LoaderUnitID, FleetName: t.Label,
	}, nil
}
