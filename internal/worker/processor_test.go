package worker

// Cases ported from W:processor.test.ts, W:processor-materials.test.ts and W:processor-shift.test.ts with real
// Postgres instead of the mocked writer and sql. Every DB case runs as a subtest of TestWithBka so the fixture loads
// once. PUBLISH is recorded by a go-redis hook and not sent: ui:events is one channel for every agent sharing the
// Redis, and other packages' tests subscribe to it.

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/dbwriter"
	"github.com/perspective-team/fms-be/internal/geo"
	"github.com/perspective-team/fms-be/internal/interp"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/opsession"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/seed"
	"github.com/perspective-team/fms-be/internal/seed/seedtest"
	"github.com/perspective-team/fms-be/internal/shift"
	"github.com/perspective-team/fms-be/internal/sitectx"
)

// tsBase is TS of the old tests (2026-11-07T02:00:00Z, DS 2026-11-07).
var tsBase = time.Date(2026, 11, 7, 2, 0, 0, 0, time.UTC).UnixMilli()

// fixtureNow puts the fixture history in 2027, away from the dates the cases use.
var fixtureNow = time.Date(2027, 6, 1, 0, 0, 0, 0, time.UTC)

type pub struct{ Channel, Payload string }

// recorder records PUBLISH instead of sending it; failSim makes the next n cmd:sim publishes fail.
type recorder struct {
	mu      sync.Mutex
	pubs    []pub
	failSim int
}

func (r *recorder) DialHook(next redis.DialHook) redis.DialHook { return next }

func (r *recorder) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}

func (r *recorder) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		args := cmd.Args()
		if len(args) != 3 || !strings.EqualFold(fmt.Sprint(args[0]), "publish") {
			return next(ctx, cmd)
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		ch := fmt.Sprint(args[1])
		payload := ""
		switch v := args[2].(type) {
		case []byte:
			payload = string(v)
		default:
			payload = fmt.Sprint(v)
		}
		r.pubs = append(r.pubs, pub{ch, payload})
		if ch == realtime.ChannelSimCommand && r.failSim > 0 {
			r.failSim--
			err := errors.New("redis putus")
			cmd.SetErr(err)
			return err
		}
		return nil
	}
}

func (r *recorder) take() []pub {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.pubs
	r.pubs = nil
	return out
}

// events are the ui:events payloads of type typ.
func events(pubs []pub, typ string) []string {
	var out []string
	for _, p := range pubs {
		if p.Channel == realtime.ChannelUIEvents && strings.HasPrefix(p.Payload, `{"type":"`+typ+`"`) {
			out = append(out, p.Payload)
		}
	}
	return out
}

type env struct {
	pool *pgxpool.Pool
	rdb  *redis.Client
	rec  *recorder
}

func loadBka(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := migratetest.Migrated(t)
	f, err := os.Open("../../db/fixtures/bka.sql.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := seed.Load(t.Context(), migratetest.SiteAdmin(t, pool), gz, fixtureNow); err != nil {
		t.Fatalf("load bka fixture: %v", err)
	}
	seedtest.Accounts(t, pool)
	return pool
}

// stubDispatch records the processor's calls.
type stubDispatch struct {
	arrive                                    bool
	cycles, dumped, loads, gone, calls        []string
	reloads, forced, evaluated, acked, resets int
}

func (d *stubDispatch) OnDumped(unitID string, c *cycleRecord, sensorLoaded *bool) {
	d.dumped = append(d.dumped, unitID)
	d.calls = append(d.calls, fmt.Sprintf("dump %s %s %s", unitID, deref(c.DumpGeofenceID), boolText(sensorLoaded)))
}

func boolText(b *bool) string {
	if b == nil {
		return "null"
	}
	return fmt.Sprint(*b)
}

func (d *stubDispatch) OnLoadState(unitID string, loaded bool, tsMs int64, front bool) {
	d.loads = append(d.loads, fmt.Sprintf("%s %v %d %v", unitID, loaded, tsMs, front))
}

func (d *stubDispatch) OnOrderGone(unitID string, orderID, keep *int64) {
	f := func(p *int64) string {
		if p == nil {
			return "null"
		}
		return fmt.Sprint(*p)
	}
	d.gone = append(d.gone, unitID+" "+f(orderID)+" "+f(keep))
}

func (d *stubDispatch) OnOrderAcked(int64, string, int64, *string) { d.acked++ }
func (d *stubDispatch) TrackArrival(string, int64, geo.XY)         {}
func (d *stubDispatch) OnPosition(string, geo.XY, float64, int64) bool {
	return d.arrive
}

func (d *stubDispatch) OnCycle(unitID string, fleetID *string, tsMs int64) {
	call := fmt.Sprintf("%s %s %d", unitID, deref(fleetID), tsMs)
	d.cycles, d.calls = append(d.cycles, call), append(d.calls, "cycle "+call)
}
func (d *stubDispatch) OnFacility(string, string, int64)   {}
func (d *stubDispatch) ReloadFleets(context.Context) error { d.reloads++; return nil }
func (d *stubDispatch) ResetFromDB(context.Context) error  { d.resets++; return nil }
func (d *stubDispatch) ForceEvaluate()                     { d.forced++ }
func (d *stubDispatch) Evaluate(int64)                     { d.evaluated++ }

// stubInterp returns a fixed interpretation (with the sample's own ts when TS is 0) and records its inputs.
type stubInterp struct {
	out     *interp.Interpretation
	samples []interp.Sample
	metas   []interp.UnitMeta
}

func (s *stubInterp) Process(smp interp.Sample, _ string, meta interp.UnitMeta) *interp.Interpretation {
	s.samples, s.metas = append(s.samples, smp), append(s.metas, meta)
	if s.out == nil {
		return nil
	}
	c := *s.out
	return &c
}

func (s *stubInterp) Snapshot() interp.State           { return interp.State{LoaderPos: []interp.LoaderPos{}} }
func (s *stubInterp) Restore(interp.State)             {}
func (s *stubInterp) SetRoads([]interp.RoadSegmentGeo) {}
func (s *stubInterp) SetSpeedSigns([]geo.SpeedSign)    {}
func (s *stubInterp) AssignRulesInPlace(interp.Rules)  {}

func interpretation(ts int64, xy geo.XY) *interp.Interpretation {
	return &interp.Interpretation{
		TS: ts, XY: xy, Entered: []*geo.Geofence{}, Exited: []interp.ZoneExit{}, Zones: []*geo.Geofence{},
		Activity: interp.ActivityIdle, AutoStatus: interp.AutoStatus{Status: mining.StatusOperating},
	}
}

// liveUnit is the old test's liveUnit.
func liveUnit(id string, mod func(u *LiveUnit)) *LiveUnit {
	u := &LiveUnit{
		ID: id, Lon: 116.85, Lat: -0.62, Ign: true, Zones: []string{}, OpStatus: mining.StatusOperating,
		OpSource: sourceAuto, Status: mining.StatusOperating, Since: tsBase, LastTs: tsBase, OpSince: tsBase,
	}
	if mod != nil {
		mod(u)
	}
	return u
}

type procOpts struct {
	resets    *int
	schedules *int
	pool      *pgxpool.Pool
	log       *slog.Logger
}

// newProc is a processor on a fresh site context (cases change it), live, with a stub dispatcher.
func newProc(t *testing.T, e *env, o procOpts) (*Processor, *stubDispatch) {
	t.Helper()
	sc, err := sitectx.Load(t.Context(), e.pool, "bka")
	if err != nil {
		t.Fatal(err)
	}
	loc, err := time.LoadLocation(sc.Cfg.Site.Timezone)
	if err != nil {
		t.Fatal(err)
	}
	cal, err := shift.NewCalendar(nil, loc)
	if err != nil {
		t.Fatal(err)
	}
	pool := e.pool
	if o.pool != nil {
		pool = o.pool
	}
	opt := Options{SaveIntervalS: 5, Log: o.log}
	if o.resets != nil {
		opt.ResetTargetShift = func() { *o.resets++ }
	}
	if o.schedules != nil {
		opt.ReloadSchedule = func(context.Context) error { *o.schedules++; return nil }
	}
	p := NewProcessor(sc, pool, e.rdb, dbwriter.New(e.pool, slog.Default()), &cal, opt)
	p.Live = true
	d := &stubDispatch{}
	p.SetDispatcher(d)
	e.rec.take()
	return p, d
}

func flush(t *testing.T, p *Processor) {
	t.Helper()
	if err := p.w.Flush(t.Context(), true); err != nil {
		t.Fatal(err)
	}
}

func isoMs(ms int64) string { return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z") }

func tlm(unitID string, ms int64, mod func(t *realtime.Telemetry)) realtime.Telemetry {
	t := realtime.Telemetry{
		V: 1, Source: "sim", DeviceID: "d", UnitID: unitID, TS: isoMs(ms), TSMs: ms, Lon: 116.85, Lat: -0.62,
		GPSFix: "ok", Ignition: true,
	}
	if mod != nil {
		mod(&t)
	}
	return t
}

func queryInt(t *testing.T, e *env, q string, args ...any) int {
	t.Helper()
	var n int
	if err := e.pool.QueryRow(t.Context(), q, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return n
}

func exec(t *testing.T, e *env, q string, args ...any) {
	t.Helper()
	if _, err := e.pool.Exec(t.Context(), q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

func ops(t *testing.T, raw string) realtime.Ops {
	t.Helper()
	e, err := realtime.ParseOps([]byte(raw))
	if err != nil {
		t.Fatalf("%s: %v", raw, err)
	}
	return e
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestWithBka holds every case that needs the database; the fixture loads once and the cases run in order.
func TestWithBka(t *testing.T) {
	rdb := testenv.Redis(t)
	rec := &recorder{}
	rdb.AddHook(rec)
	e := &env{pool: loadBka(t), rdb: rdb, rec: rec}
	cases := []struct {
		name string
		fn   func(*testing.T, *env)
	}{
		// W:processor.test.ts
		{"ArrivalStandby", testArrivalStandby},
		{"NoGPSFixKeepsPosition", testNoGPSFix},
		{"TargetsToInterpreter", testTargets},
		{"LoadedFlag", testLoadedFlag},
		{"LeftDumpLoadedOnce", testLeftDumpLoaded},
		{"FatigueAlerts", testFatigue},
		{"CycleOwnedByLoaderFleet", testCycleFleet},
		{"ClockBackNoSplit", testClockBack},
		{"ShiftBoundarySplits", testShiftSplit},
		{"LiteUnitsReason", testLiteReason},
		{"LiteUnitsRit", testLiteRit},
		// 09a6923 additions: Assign and tank level
		{"DumpOverrideTargets", testDumpOverrideTargets},
		{"LoadStateToDispatch", testLoadStateToDispatch},
		{"LiteUnitsFuelLevel", testLiteFuel},
		{"LoadWithoutDumpKeepsOverride", testLoadWithoutDump},
		{"OrderCreatedCancelledOps", testOrderGoneOps},
		{"FleetAssignedClearsOverride", testFleetAssignedClears},
		// W:processor-materials.test.ts and W:processor-shift.test.ts
		{"MaterialsChangedTwice", testMaterialsTwice},
		{"MaterialsRulesResetTargets", testMaterialsRulesReset},
		{"ReloadFailureLogged", testReloadFailure},
		{"ReloadsNotDeduped", testReloadsNotDeduped},
		{"DedupeKeepsDifferentEvents", testDedupeDifferent},
		{"UnitsChanged", testUnitsChanged},
		{"RoadChanged", testRoadChanged},
		{"ShiftScheduleChanged", testShiftSchedule},
		{"ShiftScheduleChangedTwice", testShiftScheduleTwice},
		// task 16 additions (telemetry_test.go)
		{"LateSampleIgnored", testLateSample},
		{"CycleEventOnlyOnce", testCycleOnce},
		{"SnapshotRoundTrip", testSnapshotRoundTrip},
		{"OfflineAndRecovery", testOffline},
		{"OverspeedOnce", testOverspeed},
		{"AlertsOnce", testAlertsOnce},
		{"ZoneEvents", testZones},
		{"PublishAfterCommit", testPublishAfterCommit},
		// W:sessions.test.ts processor halves (sessions_test.go)
		{"SessionNoOperatorSurvivesRestore", testSessionRestore},
		{"SessionTimedOutHolds", testSessionTimedOut},
		{"SessionTimedOutBreakdown", testSessionTimedOutBreakdown},
		{"SessionOneFails", testSessionOneFails},
		{"SessionTimedOutPublishesNull", testSessionTimedOutNull},
		{"SimSessionsClosed", testSimSessionsClosed},
		{"DemoResetClearsHold", testDemoResetClearsHold},
		// 6c092b5 (control_test.go)
		{"DumpBeforeCycle", testDumpBeforeCycle},
		{"LateTrips", testLateTrips},
		{"CycleDayCounts", testCycleDayCounts},
		{"CyclesCorrected", testCyclesCorrected},
		{"HmOffset", testHmOffset},
		{"StandbyMoving", testStandbyMoving},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { c.fn(t, e) })
	}
}

func testArrivalStandby(t *testing.T, e *env) {
	p, d := newProc(t, e, procOpts{})
	p.it = &stubInterp{out: interpretation(tsBase+60_000, geo.XY{X: 5})}
	d.arrive = true
	p.setUnit(liveUnit("DT-103", nil))
	p.HandleTelemetry(tlm("DT-103", tsBase+60_000, nil))
	u := p.units["DT-103"]
	if u.OpStatus != mining.StatusStandby || deref(u.OpReason) != "S06" || u.OpSource != sourceAuto ||
		u.Status != mining.StatusStandby || deref(u.Reason) != "S06" {
		t.Errorf("unit = %s %s %s %s %s", u.OpStatus, deref(u.OpReason), u.OpSource, u.Status, deref(u.Reason))
	}
}

func testNoGPSFix(t *testing.T, e *env) {
	p, _ := newProc(t, e, procOpts{})
	st := &stubInterp{out: interpretation(tsBase+60_000, geo.XY{X: 5})}
	p.it = st
	p.setUnit(liveUnit("DT-103", nil))
	p.HandleTelemetry(tlm("DT-103", tsBase+60_000, func(x *realtime.Telemetry) {
		x.Lon, x.Lat, x.GPSFix, x.Ignition, x.HM = 0, 0, "none", false, ptr(1234.0)
	}))
	s := st.samples[0]
	if s.Lon != 116.85 || s.Lat != -0.62 || s.Ignition {
		t.Errorf("sample = %+v", s)
	}
	u := p.units["DT-103"]
	if u.Lon != 116.85 || u.Lat != -0.62 || u.Hm == nil || *u.Hm != 1234 || u.Ign {
		t.Errorf("unit lon %v lat %v hm %v ign %v", u.Lon, u.Lat, u.Hm, u.Ign)
	}
}

func testTargets(t *testing.T, e *env) {
	p, _ := newProc(t, e, procOpts{})
	st := &stubInterp{out: interpretation(tsBase+60_000, geo.XY{X: 5})}
	p.it = st
	info, _ := p.sc.Units.Get("DT-103")
	info.FleetID = ptr("F1")
	p.sc.Units.Set("DT-103", info)
	p.setUnit(liveUnit("DT-103", nil))
	p.HandleTelemetry(tlm("DT-103", tsBase+60_000, nil))
	tg := st.metas[0].Targets
	if tg == nil || deref(tg.LoadGeofenceID) != "GF-LZ-01" || deref(tg.DumpGeofenceID) != "GF-DZ-T1" {
		t.Errorf("targets = %+v", tg)
	}
}

func testLoadedFlag(t *testing.T, e *env) {
	cases := []struct {
		name           string
		payload        *float64
		geofence, want bool
	}{
		{"payload terisi menimpa geofence kosong", ptr(85.2), false, true},
		{"payload 0 menimpa geofence bermuatan", ptr(0.0), true, false},
		{"sisa material di bawah 1 tetap kosong", ptr(0.4), true, false},
		{"tanpa payload ikut geofence (bermuatan)", nil, true, true},
		{"tanpa payload ikut geofence (kosong)", nil, false, false},
	}
	for _, c := range cases {
		p, _ := newProc(t, e, procOpts{})
		out := interpretation(tsBase+60_000, geo.XY{X: 5})
		out.Loaded = c.geofence
		p.it = &stubInterp{out: out}
		p.setUnit(liveUnit("DT-101", nil))
		p.HandleTelemetry(tlm("DT-101", tsBase+60_000, func(x *realtime.Telemetry) { x.SpeedKmh, x.Payload = 20, c.payload }))
		if got := p.units["DT-101"].Loaded; got != c.want {
			t.Errorf("%s: loaded = %v", c.name, got)
		}
	}
}

func testLeftDumpLoaded(t *testing.T, e *env) {
	p, _ := newProc(t, e, procOpts{})
	out := interpretation(0, geo.XY{X: 5})
	out.Loaded = true
	st := &stubInterp{out: out}
	p.it = st
	p.setUnit(liveUnit("DT-101", func(u *LiveUnit) { u.SessionOperatorID = defined(ptr("OPR-1001")) }))
	send := func(ts int64) {
		st.out.TS = ts
		st.out.LeftLoaded = &interpLeft{DumpGeofenceID: "GF-DZ-T1", DumpStartAt: tsBase + 50_000, ExitedAt: ts, DwellS: 10}
		p.HandleTelemetry(tlm("DT-101", ts, nil))
	}
	send(tsBase + 60_000)
	send(tsBase + 180_000) // two minutes later: still in the cooldown
	send(tsBase + 60_000 + 11*60_000)
	flush(t, p)
	g := p.sc.Geofences.Get("GF-DZ-T1")
	var n int
	var sev, title, roles, payload string
	var created time.Time
	err := e.pool.QueryRow(t.Context(), `
		SELECT count(*) OVER (), severity, title, target_roles::text, created_at, payload::text FROM alert
		WHERE type = 'left_dump_loaded' AND unit_id = 'DT-101' AND created_at >= $1 ORDER BY created_at LIMIT 1`,
		time.UnixMilli(tsBase)).Scan(&n, &sev, &title, &roles, &created, &payload)
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 || sev != sevWarning || title != "DT-101 keluar "+g.Name+" masih bermuatan" || roles != "{dispatcher}" ||
		created.UnixMilli() != tsBase+60_000 || payload != `{"dwellS": 10, "geofenceId": "GF-DZ-T1", "operatorId": "OPR-1001"}` {
		t.Errorf("alerts %d %s %q %s %v %s", n, sev, title, roles, created, payload)
	}
	if got := len(events(e.rec.take(), "alert")); got != 2 {
		t.Errorf("alert events = %d, want 2", got)
	}
}

func testFatigue(t *testing.T, e *env) {
	p, _ := newProc(t, e, procOpts{})
	st := &stubInterp{out: interpretation(0, geo.XY{X: 5})}
	p.it = st
	p.setUnit(liveUnit("DT-205", func(u *LiveUnit) { u.SessionOperatorID = defined(ptr("OPR-1042")) }))
	send := func(ts int64, dms string) {
		st.out.TS = ts
		p.HandleTelemetry(tlm("DT-205", ts, func(x *realtime.Telemetry) {
			if dms != "" {
				x.DMS = &dms
			}
		}))
	}
	send(tsBase+60_000, "") // no dashcam event: no alert (the query below finds exactly two)
	send(tsBase+62_000, "fatigue")
	send(tsBase+64_000, "fatigue") // still in the 10 min cooldown
	send(tsBase+66_000, "drowsy")  // another level is not held back
	flush(t, p)
	rows, err := e.pool.Query(t.Context(), `
		SELECT severity, title, target_roles::text, created_at, payload::text FROM alert
		WHERE type = 'fatigue' AND unit_id = 'DT-205' AND created_at >= $1 ORDER BY created_at`, time.UnixMilli(tsBase))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for rows.Next() {
		var sev, title, roles, payload string
		var at time.Time
		if err := rows.Scan(&sev, &title, &roles, &at, &payload); err != nil {
			t.Fatal(err)
		}
		got = append(got, fmt.Sprintf("%s|%s|%s|%d|%s", sev, title, roles, at.UnixMilli()-tsBase, payload))
	}
	want := []string{
		`warning|Fatigue operator DT-205|{safety,dispatcher}|62000|{"level": "fatigue", "operatorId": "OPR-1042"}`,
		`critical|Fatigue operator DT-205|{safety,dispatcher}|66000|{"level": "drowsy", "operatorId": "OPR-1042"}`,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("fatigue alerts:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if b := mustJSON(t, p.units["DT-205"].FatigueAlertAt); b != fmt.Sprintf(`{"fatigue":%d,"drowsy":%d}`, tsBase+62_000, tsBase+66_000) {
		t.Errorf("fatigueAlertAt = %s", b)
	}
}

func testCycleFleet(t *testing.T, e *env) {
	p, d := newProc(t, e, procOpts{})
	info, _ := p.sc.Units.Get("DT-101")
	info.FleetID = ptr("F2")
	p.sc.Units.Set("DT-101", info)
	p.setUnit(liveUnit("DT-101", nil))
	end := tsBase + 600_000
	// the bka seed has no excavators since 9834d03 (fleets keyed on a front): the cycle has no loader and the fleet whose
	// front it loaded at (F1, GF-LZ-01) owns it, not the truck's own F2
	p.handleCycle(p.units["DT-101"], &cycleRecord{
		Status: cycleValid, LoadGeofenceID: ptr("GF-LZ-01"), MaterialCode: ptr("OB"),
		DumpEndAt: end, LoadEndAt: end - 300_000,
	}, end, nil)
	if want := fmt.Sprintf("DT-101 F1 %d", end); len(d.cycles) != 1 || d.cycles[0] != want {
		t.Errorf("onCycle = %v, want %s", d.cycles, want)
	}
	if len(d.dumped) != 1 || d.dumped[0] != "DT-101" {
		t.Errorf("onDumped = %v", d.dumped)
	}
	flush(t, p)
	if n := queryInt(t, e, `SELECT count(*) FROM cycle WHERE unit_id = 'DT-101' AND fleet_id = 'F1' AND dump_end_at = $1`,
		time.UnixMilli(end)); n != 1 {
		t.Errorf("cycle rows = %d", n)
	}
}

func testClockBack(t *testing.T, e *env) {
	p, _ := newProc(t, e, procOpts{})
	since := tsBase + 12*3_600_000 // open interval in the next shift ("future")
	key := shiftKey(p.shiftAt(since))
	u := liveUnit("DT-101", func(u *LiveUnit) { u.Since, u.HasOpenLog, u.LogShiftKey = since, true, key })
	p.setUnit(u)
	for i := range int64(5) {
		p.splitAtShift(u, tsBase+i*1000)
	}
	if p.w.Backlog() != 0 || u.Since != since || u.LogShiftKey != key || u.Status != mining.StatusOperating {
		t.Errorf("backlog %d since %d key %s status %s", p.w.Backlog(), u.Since, u.LogShiftKey, u.Status)
	}
}

func testShiftSplit(t *testing.T, e *env) {
	p, _ := newProc(t, e, procOpts{})
	s := p.shiftAt(tsBase)
	u := liveUnit("DT-101", func(u *LiveUnit) {
		u.HasOpenLog, u.LogShiftKey, u.OpSource = true, shiftKey(s), sourceTablet
	})
	p.setUnit(u)
	p.splitAtShift(u, s.End.UnixMilli()+1000)
	if p.w.Backlog() != 1 || u.Since != s.End.UnixMilli() {
		t.Errorf("backlog %d since %d", p.w.Backlog(), u.Since)
	}
	flush(t, p)
	// on duty: a shift change is not a change by the operator (opSource tablet)
	if n := queryInt(t, e, `SELECT count(*) FROM unit_state_log WHERE unit_id = 'DT-101' AND started_at = $1 AND source = 'auto'`,
		s.End); n != 1 {
		t.Errorf("auto interval at the shift boundary = %d", n)
	}
}

func testLiteReason(t *testing.T, e *env) {
	p, _ := newProc(t, e, procOpts{})
	p.setUnit(liveUnit("DT-101", func(u *LiveUnit) {
		u.Status, u.Reason, u.OpStatus, u.OpReason = mining.StatusStandby, ptr("S06"), mining.StatusStandby, ptr("S06")
	}))
	p.setUnit(liveUnit("DT-102", nil))
	lite := p.LiteUnits("2026-11-11:DS")
	if deref(lite[0].Rs) != "S06" || lite[1].Rs != nil || !strings.Contains(mustJSON(t, lite[1]), `"rs":null`) {
		t.Errorf("lite = %s", mustJSON(t, lite))
	}
}

func testLiteRit(t *testing.T, e *env) {
	p, _ := newProc(t, e, procOpts{})
	p.setUnit(liveUnit("DT-101", func(u *LiveUnit) { u.Rit, u.RitShiftKey = 4, "2026-11-11:DS" }))
	p.setUnit(liveUnit("DT-102", func(u *LiveUnit) { u.Rit, u.RitShiftKey = 7, "2026-11-10:NS" }))
	lite := p.LiteUnits("2026-11-11:DS")
	if lite[0].Rit != 4 || lite[1].Rit != 0 {
		t.Errorf("rit = %d %d", lite[0].Rit, lite[1].Rit)
	}
}

const opsTS = "2026-11-07T02:00:00.000Z"

func testMaterialsTwice(t *testing.T, e *env) {
	resets := 0
	p, _ := newProc(t, e, procOpts{resets: &resets})
	ev := ops(t, `{"type":"materials_changed","ts":"`+opsTS+`","actor":"admin","code":"KAPUR"}`)
	for range 2 {
		if err := p.HandleOps(t.Context(), ev); err != nil {
			t.Fatal(err)
		}
	}
	if resets != 2 {
		t.Errorf("reloads = %d, want 2", resets)
	}
}

func testMaterialsRulesReset(t *testing.T, e *env) {
	resets := 0
	p, _ := newProc(t, e, procOpts{resets: &resets})
	for _, raw := range []string{
		`{"type":"materials_changed","ts":"` + opsTS + `","actor":"admin","code":"KAPUR"}`,
		`{"type":"rules_changed","ts":"` + opsTS + `","actor":"admin"}`,
	} {
		if err := p.HandleOps(t.Context(), ops(t, raw)); err != nil {
			t.Fatal(err)
		}
	}
	if resets != 2 {
		t.Errorf("resetTargetShift = %d, want 2", resets)
	}
}

// logCount counts error records.
type logCount struct {
	slog.Handler
	mu  sync.Mutex
	n   int
	msg []string
}

func (h *logCount) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if r.Level >= slog.LevelError {
		h.n++
		h.msg = append(h.msg, r.Message)
	}
	return nil
}
func (h *logCount) Enabled(context.Context, slog.Level) bool { return true }

func testReloadFailure(t *testing.T, e *env) {
	bad, err := pgxpool.New(t.Context(), "postgres://fms:x@127.0.0.1:1/none?connect_timeout=1")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(bad.Close)
	h := &logCount{Handler: slog.DiscardHandler}
	resets := 0
	p, _ := newProc(t, e, procOpts{pool: bad, log: slog.New(h), resets: &resets})
	ev := ops(t, `{"type":"materials_changed","ts":"`+opsTS+`","actor":"admin","code":"KAPUR"}`)
	for range 2 {
		if err := p.HandleOps(t.Context(), ev); err != nil {
			t.Fatalf("HandleOps returned %v, want nil (logged)", err)
		}
	}
	if h.n != 2 || h.msg[0] != "gagal memproses event ops" || resets != 0 {
		t.Errorf("errors logged = %d %v, resets %d", h.n, h.msg, resets)
	}
}

func testReloadsNotDeduped(t *testing.T, e *env) {
	resets := 0
	p, d := newProc(t, e, procOpts{resets: &resets})
	evs := []string{
		`{"type":"rules_changed","ts":"` + opsTS + `","actor":"a"}`,
		`{"type":"fleet_changed","ts":"` + opsTS + `","actor":"a","fleetId":"F1","active":true}`,
		`{"type":"suggestion_evaluate","ts":"` + opsTS + `","actor":"a"}`,
	}
	for range 2 {
		for _, raw := range evs {
			if err := p.HandleOps(t.Context(), ops(t, raw)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if resets != 2 || d.reloads != 2 || d.forced != 2 || d.evaluated != 2 {
		t.Errorf("rules %d fleets %d force %d evaluate %d", resets, d.reloads, d.forced, d.evaluated)
	}
}

// The old case drives order_acked and operator_session through applyOps (Task 17); here the dedupe half.
func testDedupeDifferent(t *testing.T, e *env) {
	p, _ := newProc(t, e, procOpts{})
	base := `"ts":"` + opsTS + `","actor":"a","unitId":"DT-101"`
	for _, raw := range []string{
		`{"type":"order_acked",` + base + `,"orderId":1}`,
		`{"type":"order_acked",` + base + `,"orderId":2}`,
		`{"type":"operator_session",` + base + `,"operatorId":null,"sessionId":4,"hold":true}`,
		`{"type":"operator_session",` + base + `,"operatorId":"OPR-1001","sessionId":5}`,
	} {
		if p.alreadySeen(ops(t, raw)) {
			t.Errorf("%s: swallowed", raw)
		}
	}
	if !p.alreadySeen(ops(t, `{"type":"order_acked",`+base+`,"orderId":2}`)) {
		t.Error("a repeated event is not deduplicated")
	}
}

func testUnitsChanged(t *testing.T, e *env) {
	p, _ := newProc(t, e, procOpts{})
	if err := p.Init(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	old := p.units["DT-101"]
	exec(t, e, `INSERT INTO unit (id, model_id, class) VALUES ('DT-141', 'HD785-7', 'dump_truck')`)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.WithoutCancel(t.Context()), `DELETE FROM unit WHERE id = 'DT-141'`) })
	if err := p.HandleOps(t.Context(), ops(t, `{"type":"units_changed","ts":"`+opsTS+`","actor":"admin","unitId":"DT-141"}`)); err != nil {
		t.Fatal(err)
	}
	u := p.units["DT-141"]
	if p.units["DT-101"] != old || u == nil || u.Status != mining.StatusOperating || u.LastTs != 0 ||
		!u.SimOperatorID.Defined || u.SimOperatorID.Val != nil {
		t.Errorf("DT-101 same %v, DT-141 %+v", p.units["DT-101"] == old, u)
	}
}

func testRoadChanged(t *testing.T, e *env) {
	p, _ := newProc(t, e, procOpts{})
	var seg sitectx.RoadRow
	for _, r := range p.sc.Roads {
		if r.IsActive && len(r.Coordinates) >= 2 {
			seg = r
			break
		}
	}
	a, b := p.sc.Proj.ToXY(seg.Coordinates[0][0], seg.Coordinates[0][1]), p.sc.Proj.ToXY(seg.Coordinates[1][0], seg.Coordinates[1][1])
	mid := geo.XY{X: (a.X + b.X) / 2, Y: (a.Y + b.Y) / 2}
	it, _ := p.it.(*interp.Interpreter)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.WithoutCancel(t.Context()), `UPDATE road_segment SET speed_limit_kmh = $1 WHERE id = $2`,
			int(seg.SpeedLimitKmh), seg.ID)
	})
	for _, kmh := range []int{7, 9} {
		exec(t, e, `UPDATE road_segment SET speed_limit_kmh = $1 WHERE id = $2`, kmh, seg.ID)
		ev := ops(t, `{"type":"road_changed","ts":"`+opsTS+`","actor":"dispatcher","segmentIds":["`+seg.ID+`"]}`)
		if err := p.HandleOps(t.Context(), ev); err != nil {
			t.Fatal(err)
		}
		if l := it.RoadLimit(mid, nil); l == nil || l.Kmh != float64(kmh) {
			t.Errorf("after road_changed: limit %+v, want %d", l, kmh)
		}
	}
}

const scheduleEv = `{"type":"shift_schedule_changed","ts":"` + opsTS + `","actor":"developer"}`

// The reload hook is loadScheduleIntoProcess with notifySim false: the processor itself publishes nothing.
func testShiftSchedule(t *testing.T, e *env) {
	n := 0
	p, _ := newProc(t, e, procOpts{schedules: &n})
	if err := p.HandleOps(t.Context(), ops(t, scheduleEv)); err != nil {
		t.Fatal(err)
	}
	if n != 1 || len(e.rec.take()) != 0 {
		t.Errorf("schedule reloads = %d (publishes must be none: the web already sent cmd:sim)", n)
	}
}

func testShiftScheduleTwice(t *testing.T, e *env) {
	n := 0
	p, _ := newProc(t, e, procOpts{schedules: &n})
	for range 2 {
		if err := p.HandleOps(t.Context(), ops(t, scheduleEv)); err != nil {
			t.Fatal(err)
		}
	}
	if n != 2 {
		t.Errorf("schedule reloads = %d, want 2", n)
	}
}

// --- W:sessions.test.ts, the processor halves that do not need the ops handlers of Task 17.

// Far in the past so no seed data matches. The day shift ends 18:00 WITA = 10:00Z.
const (
	sessDay = "2020-03-02"
	sessDT  = "DT-101"
	sessOpr = "OPR-1001"
)

func sessAt(hhmm string) time.Time {
	at, err := time.Parse(time.RFC3339, sessDay+"T"+hhmm+":00Z")
	if err != nil {
		panic(err)
	}
	return at
}

// sessProc is an initialised processor with the old test's roster for DT-101.
func sessProc(t *testing.T, e *env, saved *State) *Processor {
	t.Helper()
	p, _ := newProc(t, e, procOpts{})
	info, _ := p.sc.Units.Get(sessDT)
	info.Roster = sitectx.Roster{A: ptr("OPR-1002"), B: ptr("OPR-1003")}
	p.sc.Units.Set(sessDT, info)
	if err := p.Init(t.Context(), saved); err != nil {
		t.Fatal(err)
	}
	e.rec.take()
	return p
}

func insertTabletSession(t *testing.T, e *env) opsession.OpenSession {
	t.Helper()
	var id int64
	err := e.pool.QueryRow(t.Context(), `
		INSERT INTO operator_session (unit_id, operator_id, shift_date, shift_code, login_at, hm_login)
		VALUES ($1, $2, $3, 'DS', $4, 100.0) RETURNING id`, sessDT, sessOpr, sessDay, sessAt("00:00")).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	return opsession.OpenSession{
		ID: id, UnitID: sessDT, OperatorID: sessOpr, ShiftDate: sessDay, ShiftCode: shift.DS, LoginAt: sessAt("00:00"),
		HmLogin: ptr(100.0), Source: opsession.SourceTablet,
	}
}

func testSessionRestore(t *testing.T, e *env) {
	a := sessProc(t, e, nil)
	if got := a.operatorFor(sessDT, sessAt("03:00").UnixMilli()); deref(got) != "OPR-1002" {
		t.Fatalf("roster operator = %v", got)
	}
	a.units[sessDT].applySessionEvent(nil, true)
	b := sessProc(t, e, roundTrip(t, a.Snapshot()))
	u := b.units[sessDT]
	if u.NoOperator == nil || !*u.NoOperator || b.operatorFor(sessDT, sessAt("03:00").UnixMilli()) != nil {
		t.Errorf("noOperator %v operator %v", u.NoOperator, b.operatorFor(sessDT, sessAt("03:00").UnixMilli()))
	}
}

// The demo_reset half of "operator_session: hold dan login baru, demo_reset membersihkan tanda" (the
// operator_session half is Task 17): the held flag is cleared and the dispatcher reloads.
func testDemoResetClearsHold(t *testing.T, e *env) {
	p := sessProc(t, e, nil)
	d, _ := p.dispatch.(*stubDispatch)
	p.units[sessDT].applySessionEvent(nil, true)
	for range 2 { // not deduplicated
		if err := p.HandleOps(t.Context(), ops(t, `{"type":"demo_reset","ts":"`+opsTS+`","actor":"a"}`)); err != nil {
			t.Fatal(err)
		}
	}
	u := p.units[sessDT]
	if u.NoOperator == nil || *u.NoOperator || d.resets != 2 || deref(p.operatorFor(sessDT, sessAt("03:00").UnixMilli())) != "OPR-1002" {
		t.Errorf("noOperator %v resets %d", u.NoOperator, d.resets)
	}
}

func simPayloads(pubs []pub) []string {
	var sim []string
	for _, x := range pubs {
		if x.Channel == realtime.ChannelSimCommand {
			sim = append(sim, x.Payload)
		}
	}
	return sim
}

func testSessionTimedOut(t *testing.T, e *env) {
	p := sessProc(t, e, nil)
	u := p.units[sessDT]
	u.OpStatus = mining.StatusOperating
	s := insertTabletSession(t, e)
	if err := p.OnSessionsTimedOut(t.Context(), []opsession.TimedOut{{Session: s}}, sessAt("13:00")); err != nil {
		t.Fatal(err)
	}
	flush(t, p)
	if u.NoOperator == nil || !*u.NoOperator || u.SessionOperatorID.Val != nil || u.OpStatus != mining.StatusStandby ||
		deref(u.OpReason) != mining.NoOperatorReason {
		t.Errorf("unit %v %v %s %s", u.NoOperator, u.SessionOperatorID.Val, u.OpStatus, deref(u.OpReason))
	}
	// the Standby S07 interval is recorded under neither the old operator nor the roster
	if n := queryInt(t, e, `SELECT count(*) FROM unit_state_log WHERE unit_id = $1 AND status = 'standby'
		AND reason_code = 'S07' AND ended_at IS NULL AND operator_id IS NULL`, sessDT); n != 1 {
		t.Errorf("open S07 rows without operator = %d", n)
	}
	pubs := e.rec.take()
	sim := simPayloads(pubs)
	if len(sim) != 1 || sim[0] != `{"cmd":"tablet","unitId":"DT-101","attached":false,"hold":true}` {
		t.Errorf("cmd:sim = %v", sim)
	}
	checkHmMissingAlert(t, e, s.ID, pubs)
}

func checkHmMissingAlert(t *testing.T, e *env, sessionID int64, pubs []pub) {
	t.Helper()
	var sev, title, msg, roles string
	err := e.pool.QueryRow(t.Context(), `SELECT severity, title, message, target_roles::text FROM alert
		WHERE ref_table = 'operator_session' AND ref_id = $1`, sessionID).Scan(&sev, &title, &msg, &roles)
	if err != nil {
		t.Fatal(err)
	}
	if sev != sevInfo || title != "HM akhir DT-101 belum diisi" || msg != "Agus Setiawan, Shift Siang 2020-03-02" ||
		roles != "{dispatcher}" {
		t.Errorf("alert %s %q %q %s", sev, title, msg, roles)
	}
	if len(events(pubs, "alert")) != 1 {
		t.Error("alert not published")
	}
}

func testSessionTimedOutBreakdown(t *testing.T, e *env) {
	p := sessProc(t, e, nil)
	u := p.units[sessDT]
	u.OpStatus = mining.StatusBreakdown
	s := insertTabletSession(t, e)
	if err := p.OnSessionsTimedOut(t.Context(), []opsession.TimedOut{{Session: s}}, sessAt("13:00")); err != nil {
		t.Fatal(err)
	}
	flush(t, p)
	n := len(simPayloads(e.rec.take()))
	if u.OpStatus != mining.StatusBreakdown || u.NoOperator == nil || !*u.NoOperator || n != 1 {
		t.Errorf("unit %s %v, cmd:sim %d", u.OpStatus, u.NoOperator, n)
	}
}

func testSessionOneFails(t *testing.T, e *env) {
	p := sessProc(t, e, nil)
	p.units[sessDT].OpStatus = mining.StatusOperating
	first := insertTabletSession(t, e)
	second := first
	second.ID = first.ID + 1_000_000 // not in the table: only its alert counts
	e.rec.failSim = 1                // the first cmd:sim publish fails (Redis drops for a moment)
	err := p.OnSessionsTimedOut(t.Context(), []opsession.TimedOut{{Session: first}, {Session: second}}, sessAt("13:00"))
	if err != nil {
		t.Fatal(err)
	}
	flush(t, p)
	n := len(simPayloads(e.rec.take()))
	got := queryInt(t, e, `SELECT count(*) FROM alert WHERE ref_table = 'operator_session' AND ref_id = $1`, first.ID)*10 +
		queryInt(t, e, `SELECT count(*) FROM alert WHERE ref_table = 'operator_session' AND ref_id = $1`, second.ID)
	if got != 1 || n != 2 {
		t.Errorf("alerts first*10+second = %d (want 1), cmd:sim attempts %d", got, n)
	}
}

func testSessionTimedOutNull(t *testing.T, e *env) {
	p := sessProc(t, e, nil)
	s := insertTabletSession(t, e)
	if err := p.OnSessionsTimedOut(t.Context(), []opsession.TimedOut{{Session: s}}, sessAt("13:00")); err != nil {
		t.Fatal(err)
	}
	flush(t, p)
	got := events(e.rec.take(), "operator_changed")
	want := `{"type":"operator_changed","data":{"unitId":"DT-101","operatorId":null,"operatorName":null,"sessionId":null,` +
		`"at":"2020-03-02T13:00:00.000Z"}}`
	if len(got) != 1 || got[0] != want {
		t.Errorf("operator_changed = %v", got)
	}
}

func testSimSessionsClosed(t *testing.T, e *env) {
	exec(t, e, `DELETE FROM operator_session WHERE unit_id = $1 OR operator_id = $2`, sessDT, sessOpr)
	login := time.Date(2020, 3, 1, 22, 10, 0, 0, time.UTC) // DS 2020-03-02, 06:10 WITA
	r, err := opsession.OpenSim(t.Context(), e.pool, opsession.OpenSimParams{
		UnitID: sessDT, OperatorID: sessOpr, At: login, ShiftDate: sessDay, ShiftCode: shift.DS,
	})
	if err != nil || r == nil {
		t.Fatalf("open sim session: %v %v", r, err)
	}
	p := sessProc(t, e, nil) // an Init without snapshot takes simOperatorId from the open sim session
	u := p.units[sessDT]
	u.LastTs = login.UnixMilli()
	if deref(u.SimOperatorID.Val) != sessOpr || !p.LiveUnits("x", nil)[0].LoggedIn {
		t.Fatalf("simOperatorId = %v", u.SimOperatorID.Val)
	}
	list, err := opsession.CloseEndedSim(t.Context(), e.pool, *p.cal, sessAt("12:00"))
	if err != nil {
		t.Fatal(err)
	}
	p.OnSimSessionsClosed(list)
	got := events(e.rec.take(), "operator_changed")
	want := `{"type":"operator_changed","data":{"unitId":"DT-101","operatorId":null,"operatorName":null,"sessionId":null,` +
		`"at":"2020-03-02T10:00:00.000Z"}}`
	var live UnitLive
	for _, l := range p.LiveUnits("x", nil) {
		if l.ID == sessDT {
			live = l
		}
	}
	if u.SimOperatorID.Val != nil || len(got) != 1 || got[0] != want || live.LoggedIn {
		t.Errorf("simOperatorId %v, events %v, loggedIn %v", u.SimOperatorID.Val, got, live.LoggedIn)
	}
}
