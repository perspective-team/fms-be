// Package worker is the telemetry and ops processor of the worker (port of apps/worker/src/processor.ts and
// live-delta.ts): raw telemetry and ops events become derived rows (status log, zones, cycles, overspeed, idle, fuel,
// offline, breakdown) and UI events. Every DB write goes through the dbwriter queue. A Processor is used from one
// goroutine (stream batches and timer callbacks are serialised), so it holds no locks.
package worker

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/alert"
	"github.com/perspective-team/fms-be/internal/dbwriter"
	"github.com/perspective-team/fms-be/internal/detect"
	"github.com/perspective-team/fms-be/internal/dispatch"
	"github.com/perspective-team/fms-be/internal/geo"
	"github.com/perspective-team/fms-be/internal/interp"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/shift"
	"github.com/perspective-team/fms-be/internal/siteconfig"
	"github.com/perspective-team/fms-be/internal/sitectx"
	"github.com/perspective-team/fms-be/internal/statelog"
)

const (
	// publishTimeout bounds one PUBLISH (the old worker did not wait for it at all).
	publishTimeout = 5 * time.Second
	msPerS         = 1000
)

// Dispatcher is what the processor calls on the dispatch worker (W:dispatch.ts; internal/dispatch.Worker).
type Dispatcher interface {
	OnOrderAcked(orderID int64, unitID string, tsMs int64, operatorID *string)
	TrackArrival(unitID string, orderID int64, target geo.XY)
	OnPosition(unitID string, pos geo.XY, spdKmh float64, tsMs int64) bool
	OnCycle(unitID string, fleetID *string, tsMs int64)
	OnDumped(unitID string, c *detect.CycleRecord, sensorLoaded *bool)
	OnLoadState(unitID string, loaded bool, tsMs int64, front bool)
	OnOrderGone(unitID string, orderID, keep *int64)
	OnFacility(unitID, facility string, tsMs int64)
	ReloadFleets(ctx context.Context) error
	ResetFromDB(ctx context.Context) error
	ForceEvaluate()
	Evaluate(nowMs int64)
}

var _ Dispatcher = (*dispatch.Worker)(nil)

// Options are the processor settings and the hooks into packages the processor must not import.
type Options struct {
	// SaveIntervalS is the telemetry trail interval (TELEMETRY_SAVE_INTERVAL_S).
	SaveIntervalS float64
	Log           *slog.Logger
	// ResetTargetShift is the KPI resetTargetShift (rules_changed, materials_changed); nil does nothing.
	ResetTargetShift func()
	// ReloadSchedule is loadScheduleIntoProcess without notifying the simulator (shift_schedule_changed).
	ReloadSchedule func(ctx context.Context) error
}

// interpreter is the part of *interp.Interpreter the processor uses (tests stub it).
type interpreter interface {
	Process(s interp.Sample, unitID string, meta interp.UnitMeta) *interp.Interpretation
	Snapshot() interp.State
	Restore(s interp.State)
	SetRoads(roads []interp.RoadSegmentGeo)
	SetSpeedSigns(signs []geo.SpeedSign)
	AssignRulesInPlace(r interp.Rules)
}

type locEntry struct {
	lon, lat float64
	label    string
}

// Processor is the old Processor class.
type Processor struct {
	// Live: UI events are published only when caught up (not while replaying the warm-up buffer).
	Live bool
	// Now is the latest site time seen in telemetry or ops (epoch ms).
	Now int64

	sc       *sitectx.Ctx
	pool     *pgxpool.Pool
	rdb      redis.Cmdable
	w        *dbwriter.Writer
	cal      *shift.Calendar
	opt      Options
	log      *slog.Logger
	it       interpreter
	dispatch Dispatcher

	units    map[string]*LiveUnit
	order    []string // insertion order of units (JS Map)
	seen     []string
	seenSet  map[string]struct{}
	locCache map[string]locEntry
}

// NewProcessor builds the processor and its telemetry interpreter from the site context (dump points shared by
// reference, like the old Map).
func NewProcessor(sc *sitectx.Ctx, pool *pgxpool.Pool, rdb redis.Cmdable, w *dbwriter.Writer, cal *shift.Calendar,
	opt Options,
) *Processor {
	log := opt.Log
	if log == nil {
		log = slog.Default()
	}
	it := interp.New(sc.Proj, sc.Geofences, interp.PrepareRoads(sc.Proj, RoadInputs(sc.Roads)), sc.DumpPoints,
		RulesFrom(sc.Cfg))
	it.SetSpeedSigns(sc.Signs)
	return &Processor{
		sc: sc, pool: pool, rdb: rdb, w: w, cal: cal, opt: opt, log: log, it: it,
		units: map[string]*LiveUnit{}, seenSet: map[string]struct{}{}, locCache: map[string]locEntry{},
	}
}

// RulesFrom is the interpreter rules of a site config (W:context.ts:93).
func RulesFrom(c siteconfig.Config) interp.Rules {
	r := c.Rules
	ritase := interp.DefaultRules.Ritase
	if r.Ritase != nil {
		suspectIf := r.Ritase.SuspectIf // the old tracker held the whole rules.ritase object (W:context.ts:98)
		ritase = detect.CycleRules{
			MinLoadDwellS: r.Ritase.MinLoadDwellS, MinDumpDwellS: r.Ritase.MinDumpDwellS, MaxCycleMin: r.Ritase.MaxCycleMin,
			SuspectIf: &suspectIf,
		}
	}
	return interp.Rules{
		Overspeed: r.Overspeed.OverspeedRules,
		Idle: interp.IdleRules{
			IdleRules:             detect.IdleRules{MinMinutes: r.Idle.MinMinutes, MaxSpeedKmh: r.Idle.MaxSpeedKmh},
			ExcludedGeofenceTypes: r.Idle.ExcludedGeofenceTypes,
		},
		Queue:  interp.QueueRules{RadiusM: r.Queue.RadiusM, MaxSpeedKmh: r.Queue.MaxSpeedKmh},
		Ritase: ritase,
	}
}

// RoadInputs are the interpreter's road limits: active segments only (W:context.ts:221).
func RoadInputs(rows []sitectx.RoadRow) []interp.RoadInput {
	out := []interp.RoadInput{}
	for _, s := range rows {
		if s.IsActive {
			out = append(out, interp.RoadInput{
				ID: s.ID, Road: s.RoadCode, SpeedLimitKmh: s.SpeedLimitKmh, WidthM: s.WidthM, Coordinates: s.Coordinates,
			})
		}
	}
	return out
}

// SetDispatcher attaches the dispatch worker (main.ts sets proc.dispatch after both exist).
func (p *Processor) SetDispatcher(d Dispatcher) { p.dispatch = d }

func (p *Processor) setUnit(u *LiveUnit) {
	if _, ok := p.units[u.ID]; !ok {
		p.order = append(p.order, u.ID)
	}
	p.units[u.ID] = u
}

func (p *Processor) eachUnit(fn func(u *LiveUnit)) {
	for _, id := range p.order {
		fn(p.units[id])
	}
}

// Init builds the unit states from the saved state, else from the open status intervals (W:processor.ts:199).
// The interpreter restore runs here, once, before any telemetry.
func (p *Processor) Init(ctx context.Context, saved *State) error {
	openBy, err := p.openLogs(ctx)
	if err != nil {
		return err
	}
	savedBy := map[string]LiveUnit{}
	if saved != nil {
		for _, u := range saved.Units {
			savedBy[u.ID] = u
		}
	}
	p.sc.Units.Each(func(id string, info sitectx.UnitInfo) {
		o := openBy[id]
		base := freshUnit(info, o)
		if s, ok := savedBy[id]; ok {
			base = &s
		}
		base.HasOpenLog = o != nil
		p.setUnit(base)
	})
	if err := p.fillSimOperators(ctx); err != nil {
		return err
	}
	if saved != nil {
		p.it.Restore(saved.Interpreter)
		for _, k := range saved.SeenOps {
			p.markSeen(k)
		}
	}
	p.Now = 0
	p.eachUnit(func(u *LiveUnit) { p.Now = max(p.Now, u.LastTs) })
	return nil
}

// fillSimOperators: an old snapshot without simOperatorId takes it from the open sim sessions (W:processor.ts:209).
func (p *Processor) fillSimOperators(ctx context.Context) error {
	missing := false
	p.eachUnit(func(u *LiveUnit) { missing = missing || !u.SimOperatorID.Defined })
	if !missing {
		return nil
	}
	sessions, err := openSimSessions(ctx, p.pool)
	if err != nil {
		return err
	}
	for _, s := range sessions {
		if u := p.units[s.UnitID]; u != nil && !u.SimOperatorID.Defined {
			u.SimOperatorID = defined(&s.OperatorID)
		}
	}
	p.eachUnit(func(u *LiveUnit) {
		if !u.SimOperatorID.Defined {
			u.SimOperatorID = defined[string](nil)
		}
	})
	return nil
}

// openLogs are the open status intervals by unit.
func (p *Processor) openLogs(ctx context.Context) (map[string]*statelog.OpenLog, error) {
	open, err := statelog.OpenLogs(ctx, p.pool)
	if err != nil {
		return nil, err
	}
	out := make(map[string]*statelog.OpenLog, len(open))
	for i := range open {
		out[open[i].UnitID] = &open[i]
	}
	return out, nil
}

// reloadUnits: units changed in Master Data; new units get a state at once (#24), the others keep theirs.
func (p *Processor) reloadUnits(ctx context.Context) error {
	offsets := map[string]float64{}
	p.sc.Units.Each(func(id string, info sitectx.UnitInfo) { offsets[id] = info.HmOffset })
	if err := p.sc.ReloadUnits(ctx, p.pool); err != nil {
		return err
	}
	var added []sitectx.UnitInfo
	p.sc.Units.Each(func(id string, info sitectx.UnitInfo) {
		u := p.units[id]
		if u == nil {
			added = append(added, info)
			return
		}
		// the shown HM moves at once: a parked unit does not wait for its next telemetry, and a second correction is not
		// worked out from the old number
		if old, ok := offsets[id]; ok && u.Hm != nil {
			u.Hm = num(float64(*u.Hm) + (info.HmOffset - old))
		}
	})
	if len(added) == 0 {
		return nil
	}
	openBy, err := p.openLogs(ctx)
	if err != nil {
		return err
	}
	for _, info := range added {
		u := freshUnit(info, openBy[info.ID])
		u.SimOperatorID = defined[string](nil)
		p.setUnit(u)
	}
	return nil
}

// Snapshot is the state to persist (worker:state).
func (p *Processor) Snapshot() State {
	units := make([]LiveUnit, 0, len(p.order))
	p.eachUnit(func(u *LiveUnit) { units = append(units, *u) })
	return State{Units: units, Interpreter: p.it.Snapshot(), SeenOps: append([]string{}, p.seen...)}
}

// UnitStatuses are the units with their effective status, in processor order.
func (p *Processor) UnitStatuses() []sitectx.UnitStatusView {
	out := make([]sitectx.UnitStatusView, 0, len(p.order))
	p.eachUnit(func(u *LiveUnit) { out = append(out, sitectx.UnitStatusView{ID: u.ID, Status: u.Status}) })
	return out
}

func (p *Processor) shiftAt(ms int64) shift.Info { return p.cal.At(time.UnixMilli(ms)) }

func shiftKey(s shift.Info) string { return s.ShiftDate + ":" + string(s.Code) }

func truthy(s *string) bool { return s != nil && *s != "" }

// operatorFor is the operator recorded for the unit at ts: none when held, the tablet login, the simulated operator of that
// shift (the control room can choose another one than the roster), else the roster crew.
func (p *Processor) operatorFor(id string, ts int64) *string {
	u := p.units[id]
	if u != nil {
		if u.NoOperator != nil && *u.NoOperator {
			return nil
		}
		if truthy(u.SessionOperatorID.Val) {
			return u.SessionOperatorID.Val
		}
	}
	info, ok := p.sc.Units.Get(id)
	if !ok {
		return nil
	}
	s := p.shiftAt(ts)
	if u != nil && truthy(u.SimOperatorID.Val) && eqVal(u.SimShiftKey, shiftKey(s)) {
		return u.SimOperatorID.Val
	}
	if s.Code == shift.DS {
		return info.Roster.A
	}
	return info.Roster.B
}

// Publish sends a UI event (W:processor.ts:305), only when live. It is the dispatch worker's PublishFunc.
func (p *Processor) Publish(ev realtime.Event, unitID string) {
	p.publish(context.Background(), ev, unitID)
}

func (p *Processor) publish(ctx context.Context, ev realtime.Event, unitID string) {
	if !p.Live {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, publishTimeout)
	defer cancel()
	// the old worker did not wait for PUBLISH (void): a failure is only logged
	if err := realtime.Publish(ctx, p.rdb, ev, unitID); err != nil {
		p.log.Warn("gagal publikasi event UI", "err", err, "type", ev.Type)
	}
}

// publishAfterCommit is a publish the old worker did inside a writer job: it goes out only after the job's
// transaction commits (dropped on rollback, once on retry), with the job ctx's values but not its deadline (the job
// ctx is cancelled by the time the deferred fns run).
func (p *Processor) publishAfterCommit(ctx context.Context, ev realtime.Event, unitID string) {
	dbwriter.Defer(ctx, func() { p.publish(context.WithoutCancel(ctx), ev, unitID) })
}

// Alert severities and roles the worker writes.
const (
	sevInfo        = "info"
	sevWarning     = "warning"
	sevCritical    = "critical"
	roleDispatcher = "dispatcher"
)

// alert queues the insert of an alert without its own event table and publishes it. A replayed batch writes and
// publishes nothing (InsertOnce; Q-P3-4, the old worker duplicated idle, tamper, geofence, offline and hm_missing).
func (p *Processor) alert(a alert.New) {
	p.w.Enqueue("alert", func(ctx context.Context, db dbwriter.DB) error {
		l, err := alert.InsertOnce(ctx, db, a)
		if err != nil || l == nil {
			return err
		}
		p.publishAfterCommit(ctx, realtime.Event{Type: "alert", Data: *l}, deref(l.UnitID))
		return nil
	})
}

// publishAlertUpdates runs inside writer jobs only.
func (p *Processor) publishAlertUpdates(ctx context.Context, list []alert.Lite) {
	for _, a := range list {
		p.publishAfterCommit(ctx, realtime.Event{Type: "alert_updated", Data: a}, deref(a.UnitID))
	}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func eqStr(a, b *string) bool { return (a == nil && b == nil) || (a != nil && b != nil && *a == *b) }

// effective is the status to record: offline wins, a unit on duty takes the telemetry status, else the set one.
func effective(u *LiveUnit, status mining.UnitStatus, reason *string) (mining.UnitStatus, *string) {
	switch {
	case u.Offline:
		return mining.StatusOffline, nil
	case u.OpStatus == mining.StatusOperating:
		return status, reason
	}
	return u.OpStatus, u.OpReason
}

// transition records a status or activity change: the old interval closes and a new one opens (cut at shift
// boundaries), in one writer job (W:processor.ts:333).
func (p *Processor) transition(u *LiveUnit, ts int64, status mining.UnitStatus, reason, activity *string, source string) {
	at := max(ts, u.Since)
	s := p.shiftAt(at)
	key := shiftKey(s)
	if u.HasOpenLog && u.Status == status && eqStr(u.Reason, reason) && eqStr(u.Activity, activity) && u.LogShiftKey == key {
		return
	}
	u.Status, u.Reason, u.Activity, u.Since, u.LogShiftKey = status, reason, activity, at, key
	e := statelog.Entry{
		UnitID: u.ID, StartedAt: time.UnixMilli(at), Status: status, Activity: activity, ReasonCode: reason,
		Source: source, OperatorID: p.operatorFor(u.ID, at), ShiftDate: s.ShiftDate, ShiftCode: s.Code,
		HadOpen: u.HasOpenLog,
	}
	u.HasOpenLog = true
	p.w.Enqueue("state", func(ctx context.Context, db dbwriter.DB) error { return statelog.Switch(ctx, db, e) })
}

// splitAtShift cuts the open interval at a shift boundary even when nothing changed. A sample older than the open
// interval (clock went back) never cuts backwards.
func (p *Processor) splitAtShift(u *LiveUnit, ts int64) {
	if !u.HasOpenLog {
		return
	}
	s := p.shiftAt(max(ts, u.Since))
	if u.LogShiftKey != "" && shiftKey(s) != u.LogShiftKey {
		status, reason, activity := u.Status, u.Reason, u.Activity
		u.LogShiftKey = ""
		u.Status = "" // force the transition
		source := u.OpSource
		if u.OpStatus == mining.StatusOperating {
			source = sourceAuto // like an ordinary transition: a shift change is not a change by a person
		}
		p.transition(u, s.Start.UnixMilli(), status, reason, activity, source)
	}
}

// setOpStatus is the base status from operator, dispatcher or tablet (`status_set`). During a breakdown any other
// status is ignored (W:processor.ts:914). queued is a tablet status sent late: a newer change of the control room wins.
func (p *Processor) setOpStatus(unitID string, status mining.UnitStatus, reason *string, source string, ts int64, queued bool) {
	u := p.units[unitID]
	if u == nil {
		return
	}
	if u.OpStatus == mining.StatusBreakdown && status != mining.StatusBreakdown {
		return
	}
	if queued && u.ControlAt != nil && ts < *u.ControlAt {
		return
	}
	if source == sourceDispatcher {
		u.ControlAt = &ts
	}
	if status == mining.StatusOperating && u.OpStatus != mining.StatusOperating {
		u.OpSince = ts
	}
	u.OpStatus, u.OpReason, u.OpSource = status, reason, source
	u.StandbyMoveSince, u.StandbyMoveAlerted = nil, ptr(false)
	st, rs := effective(u, mining.StatusOperating, nil)
	// the activity stays; 'operating' is worked out again from the next telemetry
	p.transition(u, ts, st, rs, u.Activity, source)
}
