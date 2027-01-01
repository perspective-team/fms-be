package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/perspective-team/fms-be/internal/alert"
	"github.com/perspective-team/fms-be/internal/dbwriter"
	"github.com/perspective-team/fms-be/internal/detect"
	"github.com/perspective-team/fms-be/internal/geo"
	"github.com/perspective-team/fms-be/internal/interp"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/realtime"
)

type (
	interpLeft  = detect.LeftLoaded
	cycleRecord = detect.CycleRecord
)

// tLate is after the fixture's open status intervals, so status writes close them cleanly.
var tLate = time.Date(2027, 6, 2, 0, 0, 0, 0, time.UTC).UnixMilli()

// TestLateSampleIgnored: a sample at or before the unit's last ts writes nothing, publishes nothing, keeps Now.
func testLateSample(t *testing.T, e *env) {
	p, _ := newProc(t, e, procOpts{})
	if err := p.Init(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	lon, lat := geo.SiteOrigin[0], geo.SiteOrigin[1]
	at := func(ms int64) realtime.Telemetry {
		return tlm("DT-104", ms, func(x *realtime.Telemetry) { x.Lon, x.Lat = lon, lat })
	}
	p.HandleTelemetry(at(tLate))
	flush(t, p)
	e.rec.take()
	rows := queryInt(t, e, `SELECT count(*) FROM telemetry WHERE unit_id = 'DT-104'`)
	now := p.Now
	p.HandleTelemetry(at(tLate))
	p.HandleTelemetry(at(tLate - 1000))
	if p.w.Backlog() != 0 || p.Now != now {
		t.Errorf("backlog %d, Now %d (was %d)", p.w.Backlog(), p.Now, now)
	}
	flush(t, p)
	if n := queryInt(t, e, `SELECT count(*) FROM telemetry WHERE unit_id = 'DT-104'`); n != rows || rows != 1 {
		t.Errorf("telemetry rows %d -> %d", rows, n)
	}
	if pubs := e.rec.take(); len(pubs) != 0 {
		t.Errorf("published %v", pubs)
	}
}

// TestCycleEventOnlyOnce: the same dump end through a restored state books one row and one cycle event.
func testCycleOnce(t *testing.T, e *env) {
	end := tLate + 600_000
	out := interpretation(end, geo.XY{})
	out.Cycle = &cycleRecord{
		Status: cycleValid, LoadGeofenceID: ptr("GF-LZ-01"), DumpGeofenceID: ptr("GF-DZ-T1"),
		MaterialCode: ptr("OB"), LoadEndAt: end - 300_000, DumpEndAt: end, MeasuredPayload: ptr(91.256),
	}
	run := func(saved *State) (*Processor, []string) {
		p, _ := newProc(t, e, procOpts{})
		p.it = &stubInterp{out: out}
		if err := p.Init(t.Context(), saved); err != nil {
			t.Fatal(err)
		}
		p.units["DT-106"].LastTs = 0
		p.HandleTelemetry(tlm("DT-106", end, nil))
		flush(t, p)
		return p, events(e.rec.take(), "cycle")
	}
	a, evA := run(nil)
	b, evB := run(roundTrip(t, a.Snapshot()))
	if len(evA) != 1 || len(evB) != 0 {
		t.Fatalf("cycle events %v then %v", evA, evB)
	}
	var id int64
	var payload float64
	var op string
	err := e.pool.QueryRow(t.Context(), `SELECT id, payload, operator_id FROM cycle WHERE unit_id = 'DT-106' AND dump_end_at = $1`,
		time.UnixMilli(end)).Scan(&id, &payload, &op)
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf(`{"type":"cycle","data":{"id":%d,"unitId":"DT-106","fleetId":"F1","material":"OB",`+
		`"payload":91.256,"status":"valid","ts":"%s","rit":1,"operatorId":%q,"shiftDate":"2027-06-02",`+
		`"shiftCode":"DS","operatorRit":1,"operatorDayRit":1,"unitDayRit":1}}`, id, isoMs(end), op)
	if evA[0] != want || payload != 91.26 {
		t.Errorf("event %s\nwant  %s\npayload %v", evA[0], want, payload)
	}
	if b.units["DT-106"].LastCycleID == nil || *b.units["DT-106"].LastCycleID != id {
		t.Errorf("restored lastCycleId = %v", b.units["DT-106"].LastCycleID)
	}
	// a suspect cycle counts for nobody: rit stays, operatorRit is null
	suspect := *out.Cycle
	suspect.Status, suspect.DumpEndAt = "suspect", end+60_000
	out.Cycle = &suspect
	a.it = &stubInterp{out: out}
	a.HandleTelemetry(tlm("DT-106", end+60_000, nil))
	flush(t, a)
	tail := fmt.Sprintf(`"status":"suspect","ts":"%s","rit":1,"operatorId":%q,"shiftDate":"2027-06-02","shiftCode":"DS",`+
		`"operatorRit":null,"operatorDayRit":null,"unitDayRit":null}}`, isoMs(end), op) // ts of the stub interpretation
	if evs := events(e.rec.take(), "cycle"); len(evs) != 1 || !strings.HasSuffix(evs[0], tail) {
		t.Errorf("suspect cycle events %v, want one ending in %s", evs, tail)
	}
}

// A publish from a writer job goes out only after its transaction commits: a failed job publishes nothing and a good
// one publishes after the job returns (ruling: dbwriter.Defer).
func testPublishAfterCommit(t *testing.T, e *env) {
	p, _ := newProc(t, e, procOpts{})
	ev := realtime.Event{Type: "zone", Data: ZoneEvent{"DT-101", "GF-LZ-01", "enter", jsjson.TimeMs(tLate)}}
	p.w.Enqueue("fail", func(ctx context.Context, _ dbwriter.DB) error {
		p.publishAfterCommit(ctx, ev, "DT-101")
		return errors.New("gagal")
	})
	p.w.Enqueue("ok", func(ctx context.Context, _ dbwriter.DB) error {
		p.publishAfterCommit(ctx, ev, "DT-101")
		if pubs := e.rec.take(); len(pubs) != 0 {
			t.Errorf("published before commit: %v", pubs)
		}
		return nil
	})
	flush(t, p)
	if n := len(events(e.rec.take(), "zone")); n != 1 {
		t.Errorf("zone events after commit = %d, want 1", n)
	}
}

func roundTrip(t *testing.T, s State) *State {
	t.Helper()
	b, err := jsjson.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var out State
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return &out
}

// TestSnapshotRoundTrip: Snapshot, marshal, decode, Init of a new processor, Snapshot again gives the same bytes.
func testSnapshotRoundTrip(t *testing.T, e *env) {
	p, _ := newProc(t, e, procOpts{})
	if err := p.Init(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{"DT-102", "EX-01", "DT-201"} {
		for k := range int64(3) {
			p.HandleTelemetry(tlm(id, tLate+k*5000, func(x *realtime.Telemetry) {
				x.Lon, x.Lat = geo.SiteOrigin[0]+float64(i)*0.001, geo.SiteOrigin[1]+float64(k)*0.0001
				x.SpeedKmh, x.FuelTotalL = 12.5, ptr(1000.5+float64(k))
			}))
		}
	}
	u := p.units["DT-102"]
	u.applySessionEvent(nil, true)
	u.BdEngineS = num(61.5)
	u.LeftLoadedAlertAt = ptr(tLate)
	u.FatigueAlertAt = &jsjson.Object[int64]{}
	u.FatigueAlertAt.Set("drowsy", tLate)
	p.alreadySeen(ops(t, `{"type":"order_acked","ts":"`+opsTS+`","actor":"a","unitId":"DT-101","orderId":3}`))
	flush(t, p)
	first, err := jsjson.Marshal(p.Snapshot())
	if err != nil {
		t.Fatal(err)
	}
	q, _ := newProc(t, e, procOpts{})
	if err := q.Init(t.Context(), roundTrip(t, p.Snapshot())); err != nil {
		t.Fatal(err)
	}
	second, err := jsjson.Marshal(q.Snapshot())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, second) {
		t.Errorf("snapshot changed after restore:\n%s\n%s", first, second)
	}
	if q.Now != p.Now || q.operatorFor("DT-102", tLate) != nil {
		t.Errorf("Now %d vs %d, operator %v", q.Now, p.Now, q.operatorFor("DT-102", tLate))
	}
	for _, key := range []string{`"noOperator":true`, `"bdEngineS":61.5`, `"fatigueAlertAt":{"drowsy":`, `"simOperatorId":null`} {
		if !bytes.Contains(first, []byte(key)) {
			t.Errorf("snapshot lacks %s", key)
		}
	}
}

func testOffline(t *testing.T, e *env) {
	p, _ := newProc(t, e, procOpts{})
	if err := p.Init(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	u := p.units["DT-107"]
	u.LastTs, u.Lon, u.Lat = tLate, jsjson.Num(geo.SiteOrigin[0]), jsjson.Num(geo.SiteOrigin[1])
	timeout := int64(p.sc.Cfg.Rules.Offline.TimeoutS * 1000)
	p.CheckOffline(tLate + timeout)
	if u.Offline {
		t.Fatal("offline at exactly the timeout")
	}
	p.CheckOffline(tLate + timeout + 1)
	if !u.Offline || u.Status != mining.StatusOffline || u.Since != tLate+1000 {
		t.Fatalf("unit %v %s %d", u.Offline, u.Status, u.Since)
	}
	flush(t, p)
	var msg string
	var created time.Time
	err := e.pool.QueryRow(t.Context(), `SELECT message, created_at FROM alert WHERE type = 'offline' AND unit_id = 'DT-107'
		AND status = 'open'`).Scan(&msg, &created)
	if err != nil {
		t.Fatal(err)
	}
	wantMsg := "Tidak ada data lebih dari " + jsNumber(p.sc.Cfg.Rules.Offline.TimeoutS) + " detik. Data yang tertahan " +
		"di perangkat akan masuk otomatis saat sinyal pulih."
	if msg != wantMsg || created.UnixMilli() != tLate+timeout {
		t.Errorf("alert %q at %v", msg, created)
	}
	p.it = &stubInterp{out: interpretation(tLate+timeout+5000, geo.XY{})}
	e.rec.take()
	p.HandleTelemetry(tlm("DT-107", tLate+timeout+5000, nil))
	flush(t, p)
	if u.Offline || queryInt(t, e, `SELECT count(*) FROM alert WHERE type = 'offline' AND unit_id = 'DT-107' AND status = 'open'`) != 0 {
		t.Error("offline alert not resolved")
	}
	if up := events(e.rec.take(), "alert_updated"); len(up) != 1 || !strings.Contains(up[0], `"status":"resolved"`) {
		t.Errorf("alert_updated = %v", up)
	}
}

func testOverspeed(t *testing.T, e *env) {
	p, _ := newProc(t, e, procOpts{})
	p.setUnit(liveUnit("DT-108", func(u *LiveUnit) { u.SessionOperatorID = defined(ptr("OPR-1001")) }))
	ev := detect.OverspeedEvent{
		StartedAt: tLate, EndedAt: tLate + 10_000, DurationS: 10, MaxSpeedKmh: 52.4, AvgSpeedKmh: 48.3, SpeedLimitKmh: 40,
		Severity: mining.SeverityMajor, ZoneRef: ptr("E-001"), Peak: detect.LonLat{Lon: geo.SiteOrigin[0], Lat: geo.SiteOrigin[1]},
		Path: [][2]float64{{116.8487, -0.6186}, {116.8488, -0.6187}},
	}
	p.handleOverspeed(p.units["DT-108"], ev)
	p.handleOverspeed(p.units["DT-108"], ev) // replayed: the unique key keeps one row and one alert
	flush(t, p)
	var maxKmh float32
	var hasPath bool
	err := e.pool.QueryRow(t.Context(), `SELECT max_speed_kmh, path IS NOT NULL FROM overspeed_event
		WHERE unit_id = 'DT-108' AND started_at = $1`, time.UnixMilli(tLate)).Scan(&maxKmh, &hasPath)
	if err != nil {
		t.Fatal(err)
	}
	var title, msg, payload string
	err = e.pool.QueryRow(t.Context(), `SELECT title, message, payload::text FROM alert WHERE type = 'overspeed'
		AND unit_id = 'DT-108' AND created_at = $1`, time.UnixMilli(tLate+10_000)).Scan(&title, &msg, &payload)
	if err != nil {
		t.Fatal(err)
	}
	if maxKmh != 52.4 || !hasPath || title != "Overspeed DT-108: 52 km/jam di batas 40" ||
		msg != "Tingkat sedang, 10 detik di atas batas." ||
		payload != `{"limitKmh": 40, "severity": "major", "operatorId": "OPR-1001", "maxSpeedKmh": 52.4}` {
		t.Errorf("row %v %v; alert %q %q %s", maxKmh, hasPath, title, msg, payload)
	}
	if n := len(events(e.rec.take(), "alert")); n != 1 {
		t.Errorf("alert events = %d", n)
	}
}

// testAlertsOnce (Q-P3-4): each worker alert without its own event table, queued twice (a batch replayed after a
// crash), gives one row and one publish. The old worker wrote idle, tamper, geofence, offline and hm_missing twice.
func testAlertsOnce(t *testing.T, e *env) {
	p, _ := newProc(t, e, procOpts{})
	at := time.UnixMilli(tLate + 333_000)
	unit, session := ptr("DT-108"), int64(987_654)
	list := []alert.New{
		{Type: "idle", Severity: sevInfo, UnitID: unit, Title: "idle", CreatedAt: at},
		{Type: "fuel_anomaly", Severity: sevWarning, UnitID: unit, Title: "tamper", CreatedAt: at},
		{
			Type: "geofence_violation", Severity: sevCritical, UnitID: unit, RefTable: ptr("geofence"), Title: "gf",
			CreatedAt: at, Payload: json.RawMessage(`{"geofenceId":"GF-X"}`),
		},
		{Type: "standby_moving", Severity: sevWarning, UnitID: unit, Title: "standby", CreatedAt: at},
		{Type: "offline", Severity: sevWarning, UnitID: unit, Title: "offline", CreatedAt: at},
		{
			Type: "hm_missing", Severity: sevInfo, UnitID: unit, RefTable: ptr("operator_session"), RefID: &session,
			Title: "hm", CreatedAt: at,
		},
	}
	for range 2 {
		for _, a := range list {
			p.alert(a)
		}
		flush(t, p)
	}
	for _, a := range list {
		if n := queryInt(t, e, `SELECT count(*) FROM alert WHERE type = $1 AND unit_id = $2 AND created_at = $3`,
			a.Type, *unit, at); n != 1 {
			t.Errorf("%s rows = %d, want 1", a.Type, n)
		}
	}
	if n := len(events(e.rec.take(), "alert")); n != len(list) {
		t.Errorf("alert events = %d, want %d (one per alert)", n, len(list))
	}
}

func testZones(t *testing.T, e *env) {
	p, _ := newProc(t, e, procOpts{})
	p.setUnit(liveUnit("DT-201", nil))
	out := interpretation(tLate, geo.XY{})
	out.Exited = []interp.ZoneExit{{Geofence: p.sc.Geofences.Get("GF-LZ-01"), EnteredAt: tLate - 60_400, ExitedAt: tLate, MaxSpeedKmh: 12.3}}
	out.Entered = []*geo.Geofence{p.sc.Geofences.Get("GF-DZ-T1")}
	p.it = &stubInterp{out: out}
	p.HandleTelemetry(tlm("DT-201", tLate, nil))
	flush(t, p)
	var dwell int
	var maxKmh float32
	err := e.pool.QueryRow(t.Context(), `SELECT dwell_s, max_speed_kmh FROM geofence_event WHERE unit_id = 'DT-201'
		AND geofence_id = 'GF-LZ-01' AND entered_at = $1`, time.UnixMilli(tLate-60_400)).Scan(&dwell, &maxKmh)
	if err != nil {
		t.Fatal(err)
	}
	pubs := e.rec.take()
	got := events(pubs, "zone")
	want := []string{
		`{"type":"zone","data":{"unitId":"DT-201","geofenceId":"GF-LZ-01","kind":"exit","ts":"` + isoMs(tLate) + `"}}`,
		`{"type":"zone","data":{"unitId":"DT-201","geofenceId":"GF-DZ-T1","kind":"enter","ts":"` + isoMs(tLate) + `"}}`,
	}
	if dwell != 60 || maxKmh != 12.3 || strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("dwell %d max %v events\n%s", dwell, maxKmh, strings.Join(got, "\n"))
	}
	// each event also goes to the unit channel with the same bytes
	if len(pubs) < 4 || pubs[1].Channel != realtime.ChannelUIUnit("DT-201") || pubs[1].Payload != pubs[0].Payload {
		t.Errorf("unit channel publishes = %v", pubs)
	}
}
