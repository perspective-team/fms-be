package worker

import (
	"context"
	"time"

	"github.com/perspective-team/fms-be/internal/alert"
	"github.com/perspective-team/fms-be/internal/breakdown"
	"github.com/perspective-team/fms-be/internal/dbwriter"
	"github.com/perspective-team/fms-be/internal/jsmath"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/realtime"
)

const (
	breakdownResolved = "resolved"
	evAlert           = "alert"
	evOperatorChanged = "operator_changed"
	roleMaintenance   = "maintenance"
)

// BreakdownUpdated is the `breakdown_updated` UI event data (literal order of W:processor.ts:795).
type BreakdownUpdated struct {
	ID     int64  `json:"id"`
	UnitID string `json:"unitId"`
	Status string `json:"status"`
}

func (p *Processor) publishBreakdown(ctx context.Context, id int64, unitID, status string) {
	p.publishAfterCommit(ctx, realtime.Event{
		Type: "breakdown_updated",
		Data: BreakdownUpdated{ID: id, UnitID: unitID, Status: status},
	}, unitID)
}

// breakdownID is `e.breakdownId ?? latestOpenBreakdownId(sql, unitId)`.
func breakdownID(ctx context.Context, db dbwriter.DB, given *int64, unitID string) (*int64, error) {
	if given != nil {
		return given, nil
	}
	return breakdown.LatestOpenID(ctx, db, unitID)
}

// onBreakdown: a breakdown reported from the tablet (W:processor.ts:1072).
func (p *Processor) onBreakdown(e realtime.OpsBreakdownReported, ts int64) {
	u := p.units[e.UnitID]
	if u == nil {
		return
	}
	lon, lat := float64(u.Lon), float64(u.Lat)
	if e.Lon != nil {
		lon = *e.Lon
	}
	if e.Lat != nil {
		lat = *e.Lat
	}
	label := p.sc.Locator.Describe(lon, lat).Label
	opID := p.operatorFor(u.ID, ts)
	u.OpStatus, u.OpReason, u.OpSource = mining.StatusBreakdown, nil, sourceTablet
	u.BdEngineS = num(0)
	hm := numVal(u.Hm)
	p.transition(u, ts, mining.StatusBreakdown, nil, u.Activity, sourceTablet)
	unitID := u.ID
	p.w.Enqueue("breakdown", func(ctx context.Context, db dbwriter.DB) error {
		cat, err := breakdownCategory(ctx, db, e.CategoryCode)
		if err != nil {
			return err
		}
		id := e.BreakdownID
		if id == nil {
			if id, err = breakdown.Insert(ctx, db, breakdown.New{
				UnitID: unitID, OperatorID: opID, CategoryCode: e.CategoryCode, Description: e.Note, Source: sourceTablet,
				LocationLabel: &label, Lon: &lon, Lat: &lat, ReportedAt: time.UnixMilli(ts), HM: hm,
			}); err != nil {
				return err
			}
		}
		// the unit already has an open breakdown: that one already has its alert
		if id == nil {
			return nil
		}
		roles := []string{roleDispatcher, roleMaintenance}
		name := e.CategoryCode
		if cat != nil {
			name = cat.Name
			if cat.SafetyAlert {
				roles = append(roles, "safety")
			}
		}
		msg := "Dilaporkan dari tablet operator. Tugaskan mekanik dari papan Breakdown."
		if e.Note != nil {
			msg = *e.Note
		}
		a, err := alert.Insert(ctx, db, alert.New{
			Type: "breakdown", Severity: sevCritical, UnitID: &unitID, RefTable: ptr("breakdown"), RefID: id,
			Title: unitID + " breakdown: " + name, Message: &msg, LocationLabel: &label, Lon: &lon, Lat: &lat,
			TargetRoles: roles, CreatedAt: time.UnixMilli(ts), Actor: e.Actor,
			Payload: marshalPayload(struct {
				CategoryCode string  `json:"categoryCode"`
				OperatorID   *string `json:"operatorId"`
			}{e.CategoryCode, opID}),
		})
		if err != nil {
			return err
		}
		p.publishAfterCommit(ctx, realtime.Event{Type: evAlert, Data: a}, unitID)
		p.publishBreakdown(ctx, *id, unitID, "reported")
		return nil
	})
}

// onBreakdownUpdated: a stage of the repair, or the end of it (W:processor.ts:781).
func (p *Processor) onBreakdownUpdated(e realtime.OpsBreakdownUpdated, ts int64) {
	u := p.units[e.UnitID]
	if u == nil {
		return
	}
	at := time.UnixMilli(ts)
	if e.Status != breakdownResolved {
		// a stage in between (for example the mechanic arrived: in repair); published even when nothing matched
		p.w.Enqueue("breakdown-stage", func(ctx context.Context, db dbwriter.DB) error {
			id, err := breakdownID(ctx, db, e.BreakdownID, e.UnitID)
			if err != nil || id == nil {
				return err
			}
			if err := breakdownStage(ctx, db, *id, e.Status, at); err != nil {
				return err
			}
			p.publishBreakdown(ctx, *id, e.UnitID, e.Status)
			return nil
		})
		return
	}
	engine := breakdown.Engine{HM: numVal(u.Hm)}
	if u.BdEngineS != nil {
		engine.EngineSeconds = ptr(int32(jsmath.Round(float64(*u.BdEngineS))))
	}
	u.BdEngineS = nil
	p.w.Enqueue("breakdown-resolve", func(ctx context.Context, db dbwriter.DB) error {
		id, err := breakdownID(ctx, db, e.BreakdownID, e.UnitID)
		if err != nil || id == nil {
			return err
		}
		if err := breakdown.Resolve(ctx, db, *id, at, engine); err != nil {
			return err
		}
		list, err := alert.ResolveByRef(ctx, db, "breakdown", *id, at, e.Actor)
		if err != nil {
			return err
		}
		p.publishAlertUpdates(ctx, list)
		p.publishBreakdown(ctx, *id, e.UnitID, breakdownResolved)
		return nil
	})
	u.ControlAt = &ts
	if u.OpStatus == mining.StatusBreakdown {
		// a tablet unit waits for Mulai kerja (S06), a held unit stays without operator (S14), the others operate
		next := mining.StatusAfterRepair(truthy(u.SessionOperatorID.Val), u.NoOperator != nil && *u.NoOperator)
		u.OpSince = ts
		u.OpStatus, u.OpReason = next.Status, next.ReasonCode
		st, rs := effective(u, mining.StatusOperating, nil)
		p.transition(u, ts, st, rs, u.Activity, sourceTablet)
	}
}
