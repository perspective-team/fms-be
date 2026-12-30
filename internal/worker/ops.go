package worker

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/perspective-team/fms-be/internal/alert"
	"github.com/perspective-team/fms-be/internal/interp"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/opsession"
	"github.com/perspective-team/fms-be/internal/realtime"
)

// seenOpsMax caps the remembered ops keys; the oldest is dropped first.
const seenOpsMax = 5000

// reloadOps are reloads and evaluations: safe to repeat, not deduplicated (two changes while the sim clock is paused
// carry the same ts).
var reloadOps = map[string]bool{
	"shift_schedule_changed": true, "materials_changed": true, "units_changed": true, "fleet_changed": true,
	"geofence_changed": true, "road_changed": true, "rules_changed": true, "demo_reset": true,
	"suggestion_evaluate": true, "cycles_corrected": true,
}

func jsBool(b bool) string { return strconv.FormatBool(b) }

func jsStr(s *string) string {
	if s == nil {
		return jsNull
	}
	return *s
}

func jsInt(n *int64) string {
	if n == nil {
		return jsNull
	}
	return strconv.FormatInt(*n, 10)
}

// OpsDedupeExtra tells events of one type, unit and ts apart for the dedupe key: ts is the sim clock (whole
// seconds, frozen while paused), so two different events in one second must not look the same (#49).
func OpsDedupeExtra(e realtime.Ops) string {
	switch v := e.(type) {
	case realtime.OpsStatusSet:
		return string(v.Status) + ":" + jsStr(v.ReasonCode) + ":" + deref(v.EventID)
	case realtime.OpsBreakdownUpdated:
		return v.Status
	case realtime.OpsSimOperatorSession:
		return v.Action + ":" + v.OperatorID
	case realtime.OpsOperatorSession:
		return jsStr(v.OperatorID) + ":" + jsBool(v.Hold != nil && *v.Hold) + ":" + jsInt(v.SessionID)
	case realtime.OpsOrderAcked:
		return strconv.FormatInt(v.OrderID, 10)
	case realtime.OpsOrderCreated:
		return strconv.FormatInt(v.OrderID, 10)
	case realtime.OpsOrderCancelled:
		return strconv.FormatInt(v.OrderID, 10)
	case realtime.OpsWeatherChanged:
		return v.Condition
	case realtime.OpsFleetAssigned:
		return jsStr(v.FleetID)
	case realtime.OpsFleetChanged:
		return v.FleetID + ":" + jsBool(v.Active)
	case realtime.OpsSessionHMFilled:
		return strconv.FormatInt(v.SessionID, 10)
	}
	return ""
}

// opsUnitID is `'unitId' in e ? e.unitId : ”`.
func opsUnitID(e realtime.Ops) string {
	switch v := e.(type) {
	case realtime.OpsStatusSet:
		return v.UnitID
	case realtime.OpsBreakdownReported:
		return v.UnitID
	case realtime.OpsBreakdownUpdated:
		return v.UnitID
	case realtime.OpsOrderCreated:
		return v.UnitID
	case realtime.OpsOrderAcked:
		return v.UnitID
	case realtime.OpsOrderCancelled:
		return v.UnitID
	case realtime.OpsFleetAssigned:
		return v.UnitID
	case realtime.OpsRefuelRecorded:
		return v.UnitID
	case realtime.OpsOperatorSession:
		return v.UnitID
	case realtime.OpsSimOperatorSession:
		return v.UnitID
	case realtime.OpsSessionHMFilled:
		return v.UnitID
	case realtime.OpsUnitsChanged:
		return v.UnitID
	}
	return ""
}

func (p *Processor) markSeen(key string) {
	if _, ok := p.seenSet[key]; ok {
		return
	}
	p.seenSet[key] = struct{}{}
	p.seen = append(p.seen, key)
	if len(p.seen) > seenOpsMax {
		delete(p.seenSet, p.seen[0])
		p.seen = p.seen[1:]
	}
}

// alreadySeen makes ops idempotent: a source that sends again (simulator restart, retry) does not duplicate data.
func (p *Processor) alreadySeen(e realtime.Ops) bool {
	// ts is the sim clock text (whole seconds, frozen while paused): the event content must be in the key too
	key := e.OpsType() + "|" + opsUnitID(e) + "|" + e.RawTS() + "|" + OpsDedupeExtra(e)
	if _, ok := p.seenSet[key]; ok {
		return true
	}
	p.markSeen(key)
	return false
}

// HandleOps applies one ops event. Like the old handleOps a failure (a reload from the DB) is logged and the batch
// goes on; only a cancelled ctx is returned.
func (p *Processor) HandleOps(ctx context.Context, e realtime.Ops) error {
	if err := p.applyOps(ctx, e); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		p.log.Error("gagal memproses event ops", "err", err, "type", e.OpsType())
	}
	return nil
}

func (p *Processor) applyOps(ctx context.Context, e realtime.Ops) error {
	if p.lateSimStatus(e) {
		return nil
	}
	if !reloadOps[e.OpsType()] && p.alreadySeen(e) {
		return nil
	}
	ts := e.TSMs()
	if ts > p.Now {
		p.Now = ts
	}
	if done, err := p.applyDispatchReload(ctx, e, ts); done {
		return err
	}
	if done, err := p.applyReload(ctx, e); done {
		return err
	}
	p.applyUnitOps(e, ts) //nolint:contextcheck // Task 16 API: publishes with its own timeout
	return nil            // unknown types are ignored
}

// lateSimStatus is a status of the simulated operator that arrives after a tablet login: ignored before the dedupe, so it
// does not use up the key of the same status from the tablet.
func (p *Processor) lateSimStatus(e realtime.Ops) bool {
	v, ok := e.(realtime.OpsStatusSet)
	if !ok || v.Actor != "sim_operator" {
		return false
	}
	u := p.units[v.UnitID]
	return u != nil && truthy(u.SessionOperatorID.Val)
}

// applyUnitOps handles the unit and site events (W:processor.ts:777-885).
func (p *Processor) applyUnitOps(e realtime.Ops, ts int64) {
	switch v := e.(type) {
	case realtime.OpsStatusSet:
		p.setOpStatus(v.UnitID, mining.UnitStatus(v.Status), v.ReasonCode, v.Source, ts, v.Queued != nil && *v.Queued)
	case realtime.OpsBreakdownReported:
		p.onBreakdown(v, ts)
	case realtime.OpsBreakdownUpdated:
		p.onBreakdownUpdated(v, ts)
	case realtime.OpsFleetAssigned:
		p.onFleetAssigned(v)
	case realtime.OpsOrderCreated:
		// a new order replaces an Assign that is not in effect yet (the web already cancelled it in the DB)
		p.onOrderGone(v.UnitID, nil, &v.OrderID)
	case realtime.OpsOrderCancelled:
		p.onOrderGone(v.UnitID, &v.OrderID, nil)
	case realtime.OpsRefuelRecorded:
		p.onRefuel(v, ts)
	case realtime.OpsOrderAcked:
		p.onOrderAcked(v, ts)
	case realtime.OpsOperatorSession:
		p.onOperatorSession(v)
	case realtime.OpsSimOperatorSession:
		p.onSimSession(v, ts)
	case realtime.OpsSessionHMFilled:
		p.onSessionHMFilled(v, ts)
	case realtime.OpsWeatherChanged:
		p.onWeather(v, ts)
	}
}

func (p *Processor) onOrderGone(unitID string, orderID, keep *int64) {
	if p.dispatch != nil {
		p.dispatch.OnOrderGone(unitID, orderID, keep)
	}
}

// applyDispatchReload handles the reload and evaluation events that involve dispatch (W:processor.ts:846-860).
func (p *Processor) applyDispatchReload(ctx context.Context, e realtime.Ops, ts int64) (bool, error) {
	switch e.OpsType() {
	case "fleet_changed":
		if p.dispatch != nil {
			if err := p.dispatch.ReloadFleets(ctx); err != nil {
				return true, err
			}
		}
		// the load area material can change with the fleet settings
		return true, p.sc.ReloadGeofences(ctx, p.pool)
	case "suggestion_evaluate":
		if p.dispatch != nil {
			p.dispatch.ForceEvaluate()
			p.dispatch.Evaluate(ts)
		}
		return true, nil
	case "demo_reset":
		p.eachUnit(func(u *LiveUnit) { u.NoOperator = ptr(false) })
		if err := p.w.Flush(ctx, false); err != nil {
			return true, err
		}
		if p.dispatch != nil {
			if err := p.dispatch.ResetFromDB(ctx); err != nil {
				return true, err
			}
		}
		return true, p.sc.ReloadGeofences(ctx, p.pool)
	}
	return false, nil
}

// applyReload handles the site data reloads (W:processor.ts:886-907).
func (p *Processor) applyReload(ctx context.Context, e realtime.Ops) (bool, error) {
	switch e.OpsType() {
	case "road_changed":
		return true, p.reloadRoads(ctx)
	case "geofence_changed":
		return true, p.sc.ReloadGeofences(ctx, p.pool)
	case "rules_changed":
		if err := p.sc.ReloadRules(ctx, p.pool); err != nil {
			return true, err
		}
		p.it.AssignRulesInPlace(RulesFrom(p.sc.Cfg))
		p.resetTargetShift()
		return true, nil
	case "units_changed":
		return true, p.reloadUnits(ctx)
	case "cycles_corrected":
		// trips still queued must be counted too
		if err := p.w.Flush(ctx, false); err != nil {
			return true, err
		}
		s := p.shiftAt(p.Now)
		return true, p.LoadRitase(ctx, s.ShiftDate, string(s.Code))
	case "materials_changed":
		if err := p.sc.ReloadMaterials(ctx, p.pool); err != nil {
			return true, err
		}
		// a material new or activated mid-shift: the running shift target must be filled
		p.resetTargetShift()
		return true, nil
	case "shift_schedule_changed":
		// the web app already sent `cmd:sim shift_schedule`
		if p.opt.ReloadSchedule != nil {
			return true, p.opt.ReloadSchedule(ctx)
		}
		return true, nil
	}
	return false, nil
}

func (p *Processor) resetTargetShift() {
	if p.opt.ResetTargetShift != nil {
		p.opt.ResetTargetShift()
	}
}

// reloadRoads: like the old reloadRoads the interpreter gets the new roads and signs even when the locator build
// fails afterwards (sitectx keeps the new Roads and Signs then).
func (p *Processor) reloadRoads(ctx context.Context) error {
	err := p.sc.ReloadRoads(ctx, p.pool)
	p.it.SetRoads(interp.PrepareRoads(p.sc.Proj, RoadInputs(p.sc.Roads)))
	p.it.SetSpeedSigns(p.sc.Signs)
	return err
}

// SimCommandTablet is the `cmd:sim` tablet command (S:sim-command.ts, literal order of W:processor.ts:1034).
type SimCommandTablet struct {
	Cmd      string `json:"cmd"`
	UnitID   string `json:"unitId"`
	Attached bool   `json:"attached"`
	Hold     bool   `json:"hold"`
}

// operatorChanged publishes `operator_changed` on ui:events only (W:processor.ts:932).
func (p *Processor) operatorChanged(ctx context.Context, unitID, at string, op *opsession.OperatorChanged) {
	data := opsession.OperatorChanged{UnitID: unitID, At: at}
	if op != nil {
		data.OperatorID, data.OperatorName, data.SessionID = op.OperatorID, op.OperatorName, op.SessionID
	}
	p.publish(ctx, realtime.Event{Type: "operator_changed", Data: data}, "")
}

// OnSimSessionsClosed: sim sessions closed at the end of their shift (the simulator stopped) release the login and
// tell the UI (W:processor.ts:992).
func (p *Processor) OnSimSessionsClosed(list []opsession.OpenSession) {
	for _, s := range list {
		u := p.units[s.UnitID]
		if u != nil && u.SimOperatorID.Val != nil && *u.SimOperatorID.Val == s.OperatorID {
			u.SimOperatorID = defined[string](nil)
		}
		if u != nil && truthy(u.SessionOperatorID.Val) {
			continue
		}
		info, err := p.cal.ByDate(s.ShiftDate, s.ShiftCode)
		if err != nil {
			p.log.Error("shift sesi sim tidak dikenal", "err", err, "sessionId", s.ID)
			continue
		}
		p.operatorChanged(context.Background(), s.UnitID, jsjson.ISO(info.End), nil)
	}
}

// OnSessionsTimedOut: sessions just closed by timeout hold the unit without operator, Standby S07 (except a
// breakdown), ask the simulator to hold it and tell the dispatcher the end HM is missing (W:processor.ts:1006). One
// failing session does not stop the others.
func (p *Processor) OnSessionsTimedOut(ctx context.Context, list []opsession.TimedOut, at time.Time) error {
	for _, t := range list {
		if err := p.handleTimedOutSession(ctx, t.Session, at); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			p.log.Error("gagal memproses sesi timeout", "err", err, "sessionId", t.Session.ID, "unitId", t.Session.UnitID)
		}
	}
	return nil
}

func (p *Processor) handleTimedOutSession(ctx context.Context, s opsession.OpenSession, at time.Time) error {
	u := p.units[s.UnitID]
	// a login that came in after this session closed must not be overwritten with "no operator" (#48)
	if u != nil && (!truthy(u.SessionOperatorID.Val) || *u.SessionOperatorID.Val == s.OperatorID) {
		// mark first, so the next Standby interval is not recorded under the old operator
		u.applySessionEvent(nil, true)
		p.operatorChanged(ctx, u.ID, jsjson.ISO(at), nil)
		p.setOpStatus(u.ID, mining.StatusStandby, ptr(mining.NoOperatorReason), sourceTablet, at.UnixMilli(), false)
		cmd := SimCommandTablet{Cmd: "tablet", UnitID: u.ID, Attached: false, Hold: true}
		pctx, cancel := context.WithTimeout(ctx, publishTimeout)
		err := realtime.PublishSim(pctx, p.rdb, cmd)
		cancel()
		if err != nil {
			return fmt.Errorf("cmd:sim tablet %s: %w", u.ID, err)
		}
	}
	name, err := operatorFullName(ctx, p.pool, s.OperatorID)
	if err != nil {
		return err
	}
	info, err := p.cal.ByDate(s.ShiftDate, s.ShiftCode)
	if err != nil {
		return errors.Join(errors.New("shift sesi tidak dikenal"), err)
	}
	who := s.OperatorID
	if name != nil {
		who = *name
	}
	p.alert(alert.New{
		Type: "hm_missing", Severity: sevInfo, UnitID: ptr(s.UnitID), RefTable: ptr("operator_session"), RefID: ptr(s.ID),
		Title: "HM akhir " + s.UnitID + " belum diisi", Message: ptr(who + ", " + info.Name + " " + s.ShiftDate),
		TargetRoles: []string{roleDispatcher}, CreatedAt: at,
	})
	return nil
}
