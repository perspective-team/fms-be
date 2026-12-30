package worker

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/perspective-team/fms-be/internal/geo"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/realtime"
)

// Cases of W:processor.test.ts and W:sessions.test.ts added up to 6c092b5: what the control room changes, and data that
// arrives late.

func testDumpBeforeCycle(t *testing.T, e *env) {
	for _, c := range []struct {
		payload *float64
		sensor  string
	}{{nil, "null"}, {ptr(0.0), "false"}, {ptr(85.2), "true"}} {
		p, d := newProc(t, e, procOpts{})
		end := tsBase + 60_000
		out := interpretation(end, geo.XY{X: 5})
		out.Cycle = &cycleRecord{
			Status: cycleValid, LoadGeofenceID: ptr("GF-LZ-01"), MaterialCode: ptr("OB"), DumpGeofenceID: ptr("GF-DZ-T1"),
			DumpArriveAt: ptr(float64(end - 30_000)), DumpEndAt: end, LoadEndAt: end - 300_000,
		}
		p.it = &stubInterp{out: out}
		p.setUnit(liveUnit("DT-101", nil))
		p.HandleTelemetry(tlm("DT-101", end, func(x *realtime.Telemetry) { x.Payload = c.payload }))
		want := []string{"dump DT-101 GF-DZ-T1 " + c.sensor, fmt.Sprintf("cycle DT-101 F1 %d", end)}
		if !slices.Equal(d.calls, want) {
			t.Errorf("calls = %v, want %v", d.calls, want)
		}
	}
}

// oldTrip books a valid trip of sessDT that ended at end and returns its row.
func oldTrip(t *testing.T, e *env, p *Processor, end time.Time) (status, reason string) {
	t.Helper()
	ms := end.UnixMilli()
	p.handleCycle(p.units[sessDT], &cycleRecord{
		Status: cycleValid, MaterialCode: ptr("OB"), MeasuredPayload: ptr(40.0), LoadEndAt: ms - 1_200_000, DumpEndAt: ms,
	}, ms, nil)
	flush(t, p)
	if err := e.pool.QueryRow(t.Context(), `SELECT status, coalesce(suspect_reason, '') FROM cycle
		WHERE unit_id = $1 AND dump_end_at = $2`, sessDT, end).Scan(&status, &reason); err != nil {
		t.Fatal(err)
	}
	return status, reason
}

func cleanOldTrips(t *testing.T, e *env) {
	t.Helper()
	exec(t, e, `DELETE FROM cycle WHERE unit_id = $1 AND dump_end_at < '2021-01-01'`, sessDT)
	exec(t, e, `DELETE FROM shift_close WHERE shift_date < '2021-01-01'`)
}

// A late trip that the control room already added, or of a closed shift, is kept for a check but not counted.
func testLateTrips(t *testing.T, e *env) {
	cleanOldTrips(t, e)
	defer cleanOldTrips(t, e)
	p := sessProc(t, e, nil)
	add := func(hhmm, source string) {
		exec(t, e, `INSERT INTO cycle (unit_id, material_code, shift_date, shift_code, load_end_at, dump_end_at, payload, status, source)
			VALUES ($1, 'OB', $2, 'DS', $3, $3, 40, 'manual', $4)`, sessDT, sessDay, sessAt(hhmm), source)
	}
	check := func(hhmm, status, reason string, rit int) {
		t.Helper()
		e.rec.take()
		gotStatus, gotReason := oldTrip(t, e, p, sessAt(hhmm).Add(23*time.Second))
		if gotStatus != status || gotReason != reason || p.units[sessDT].Rit != rit {
			t.Errorf("%s = %s %q rit %d, want %s %q %d", hhmm, gotStatus, gotReason, p.units[sessDT].Rit, status, reason, rit)
		}
		evs := events(e.rec.take(), "cycle")
		if len(evs) != 1 || !strings.Contains(evs[0], `"status":"`+status+`"`) ||
			strings.Contains(evs[0], `"unitDayRit":null`) != (status == cycleSuspect) {
			t.Errorf("%s event = %v", hhmm, evs)
		}
	}
	add("02:15", "manual")
	check("02:15", cycleSuspect, "duplicate", 0)
	add("03:00", "geofence") // a trip of the unit that was only corrected is not an added one
	check("03:00", cycleValid, "", 1)
	exec(t, e, `INSERT INTO shift_close (shift_date, shift_code, closed_by, closed_at) VALUES ($1, 'DS', 'dispatcher', $2)`,
		sessDay, sessAt("10:30"))
	check("04:00", cycleSuspect, "shift_closed", 1)
}

// The cycle event carries the trips of the production day, which starts again at 06.00 WITA (22.00Z).
func testCycleDayCounts(t *testing.T, e *env) {
	cleanOldTrips(t, e)
	defer cleanOldTrips(t, e)
	p := sessProc(t, e, nil)
	u := p.units[sessDT]
	for _, c := range []struct {
		at   string
		op   *string
		want string
	}{
		{"2020-03-02T09:30:00Z", ptr(sessOpr), `"shiftDate":"2020-03-02","shiftCode":"DS","operatorRit":1,"operatorDayRit":1,"unitDayRit":1}}`},
		// past 18.00 without a new login: the shift starts at 1, the day goes on
		{"2020-03-02T10:30:00Z", ptr(sessOpr), `"shiftDate":"2020-03-02","shiftCode":"NS","operatorRit":1,"operatorDayRit":2,"unitDayRit":2}}`},
		// without an operator only the unit goes up
		{"2020-03-02T21:30:00Z", nil, `"shiftDate":"2020-03-02","shiftCode":"NS","operatorRit":null,"operatorDayRit":null,"unitDayRit":3}}`},
		// loaded 05.50, dumped 06.10: a new production day
		{"2020-03-02T22:10:00Z", ptr(sessOpr), `"shiftDate":"2020-03-03","shiftCode":"DS","operatorRit":1,"operatorDayRit":1,"unitDayRit":1}}`},
	} {
		end, err := time.Parse(time.RFC3339, c.at)
		if err != nil {
			t.Fatal(err)
		}
		u.SessionOperatorID, u.NoOperator = defined(c.op), ptr(c.op == nil)
		e.rec.take()
		oldTrip(t, e, p, end)
		if evs := events(e.rec.take(), "cycle"); len(evs) != 1 || !strings.HasSuffix(evs[0], c.want) {
			t.Errorf("%s: events %v, want one ending in %s", c.at, evs, c.want)
		}
	}
}

// cycles_corrected counts again from the database, trips still queued included; every unit gets a number, also 0.
func testCyclesCorrected(t *testing.T, e *env) {
	cleanOldTrips(t, e)
	defer cleanOldTrips(t, e)
	p := sessProc(t, e, nil)
	p.Now = sessAt("05:00").UnixMilli()
	end := sessAt("04:00").UnixMilli()
	p.handleCycle(p.units[sessDT], &cycleRecord{
		Status: cycleValid, MaterialCode: ptr("OB"), LoadEndAt: end - 600_000, DumpEndAt: end,
	}, end, nil)
	p.units[sessDT].Rit = 9
	other := p.units["DT-102"]
	other.Rit, other.RitShiftKey = 7, "2020-03-02:DS"
	raw := `{"type":"cycles_corrected","ts":"2020-03-02T05:00:00.000Z","actor":"dispatcher"}`
	handle(t, p, raw)
	if u := p.units[sessDT]; u.Rit != 1 || u.RitShiftKey != "2020-03-02:DS" || other.Rit != 0 {
		t.Errorf("rit %d %s, other %d", u.Rit, u.RitShiftKey, other.Rit)
	}
	exec(t, e, `UPDATE cycle SET status = 'suspect' WHERE unit_id = $1 AND dump_end_at = $2`, sessDT, time.UnixMilli(end))
	handle(t, p, raw) // the same second again: a reload is not deduplicated
	if got := p.units[sessDT].Rit; got != 0 {
		t.Errorf("rit after the second correction = %d", got)
	}
}

func testHmOffset(t *testing.T, e *env) {
	p, _ := newProc(t, e, procOpts{})
	const id = "DT-103"
	defer exec(t, e, `UPDATE unit SET hm_offset = 0 WHERE id = $1`, id)
	p.it = &stubInterp{out: interpretation(tsBase+60_000, geo.XY{X: 5})}
	p.setUnit(liveUnit(id, func(u *LiveUnit) { u.Hm = num(100) }))
	reload := base("units_changed", tsBase, "dispatcher") + `,"unitId":"` + id + `"}`
	exec(t, e, `UPDATE unit SET hm_offset = 19.6 WHERE id = $1`, id)
	for range 2 { // a parked unit moves at once, and only once
		handle(t, p, reload)
		if hm := p.units[id].Hm; hm == nil || math.Abs(float64(*hm)-119.6) > 1e-9 {
			t.Fatalf("hm after units_changed = %v", hm)
		}
	}
	p.HandleTelemetry(tlm(id, tsBase+60_000, func(x *realtime.Telemetry) { x.HM = ptr(100.44) }))
	if hm := p.units[id].Hm; hm == nil || math.Abs(float64(*hm)-120.04) > 1e-9 {
		t.Errorf("hm from telemetry = %v", hm)
	}
	var lite UnitLite
	for _, l := range p.LiteUnits("") {
		if l.ID == id {
			lite = l
		}
	}
	if lite.Hm == nil || *lite.Hm != 120 {
		t.Errorf("lite hm = %v, want 120", lite.Hm)
	}
	flush(t, p)
	var hm float64
	if err := e.pool.QueryRow(t.Context(), `SELECT hm FROM telemetry WHERE unit_id = $1 AND ts = $2`, id, time.UnixMilli(tsBase+60_000)).
		Scan(&hm); err != nil || hm != 120 { // the column keeps 1 decimal
		t.Errorf("trail hm = %v, %v", hm, err)
	}
}

func testStandbyMoving(t *testing.T, e *env) {
	p, _ := newProc(t, e, procOpts{})
	p.setUnit(liveUnit("DT-105", func(u *LiveUnit) {
		u.Status, u.OpStatus, u.OpReason, u.OpSource = mining.StatusStandby, mining.StatusStandby, ptr("S06"), sourceDispatcher
	}))
	drive := func(s int64, kmh float64) {
		p.it = &stubInterp{out: interpretation(tsBase+s*1000, geo.XY{X: 5})}
		p.HandleTelemetry(tlm("DT-105", tsBase+s*1000, func(x *realtime.Telemetry) { x.SpeedKmh = kmh }))
		flush(t, p)
	}
	alerts := func() int {
		return queryInt(t, e, `SELECT count(*) FROM alert WHERE type = 'standby_moving' AND unit_id = 'DT-105'
			AND title = 'DT-105 bergerak saat Standby'`)
	}
	drive(10, 20)
	drive(50, 0) // stopped: counting starts again
	drive(60, 20)
	drive(110, 20)
	if n := alerts(); n != 0 {
		t.Fatalf("alerts within a minute = %d", n)
	}
	drive(125, 20)
	drive(200, 20)
	if n := alerts(); n != 1 || p.units["DT-105"].Status != mining.StatusStandby {
		t.Errorf("alerts = %d, status %s", n, p.units["DT-105"].Status)
	}
	// set again by the control room: a new minute, a new alert
	handle(t, p, base("status_set", tsBase+210_000, "dispatcher")+
		`,"unitId":"DT-105","status":"standby","reasonCode":"S01","source":"dispatcher"}`)
	drive(220, 20)
	drive(281, 20)
	if n := alerts(); n != 2 {
		t.Errorf("alerts after a new Standby = %d, want 2", n)
	}
}

func statusRaw(ts int64, actor, status, reason, source, extra string) string {
	r := jsNull
	if reason != "" {
		r = `"` + reason + `"`
	}
	return base("status_set", ts, actor) + `,"unitId":"DT-103","status":"` + status + `","reasonCode":` + r + `,"source":"` +
		source + `"` + extra + `}`
}

// A status the tablet stored while offline does not undo a newer one of the control room.
func testQueuedStatus(t *testing.T, e *env) {
	p, _ := newProc(t, e, procOpts{})
	p.setUnit(liveUnit("DT-103", nil))
	u := p.units["DT-103"]
	handle(t, p, statusRaw(tsBase+60_000, "x", "standby", "S02", sourceDispatcher, ""))
	handle(t, p, statusRaw(tsBase+30_000, "x", "standby", "S01", sourceTablet, `,"queued":true`))
	if deref(u.OpReason) != "S02" {
		t.Errorf("older queued status won: %s", deref(u.OpReason))
	}
	handle(t, p, statusRaw(tsBase+90_000, "x", "standby", "S03", sourceTablet, `,"queued":true`))
	if deref(u.OpReason) != "S03" {
		t.Errorf("newer queued status ignored: %s", deref(u.OpReason))
	}
}

func testQueuedAfterRepair(t *testing.T, e *env) {
	p, _ := newProc(t, e, procOpts{})
	p.setUnit(liveUnit("DT-103", func(u *LiveUnit) {
		u.OpStatus, u.Status, u.SessionOperatorID = mining.StatusBreakdown, mining.StatusBreakdown, defined(ptr("OPR-1001"))
	}))
	handle(t, p, base("breakdown_updated", tsBase+60_000, "dispatcher")+`,"unitId":"DT-103","breakdownId":null,"status":"resolved"}`)
	handle(t, p, statusRaw(tsBase+59_000, "x", "standby", "S01", sourceTablet, `,"queued":true`))
	if r := deref(p.units["DT-103"].OpReason); r != "S06" {
		t.Errorf("reason = %s, want S06", r)
	}
}

// A late status of the simulated operator does not undo the tablet, nor use up the dedupe key of the same tap.
func testLateSimStatus(t *testing.T, e *env) {
	p, _ := newProc(t, e, procOpts{})
	p.setUnit(liveUnit("DT-103", nil))
	u := p.units["DT-103"]
	handle(t, p, base("operator_session", tsBase, sessOpr)+`,"unitId":"DT-103","operatorId":"`+sessOpr+`","sessionId":5}`)
	handle(t, p, statusRaw(tsBase, sessOpr, "standby", "S06", sourceTablet, ""))
	handle(t, p, statusRaw(tsBase, "sim_operator", "operating", "", sourceTablet, ""))
	if u.OpStatus != mining.StatusStandby || deref(u.OpReason) != "S06" {
		t.Errorf("sim status won: %s %s", u.OpStatus, deref(u.OpReason))
	}
	handle(t, p, statusRaw(tsBase, sessOpr, "operating", "", sourceTablet, ""))
	if u.OpStatus != mining.StatusOperating {
		t.Errorf("tablet status in the same second dropped: %s", u.OpStatus)
	}
}

// The control room replaces the operator mid-shift: the trips and a new interval are his, the next shift is the roster's
// again, and the unit he was on loses him.
func testSimOperatorReplaced(t *testing.T, e *env) {
	cleanSessions(t, e)
	p := sessProc(t, e, nil)
	other := p.units["DT-102"]
	other.SimOperatorID = defined(ptr(sessOpr))
	handle(t, p, simEv("login", simLoginTS, "OPR-1002"))
	u := p.units[sessDT]
	since := u.Since
	now := sessAt("02:00").UnixMilli()
	u.Since = min(u.Since, now-1000)
	handle(t, p, simEv("login", jsjson.ISO(sessAt("02:00")), sessOpr))
	if got := deref(p.operatorFor(sessDT, now+60_000)); got != sessOpr {
		t.Errorf("operator this shift = %s", got)
	}
	if got := deref(p.operatorFor(sessDT, sessAt("11:00").UnixMilli())); got != "OPR-1003" {
		t.Errorf("operator next shift = %s, want the roster", got)
	}
	if u.Since != now || u.LogShiftKey != "2020-03-02:DS" {
		t.Errorf("no new interval: since %d (was %d) key %s", u.Since, since, u.LogShiftKey)
	}
	if other.SimOperatorID.Val != nil {
		t.Errorf("other unit keeps %s", *other.SimOperatorID.Val)
	}
	want := `"unitId":"DT-102"`
	if evs := events(e.rec.take(), "operator_changed"); len(evs) == 0 || !strings.Contains(strings.Join(evs, ""), want) {
		t.Errorf("operator_changed = %v", evs)
	}
}
