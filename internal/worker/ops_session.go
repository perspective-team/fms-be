package worker

import (
	"context"
	"time"

	"github.com/perspective-team/fms-be/internal/alert"
	"github.com/perspective-team/fms-be/internal/dbwriter"
	"github.com/perspective-team/fms-be/internal/opsession"
	"github.com/perspective-team/fms-be/internal/realtime"
)

// onOperatorSession: a tablet login, or the unit released or held (W:processor.ts:862).
func (p *Processor) onOperatorSession(e realtime.OpsOperatorSession) {
	u := p.units[e.UnitID]
	if u == nil {
		return
	}
	u.applySessionEvent(e.OperatorID, e.Hold != nil && *e.Hold)
	// the web already closed this unit's sim session (replaced)
	u.SimOperatorID = defined[string](nil)
}

// onSessionHMFilled: the end HM of the session is in, its "HM akhir belum diisi" alert is done (W:processor.ts:872).
func (p *Processor) onSessionHMFilled(e realtime.OpsSessionHMFilled, ts int64) {
	p.w.Enqueue("hm-filled", func(ctx context.Context, db dbwriter.DB) error {
		list, err := alert.ResolveByRef(ctx, db, "operator_session", e.SessionID, time.UnixMilli(ts), e.Actor)
		if err != nil {
			return err
		}
		p.publishAlertUpdates(ctx, list)
		return nil
	})
}

func eqVal(s *string, v string) bool { return s != nil && *s == v }

// releaseSimOperator takes the operator of a sim login off every other unit it was on.
func (p *Processor) releaseSimOperator(u *LiveUnit, e realtime.OpsSimOperatorSession) {
	p.eachUnit(func(other *LiveUnit) {
		if other == u || !eqVal(other.SimOperatorID.Val, e.OperatorID) {
			return
		}
		other.SimOperatorID = defined[string](nil)
		p.operatorChanged(context.Background(), other.ID, e.RawTS(), nil)
	})
}

// onSimSession: a simulated operator logs in or out; the worker writes the `source = 'sim'` session. A unit held by a
// real tablet is ignored. The operator counts for the shift of the login; a replacement mid-shift opens a new status
// interval, and the operator's previous unit loses it (W:processor.ts onSimSession).
func (p *Processor) onSimSession(e realtime.OpsSimOperatorSession, ts int64) {
	u := p.units[e.UnitID]
	if u == nil {
		return
	}
	at := time.UnixMilli(ts)
	if e.Action == "login" {
		if truthy(u.SessionOperatorID.Val) {
			return
		}
		loginShift := shiftKey(p.shiftAt(ts))
		replaced := truthy(u.SimOperatorID.Val) && *u.SimOperatorID.Val != e.OperatorID && eqVal(u.SimShiftKey, loginShift)
		p.releaseSimOperator(u, e)
		u.SimOperatorID, u.SimShiftKey = defined(ptr(e.OperatorID)), &loginShift
		// a held unit the simulator releases at shift start is attributed to the roster again
		u.NoOperator = ptr(false)
		if replaced {
			u.LogShiftKey = "" // force a new interval in the name of the replacement
			p.transition(u, ts, u.Status, u.Reason, u.Activity, u.OpSource)
		}
		p.w.Enqueue("sim-session", func(ctx context.Context, db dbwriter.DB) error {
			s := p.shiftAt(ts)
			r, err := opsession.OpenSim(ctx, db, opsession.OpenSimParams{
				UnitID: e.UnitID, OperatorID: e.OperatorID, At: at, ShiftDate: s.ShiftDate, ShiftCode: s.Code,
			})
			if err != nil {
				return err
			}
			if r == nil {
				if eqVal(u.SimOperatorID.Val, e.OperatorID) {
					u.SimOperatorID = defined[string](nil)
				}
				return nil
			}
			if r.Created {
				p.publishAfterCommit(ctx, realtime.Event{Type: evOperatorChanged, Data: opsession.OperatorChanged{
					UnitID: e.UnitID, OperatorID: &e.OperatorID, OperatorName: &r.OperatorName, SessionID: &r.ID, At: e.RawTS(),
				}}, "")
			}
			return nil
		})
		return
	}
	if eqVal(u.SimOperatorID.Val, e.OperatorID) {
		u.SimOperatorID = defined[string](nil)
	}
	p.w.Enqueue("sim-session", func(ctx context.Context, db dbwriter.DB) error {
		closed, err := opsession.CloseSim(ctx, db, e.UnitID, e.OperatorID, at)
		if err != nil {
			return err
		}
		if closed != nil && !truthy(u.SessionOperatorID.Val) {
			p.publishAfterCommit(ctx, realtime.Event{
				Type: evOperatorChanged,
				Data: opsession.OperatorChanged{UnitID: e.UnitID, At: e.RawTS()},
			}, "")
		}
		return nil
	})
}
