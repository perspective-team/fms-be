package worker

// The ops path (W:processor.ts:772-1160): one case per ops type (rows, Redis bytes, a repeated event with the same
// dedupe key is ignored), the "breakdown selesai" case of W:processor.test.ts, the handler half of
// W:processor-materials.test.ts "order_acked/operator_session tidak saling menelan" and the W:sessions.test.ts cases
// Task 16 deferred. Own fixture database (TestOpsWithBka), cases run in order.

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/perspective-team/fms-be/internal/alert"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/opsession"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/realtime"
)

func TestOpsWithBka(t *testing.T) {
	rdb := testenv.Redis(t)
	rec := &recorder{}
	rdb.AddHook(rec)
	e := &env{pool: loadBka(t), rdb: rdb, rec: rec}
	cases := []struct {
		name string
		fn   func(*testing.T, *env)
	}{
		{"StatusSet", testOpsStatusSet},
		{"BreakdownLifecycle", testOpsBreakdown},
		{"BreakdownResolvedStatus", testOpsBreakdownResolvedStatus},
		{"OrderAcked", testOpsOrderAcked},
		{"FleetAssigned", testOpsFleetAssigned},
		{"Refuel", testOpsRefuel},
		{"Weather", testOpsWeather},
		{"OperatorSessionHoldLogin", testOpsOperatorSession},
		{"TabletShiftEnd", testOpsTabletShiftEnd},
		{"SessionHMFilled", testOpsSessionHMFilled},
		{"SimLogin", testOpsSimLogin},
		{"SimLoginTabletHeld", testOpsSimLoginTablet},
		{"SimLogout", testOpsSimLogout},
		{"SimLogoutClosed", testOpsSimLogoutClosed},
		{"SimLoginReplayed", testOpsSimLoginReplayed},
		{"SimLoginClearsHold", testOpsSimLoginClearsHold},
		{"SimSessionsClosedAfterLogin", testOpsSimSessionsClosed},
		{"SimBreakdownResolved", testOpsSimBreakdownResolved},
		// 6c092b5 (control_test.go)
		{"QueuedStatus", testQueuedStatus},
		{"QueuedAfterRepair", testQueuedAfterRepair},
		{"LateSimStatus", testLateSimStatus},
		{"SimOperatorReplaced", testSimOperatorReplaced},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { c.fn(t, e) })
	}
}

func TestOpsPublishedTypes(t *testing.T) {
	jsjson.CheckType(t, reflect.TypeOf(BreakdownUpdated{}))
}

func handle(t *testing.T, p *Processor, raw string) {
	t.Helper()
	if err := p.HandleOps(t.Context(), ops(t, raw)); err != nil {
		t.Fatal(err)
	}
}

// handleTwice handles raw, flushes, then handles it again: the repeat must queue nothing and publish nothing.
func handleTwice(t *testing.T, e *env, p *Processor, raw string) []pub {
	t.Helper()
	handle(t, p, raw)
	flush(t, p)
	pubs := e.rec.take()
	handle(t, p, raw)
	if p.w.Backlog() != 0 {
		t.Errorf("repeated %s queued %d jobs", raw, p.w.Backlog())
	}
	flush(t, p)
	if again := e.rec.take(); len(again) != 0 {
		t.Errorf("repeated event published %v", again)
	}
	return pubs
}

func isoAt(ms int64) string { return jsjson.ISO(time.UnixMilli(ms)) }

func base(typ string, ms int64, actor string) string {
	return `{"type":"` + typ + `","ts":"` + isoAt(ms) + `","actor":"` + actor + `"`
}

func testOpsStatusSet(t *testing.T, e *env) {
	p, _ := newProc(t, e, procOpts{})
	p.setUnit(liveUnit("DT-102", nil))
	pubs := handleTwice(t, e, p,
		base("status_set", tsBase, "dispatcher")+`,"unitId":"DT-102","status":"standby","reasonCode":"S06","source":"dispatcher"}`)
	u := p.units["DT-102"]
	if u.OpStatus != mining.StatusStandby || deref(u.OpReason) != "S06" || u.OpSource != "dispatcher" ||
		u.Status != mining.StatusStandby || len(pubs) != 0 {
		t.Errorf("unit %s %s %s %s, pubs %v", u.OpStatus, deref(u.OpReason), u.OpSource, u.Status, pubs)
	}
	if n := queryInt(t, e, `SELECT count(*) FROM unit_state_log WHERE unit_id = 'DT-102' AND started_at = $1
		AND status = 'standby' AND reason_code = 'S06' AND source = 'dispatcher'`, time.UnixMilli(tsBase)); n != 1 {
		t.Errorf("status rows = %d", n)
	}
}

func uiPubs(unitID, payload string) []pub {
	return []pub{{realtime.ChannelUIEvents, payload}, {realtime.ChannelUIUnit(unitID), payload}}
}

func eqPubs(t *testing.T, what string, got, want []pub) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s publishes:\n got %v\nwant %v", what, got, want)
	}
}

func testOpsBreakdown(t *testing.T, e *env) {
	const id = "DT-104"
	exec(t, e, `UPDATE breakdown SET status = 'resolved' WHERE unit_id = $1 AND status <> 'resolved'`, id)
	p, _ := newProc(t, e, procOpts{})
	p.setUnit(liveUnit(id, func(u *LiveUnit) { u.Hm = num(1500.5) }))
	bd, alertID := checkBreakdownReported(t, e, p, id)
	bdJSON := func(st string) string {
		return fmt.Sprintf(`{"type":"breakdown_updated","data":{"id":%d,"unitId":"%s","status":"%s"}}`, bd, id, st)
	}

	// a mechanic arrives
	stage := tsBase + 60_000
	pubs := handleTwice(t, e, p, base("breakdown_updated", stage, "maintenance")+
		`,"unitId":"`+id+`","breakdownId":null,"status":"in_repair"}`)
	if n := queryInt(t, e, `SELECT count(*) FROM breakdown WHERE id = $1 AND status = 'in_repair'
		AND mechanic_arrived_at = $2 AND acknowledged_at = $2`, bd, time.UnixMilli(stage)); n != 1 {
		t.Errorf("in_repair rows = %d", n)
	}
	eqPubs(t, "in_repair", pubs, uiPubs(id, bdJSON("in_repair")))
	checkBreakdownResolved(t, e, p, id, bd, alertID, bdJSON("resolved"))
}

// checkBreakdownReported: breakdown and alert rows and the published bytes; returns the breakdown and alert ids.
func checkBreakdownReported(t *testing.T, e *env, p *Processor, id string) (bd, alertID int64) {
	t.Helper()
	label := p.sc.Locator.Describe(116.85, -0.62).Label
	opID := p.operatorFor(id, tsBase)
	pubs := handleTwice(t, e, p, base("breakdown_reported", tsBase, "OPR-1001")+
		`,"unitId":"`+id+`","breakdownId":null,"categoryCode":"B08"}`)
	u := p.units[id]
	if u.OpStatus != mining.StatusBreakdown || u.OpSource != sourceTablet || u.Status != mining.StatusBreakdown ||
		u.BdEngineS == nil || *u.BdEngineS != 0 {
		t.Errorf("unit %s %s %s %v", u.OpStatus, u.OpSource, u.Status, u.BdEngineS)
	}
	var opRow, desc *string
	var cat, src, loc, status string
	var lon, lat, hm float64
	var reported time.Time
	err := e.pool.QueryRow(t.Context(), `SELECT id, operator_id, category_code, description, source, location_label,
		ST_X(geom), ST_Y(geom), reported_at, hm_at_report::float8, status FROM breakdown WHERE unit_id = $1 AND reported_at = $2`,
		id, time.UnixMilli(tsBase)).Scan(&bd, &opRow, &cat, &desc, &src, &loc, &lon, &lat, &reported, &hm, &status)
	if err != nil {
		t.Fatal(err)
	}
	got := fmt.Sprintf("%s|%s|%v|%s|%s|%v|%v|%v|%s", jsStr(opRow), cat, desc, src, loc, lon, lat, hm, status)
	if want := jsStr(opID) + "|B08|<nil>|tablet|" + label + "|116.85|-0.62|1500.5|reported"; got != want {
		t.Errorf("breakdown %s, want %s", got, want)
	}
	var payloadCat string
	var payloadOp *string
	err = e.pool.QueryRow(t.Context(), `SELECT id, payload->>'categoryCode', payload->>'operatorId' FROM alert
		WHERE ref_table = 'breakdown' AND ref_id = $1`, bd).Scan(&alertID, &payloadCat, &payloadOp)
	if err != nil {
		t.Fatal(err)
	}
	if payloadCat != "B08" || !eqStr(payloadOp, opID) {
		t.Errorf("alert payload %s %v", payloadCat, payloadOp)
	}
	alertJSON := fmt.Sprintf(`{"type":"alert","data":{"id":%d,"type":"breakdown","severity":"critical","unitId":"%s",`+
		`"title":"%s breakdown: Kecelakaan / insiden","message":"Dilaporkan dari tablet operator. Tugaskan mekanik dari `+
		`papan Breakdown.","locationLabel":"%s","status":"open","createdAt":"%s","targetRoles":["dispatcher",`+
		`"maintenance","safety"],"lat":-0.62,"lon":116.85}}`, alertID, id, id, label, isoAt(tsBase))
	bdJSON := fmt.Sprintf(`{"type":"breakdown_updated","data":{"id":%d,"unitId":"%s","status":"reported"}}`, bd, id)
	eqPubs(t, "reported", pubs, append(uiPubs(id, alertJSON), uiPubs(id, bdJSON)...))
	return bd, alertID
}

// checkBreakdownResolved: engine seconds rounded, hm, alert closed, unit back on duty.
func checkBreakdownResolved(t *testing.T, e *env, p *Processor, id string, bd, alertID int64, resolvedJSON string) {
	t.Helper()
	done := tsBase + 120_000
	u := p.units[id]
	u.BdEngineS, u.Hm = num(125.5), num(1501.5)
	pubs := handleTwice(t, e, p, base("breakdown_updated", done, "maintenance")+
		`,"unitId":"`+id+`","breakdownId":`+fmt.Sprint(bd)+`,"status":"resolved"}`)
	if n := queryInt(t, e, `SELECT count(*) FROM breakdown WHERE id = $1 AND status = 'resolved' AND resolved_at = $2
		AND engine_seconds = 126 AND hm_at_resolve = 1501.5`, bd, time.UnixMilli(done)); n != 1 {
		t.Errorf("resolved rows = %d", n)
	}
	if n := queryInt(t, e, `SELECT count(*) FROM alert WHERE id = $1 AND status = 'resolved'`, alertID); n != 1 {
		t.Errorf("alert not resolved")
	}
	if got := events(pubs, "alert_updated"); len(got) != 1 || !strings.Contains(got[0], `"status":"resolved"`) {
		t.Errorf("alert_updated = %v", got)
	}
	if n := len(pubs); n != 4 || pubs[2].Payload != resolvedJSON || pubs[3].Channel != realtime.ChannelUIUnit(id) {
		t.Errorf("resolve publishes %v", pubs)
	}
	if u.OpStatus != mining.StatusOperating || u.OpReason != nil || u.BdEngineS != nil || u.OpSince != done ||
		u.OpSource != sourceTablet {
		t.Errorf("after repair %s %v %v %d %s", u.OpStatus, u.OpReason, u.BdEngineS, u.OpSince, u.OpSource)
	}
}

// W:processor.test.ts "breakdown selesai": tablet unit Standby S06, no session Operasi, held unit Standby S14. Writer
// jobs are not run (the old test stubs the writer).
func testOpsBreakdownResolvedStatus(t *testing.T, e *env) {
	p, _ := newProc(t, e, procOpts{})
	bdUnit := func(mod func(u *LiveUnit)) func(u *LiveUnit) {
		return func(u *LiveUnit) {
			u.OpStatus, u.Status = mining.StatusBreakdown, mining.StatusBreakdown
			if mod != nil {
				mod(u)
			}
		}
	}
	p.setUnit(liveUnit("DT-101", bdUnit(func(u *LiveUnit) { u.SessionOperatorID = defined(ptr("OPR-1001")) })))
	p.setUnit(liveUnit("DT-102", bdUnit(nil)))
	p.setUnit(liveUnit("DT-103", bdUnit(func(u *LiveUnit) { u.NoOperator = ptr(true) })))
	for n, id := range []string{"DT-101", "DT-102", "DT-103"} {
		handle(t, p, base("breakdown_updated", tsBase+int64(n+1)*1000, "maintenance")+
			`,"unitId":"`+id+`","breakdownId":`+fmt.Sprint(n+1)+`,"status":"resolved"}`)
	}
	a, b, c := p.units["DT-101"], p.units["DT-102"], p.units["DT-103"]
	if a.OpStatus != mining.StatusStandby || deref(a.OpReason) != "S06" || a.Status != mining.StatusStandby {
		t.Errorf("DT-101 %s %s %s", a.OpStatus, deref(a.OpReason), a.Status)
	}
	if b.OpStatus != mining.StatusOperating || b.OpReason != nil {
		t.Errorf("DT-102 %s %v", b.OpStatus, b.OpReason)
	}
	if c.OpStatus != mining.StatusStandby || deref(c.OpReason) != "S14" || deref(c.Reason) != "S14" {
		t.Errorf("DT-103 %s %s %s", c.OpStatus, deref(c.OpReason), deref(c.Reason))
	}
}

type ackDispatch struct {
	*stubDispatch
	calls []string
}

func (d *ackDispatch) OnOrderAcked(orderID int64, unitID string, tsMs int64, operatorID *string) {
	d.calls = append(d.calls, fmt.Sprintf("%d %s %d %v", orderID, unitID, tsMs, jsStr(operatorID)))
}

// Also the handler half of W:processor-materials.test.ts "order_acked beda order dan operator_session beda operator
// tidak saling menelan".
func testOpsOrderAcked(t *testing.T, e *env) {
	p, _ := newProc(t, e, procOpts{})
	d := &ackDispatch{stubDispatch: &stubDispatch{}}
	p.SetDispatcher(d)
	p.setUnit(liveUnit("DT-101", func(u *LiveUnit) {
		u.SessionOperatorID, u.NoOperator, u.SimOperatorID = defined[string](nil), ptr(false), defined[string](nil)
	}))
	b := base("order_acked", tsBase, "a") + `,"unitId":"DT-101"`
	handle(t, p, b+`,"orderId":1}`)
	handle(t, p, b+`,"orderId":2}`)
	handle(t, p, b+`,"orderId":2}`) // repeated: ignored
	want := []string{fmt.Sprintf("1 DT-101 %d null", tsBase), fmt.Sprintf("2 DT-101 %d null", tsBase)}
	if !reflect.DeepEqual(d.calls, want) {
		t.Errorf("onOrderAcked %v", d.calls)
	}
	s := base("operator_session", tsBase, "a") + `,"unitId":"DT-101"`
	handle(t, p, s+`,"operatorId":null,"sessionId":4,"hold":true}`)
	handle(t, p, s+`,"operatorId":"OPR-1001","sessionId":5}`)
	handle(t, p, b+`,"orderId":3}`)
	if u := p.units["DT-101"]; deref(u.SessionOperatorID.Val) != "OPR-1001" ||
		d.calls[2] != fmt.Sprintf("3 DT-101 %d OPR-1001", tsBase) {
		t.Errorf("sessionOperatorId %v, calls %v", u.SessionOperatorID.Val, d.calls)
	}
	if len(e.rec.take()) != 0 || p.w.Backlog() != 0 {
		t.Error("order_acked must not publish or write")
	}
}

func testOpsFleetAssigned(t *testing.T, e *env) {
	p, _ := newProc(t, e, procOpts{})
	ev := base("fleet_assigned", tsBase, "dispatcher") + `,"unitId":"DT-101","fleetId":"F2"}`
	handle(t, p, ev)
	info, _ := p.sc.Units.Get("DT-101")
	if deref(info.FleetID) != "F2" {
		t.Fatalf("fleet = %v", info.FleetID)
	}
	info.FleetID = ptr("F3")
	p.sc.Units.Set("DT-101", info)
	handle(t, p, ev) // repeated: ignored
	if info, _ = p.sc.Units.Get("DT-101"); deref(info.FleetID) != "F3" {
		t.Errorf("repeat applied: fleet = %v", info.FleetID)
	}
	handle(t, p, base("fleet_assigned", tsBase, "dispatcher")+`,"unitId":"DT-101","fleetId":null}`)
	if info, _ = p.sc.Units.Get("DT-101"); info.FleetID != nil {
		t.Errorf("fleet = %v, want null", info.FleetID)
	}
	handle(t, p, base("fleet_assigned", tsBase, "dispatcher")+`,"unitId":"XX-999","fleetId":"F1"}`) // unknown unit
	if len(e.rec.take()) != 0 || p.w.Backlog() != 0 {
		t.Error("fleet_assigned must not publish or write")
	}
}

func testOpsRefuel(t *testing.T, e *env) {
	const id = "DT-105"
	p, _ := newProc(t, e, procOpts{})
	p.setUnit(liveUnit(id, func(u *LiveUnit) { u.TotalAtLastRefuel, u.FuelTotal = num(800), num(1000) }))
	ev := base("refuel_recorded", tsBase, "fuelman") + `,"unitId":"` + id +
		`","liters":300.5,"source":"FS","fuelman":"FM-1","hm":1234.5,"lon":116.85,"lat":-0.62}`
	pubs := handleTwice(t, e, p, ev)
	if u := p.units[id]; u.TotalAtLastRefuel == nil || *u.TotalAtLastRefuel != 1000 {
		t.Errorf("totalAtLastRefuel = %v", u.TotalAtLastRefuel)
	}
	var refuelID int64
	var liters, hm, consumed, devPct, fuelman, src string
	var lon, lat float64
	err := e.pool.QueryRow(t.Context(), `SELECT id, liters::text, hm::text, consumed_since_prev_l::text, deviation_pct::text,
		fuelman, source, ST_X(geom), ST_Y(geom) FROM refuel_event WHERE unit_id = $1 AND ts = $2`, id, time.UnixMilli(tsBase)).
		Scan(&refuelID, &liters, &hm, &consumed, &devPct, &fuelman, &src, &lon, &lat)
	if err != nil {
		t.Fatal(err)
	}
	got := fmt.Sprintf("%s|%s|%s|%s|%s|%s|%v|%v", liters, hm, consumed, devPct, fuelman, src, lon, lat)
	if want := "300.5|1234.5|200.0|33.44|FM-1|FS|116.85|-0.62"; got != want {
		t.Errorf("refuel %s, want %s", got, want)
	}
	dev := *mining.RefuelDeviationPct(300.5, 200)
	devJSON, _ := jsjson.Marshal(jsjson.Num(dev))
	var alertID int64
	var payloadDev, payloadLiters, payloadConsumed string
	err = e.pool.QueryRow(t.Context(), `SELECT id, payload->>'deviationPct', payload->>'liters', payload->>'consumed'
		FROM alert WHERE type = 'fuel_anomaly' AND ref_table = 'refuel_event' AND ref_id = $1`, refuelID).
		Scan(&alertID, &payloadDev, &payloadLiters, &payloadConsumed)
	if err != nil {
		t.Fatal(err)
	}
	if payloadDev != string(devJSON) || payloadLiters != "300.5" || payloadConsumed != "200" {
		t.Errorf("payload %s %s %s (dev %s)", payloadDev, payloadLiters, payloadConsumed, devJSON)
	}
	alertJSON := fmt.Sprintf(`{"type":"alert","data":{"id":%d,"type":"fuel_anomaly","severity":"warning","unitId":"%s",`+
		`"title":"Selisih fuel %s: 33,4%%","message":"Isi ulang 300.5 L, terbakar menurut flow meter 200 L sejak isi `+
		`sebelumnya.","locationLabel":"Fuel Station","status":"open","createdAt":"%s","targetRoles":["dispatcher",`+
		`"maintenance","manager"],"lat":-0.62,"lon":116.85}}`, alertID, id, id, isoAt(tsBase))
	eqPubs(t, "refuel", pubs, uiPubs(id, alertJSON))
	checkRefuelNoAlert(t, e, p, id, ev)
}

func checkRefuelNoAlert(t *testing.T, e *env, p *Processor, id, ev string) {
	t.Helper()
	// replayed batch (seenOps empty): ON CONFLICT, no second alert, nothing published
	q, _ := newProc(t, e, procOpts{})
	q.setUnit(liveUnit(id, func(u *LiveUnit) { u.TotalAtLastRefuel, u.FuelTotal = num(800), num(1000) }))
	handle(t, q, ev)
	flush(t, q)
	if n := queryInt(t, e, `SELECT count(*) FROM alert WHERE type = 'fuel_anomaly' AND unit_id = $1 AND created_at = $2`,
		id, time.UnixMilli(tsBase)); n != 1 || len(e.rec.take()) != 0 {
		t.Errorf("replay: alerts %d", n)
	}

	// matching flow meter: no alert; first refuel (no previous total): no deviation
	p.units[id].FuelTotal = num(1300.5)
	handle(t, p, base("refuel_recorded", tsBase+60_000, "fuelman")+`,"unitId":"`+id+`","liters":300.5,"source":"FS"}`)
	r, _ := newProc(t, e, procOpts{})
	r.setUnit(liveUnit(id, func(u *LiveUnit) { u.FuelTotal = num(500) }))
	handle(t, r, base("refuel_recorded", tsBase+120_000, "fuelman")+`,"unitId":"`+id+`","liters":100,"source":"FT-01"}`)
	flush(t, p)
	flush(t, r)
	if n := queryInt(t, e, `SELECT count(*) FROM refuel_event WHERE unit_id = $1 AND ts IN ($2, $3) AND geom IS NULL
		AND (deviation_pct = 0 OR (deviation_pct IS NULL AND consumed_since_prev_l IS NULL))`,
		id, time.UnixMilli(tsBase+60_000), time.UnixMilli(tsBase+120_000)); n != 2 {
		t.Errorf("refuel rows without alert = %d", n)
	}
	if got := e.rec.take(); len(got) != 0 {
		t.Errorf("published %v", got)
	}
}

func testOpsWeather(t *testing.T, e *env) {
	p, _ := newProc(t, e, procOpts{})
	open := queryInt(t, e, `SELECT count(*) FROM weather_log WHERE ended_at IS NULL`)
	pubs := handleTwice(t, e, p, base("weather_changed", tsBase, "dispatcher")+`,"condition":"hujan_lebat"}`)
	if n := queryInt(t, e, `SELECT count(*) FROM weather_log WHERE ended_at = $1`, time.UnixMilli(tsBase)); n != open {
		t.Errorf("closed %d, want %d", n, open)
	}
	if n := queryInt(t, e, `SELECT count(*) FROM weather_log WHERE ended_at IS NULL AND started_at = $1
		AND condition = 'hujan_lebat'`, time.UnixMilli(tsBase)); n != 1 || len(pubs) != 0 {
		t.Errorf("open rows %d, pubs %v", n, pubs)
	}
}

// W:sessions.test.ts "operator_session: hold dan login baru, demo_reset membersihkan tanda", plus simOperatorId
// cleared and the dedupe of a repeated event.
func testOpsOperatorSession(t *testing.T, e *env) {
	p := sessProc(t, e, nil)
	u := p.units[sessDT]
	u.SimOperatorID = defined(ptr("OPR-1003"))
	s := func(hhmm, tail string) string {
		return base("operator_session", sessAt(hhmm).UnixMilli(), "system") + `,"unitId":"` + sessDT + `"` + tail
	}
	hold := s("13:00", `,"operatorId":null,"sessionId":null,"hold":true}`)
	handle(t, p, hold)
	if u.NoOperator == nil || !*u.NoOperator || !u.SimOperatorID.Defined || u.SimOperatorID.Val != nil {
		t.Errorf("hold: noOperator %v sim %v", u.NoOperator, u.SimOperatorID)
	}
	u.NoOperator = ptr(false)
	handle(t, p, hold) // repeated: ignored
	if *u.NoOperator {
		t.Error("repeated operator_session applied")
	}
	handle(t, p, s("13:01", `,"operatorId":"`+sessOpr+`","sessionId":5}`))
	if *u.NoOperator || deref(u.SessionOperatorID.Val) != sessOpr {
		t.Errorf("login: noOperator %v session %v", *u.NoOperator, u.SessionOperatorID.Val)
	}
	handle(t, p, s("13:02", `,"operatorId":null,"sessionId":null,"hold":true}`))
	if !*u.NoOperator {
		t.Error("second hold not applied")
	}
	handle(t, p, base("demo_reset", sessAt("13:03").UnixMilli(), "admin")+`}`)
	flush(t, p)
	if *u.NoOperator || len(e.rec.take()) != 0 {
		t.Errorf("after demo_reset noOperator %v", *u.NoOperator)
	}
}

// W:sessions.test.ts "jalur tablet Shift selesai: operator_session hold dulu, baru status_set S07, baris S07 tanpa
// operator".
func testOpsTabletShiftEnd(t *testing.T, e *env) {
	p := sessProc(t, e, nil)
	u := p.units[sessDT]
	u.OpStatus = mining.StatusOperating
	u.SessionOperatorID = defined(ptr(sessOpr))
	exec(t, e, `DELETE FROM unit_state_log WHERE unit_id = $1`, sessDT)
	u.HasOpenLog = false
	at := sessAt("10:00").UnixMilli()
	handle(t, p, base("operator_session", at, sessOpr)+`,"unitId":"`+sessDT+`","operatorId":null,"sessionId":null,"hold":true}`)
	handle(t, p, base("status_set", at, sessOpr)+`,"unitId":"`+sessDT+`","status":"standby","reasonCode":"S07","source":"tablet"}`)
	flush(t, p)
	if n := queryInt(t, e, `SELECT count(*) FROM unit_state_log WHERE unit_id = $1 AND status = 'standby'
		AND reason_code = 'S07' AND ended_at IS NULL AND operator_id IS NULL`, sessDT); n != 1 {
		t.Errorf("open S07 rows without operator = %d", n)
	}
	if n := queryInt(t, e, `SELECT count(*) FROM unit_state_log WHERE unit_id = $1`, sessDT); n != 1 {
		t.Errorf("status rows = %d, want 1", n)
	}
}

// W:sessions.test.ts "session_hm_filled menutup alert hm_missing sesi itu dan mempublikasikan pembaruan".
func testOpsSessionHMFilled(t *testing.T, e *env) {
	p := sessProc(t, e, nil)
	s := insertTabletSession(t, e)
	a, err := alert.Insert(t.Context(), e.pool, alert.New{
		Type: "hm_missing", Severity: sevInfo, UnitID: ptr(sessDT), RefTable: ptr("operator_session"), RefID: ptr(s.ID),
		Title: "HM akhir " + sessDT + " belum diisi", TargetRoles: []string{roleDispatcher}, CreatedAt: sessAt("13:00"),
	})
	if err != nil {
		t.Fatal(err)
	}
	pubs := handleTwice(t, e, p, base("session_hm_filled", sessAt("14:00").UnixMilli(), sessOpr)+
		`,"unitId":"`+sessDT+`","sessionId":`+fmt.Sprint(s.ID)+`}`)
	if n := queryInt(t, e, `SELECT count(*) FROM alert WHERE id = $1 AND status = 'resolved' AND resolved_at = $2`,
		a.ID, sessAt("14:00")); n != 1 {
		t.Errorf("alert not resolved")
	}
	got := events(pubs, "alert_updated")
	if len(got) != 1 || !strings.HasPrefix(got[0], fmt.Sprintf(`{"type":"alert_updated","data":{"id":%d,`, a.ID)) ||
		len(pubs) != 2 || pubs[1].Channel != realtime.ChannelUIUnit(sessDT) {
		t.Errorf("publishes %v", pubs)
	}
}

// --- W:sessions.test.ts "sesi operator simulasi"

const simLoginTS = "2020-03-01T22:10:00.000Z"

func simEv(action, ts, operatorID string) string {
	return `{"type":"sim_operator_session","ts":"` + ts + `","actor":"sim_operator","unitId":"` + sessDT +
		`","operatorId":"` + operatorID + `","action":"` + action + `"}`
}

func cleanSessions(t *testing.T, e *env) {
	exec(t, e, `DELETE FROM operator_session WHERE unit_id = $1 OR operator_id = $2`, sessDT, sessOpr)
}

type sessRow struct {
	ID        int64
	Source    string
	LogoutAt  *time.Time
	EndReason *string
	HmLogout  *float64
}

func sessRows(t *testing.T, e *env) []sessRow {
	t.Helper()
	rows, err := e.pool.Query(t.Context(), `SELECT id, source, logout_at, end_reason, hm_logout::float8
		FROM operator_session WHERE unit_id = $1 ORDER BY id`, sessDT)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []sessRow
	for rows.Next() {
		var r sessRow
		if err := rows.Scan(&r.ID, &r.Source, &r.LogoutAt, &r.EndReason, &r.HmLogout); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

func loggedIn(p *Processor) bool {
	p.units[sessDT].LastTs = time.Date(2020, 3, 1, 22, 10, 0, 0, time.UTC).UnixMilli()
	for _, l := range p.LiveUnits("x", nil) {
		if l.ID == sessDT {
			return l.LoggedIn
		}
	}
	return false
}

func opChangedNull(at string) string {
	return `{"type":"operator_changed","data":{"unitId":"` + sessDT + `","operatorId":null,"operatorName":null,` +
		`"sessionId":null,"at":"` + at + `"}}`
}

func testOpsSimLogin(t *testing.T, e *env) {
	cleanSessions(t, e)
	p := sessProc(t, e, nil)
	pubs := handleTwice(t, e, p, simEv("login", simLoginTS, sessOpr))
	r := sessRows(t, e)
	if len(r) != 1 || r[0].Source != opsession.SourceSim || r[0].LogoutAt != nil {
		t.Fatalf("rows %+v", r)
	}
	want := fmt.Sprintf(`{"type":"operator_changed","data":{"unitId":"%s","operatorId":"%s","operatorName":"Agus Setiawan",`+
		`"sessionId":%d,"at":"%s"}}`, sessDT, sessOpr, r[0].ID, simLoginTS)
	eqPubs(t, "login", pubs, []pub{{realtime.ChannelUIEvents, want}})
	if u := p.units[sessDT]; deref(u.SimOperatorID.Val) != sessOpr || !loggedIn(p) {
		t.Errorf("simOperatorId %v loggedIn %v", u.SimOperatorID.Val, loggedIn(p))
	}
}

func testOpsSimLoginTablet(t *testing.T, e *env) {
	cleanSessions(t, e)
	p := sessProc(t, e, nil)
	p.units[sessDT].SessionOperatorID = defined(ptr("OPR-1002"))
	handle(t, p, simEv("login", simLoginTS, sessOpr))
	if p.w.Backlog() != 0 {
		t.Errorf("queued %d jobs, want none (returns before the DB)", p.w.Backlog())
	}
	flush(t, p)
	if r := sessRows(t, e); len(r) != 0 || len(e.rec.take()) != 0 || p.units[sessDT].SimOperatorID.Val != nil {
		t.Errorf("rows %+v sim %v", r, p.units[sessDT].SimOperatorID.Val)
	}
}

func testOpsSimLogout(t *testing.T, e *env) {
	cleanSessions(t, e)
	p := sessProc(t, e, nil)
	handle(t, p, simEv("login", simLoginTS, sessOpr))
	flush(t, p)
	e.rec.take()
	out := jsjson.ISO(sessAt("10:00"))
	pubs := handleTwice(t, e, p, simEv("logout", out, sessOpr))
	r := sessRows(t, e)
	if len(r) != 1 || deref(r[0].EndReason) != opsession.ReasonShiftEnd || r[0].HmLogout != nil || r[0].LogoutAt == nil ||
		!r[0].LogoutAt.Equal(sessAt("10:00")) {
		t.Errorf("rows %+v", r)
	}
	eqPubs(t, "logout", pubs, []pub{{realtime.ChannelUIEvents, opChangedNull(out)}})
	if loggedIn(p) {
		t.Error("still logged in")
	}
}

func testOpsSimLogoutClosed(t *testing.T, e *env) {
	cleanSessions(t, e)
	p := sessProc(t, e, nil)
	handle(t, p, simEv("login", simLoginTS, sessOpr))
	flush(t, p)
	e.rec.take()
	exec(t, e, `UPDATE operator_session SET logout_at = $1, end_reason = 'replaced' WHERE unit_id = $2`, sessAt("01:00"), sessDT)
	handle(t, p, simEv("logout", jsjson.ISO(sessAt("10:00")), sessOpr))
	flush(t, p)
	if got := e.rec.take(); len(got) != 0 {
		t.Errorf("published %v", got)
	}
}

func testOpsSimLoginReplayed(t *testing.T, e *env) {
	cleanSessions(t, e)
	a := sessProc(t, e, nil)
	handle(t, a, simEv("login", simLoginTS, sessOpr))
	flush(t, a)
	b := sessProc(t, e, nil)
	handle(t, b, simEv("login", simLoginTS, sessOpr))
	flush(t, b)
	if r := sessRows(t, e); len(r) != 1 {
		t.Errorf("rows %+v", r)
	}
	if got := events(e.rec.take(), "operator_changed"); len(got) != 0 {
		t.Errorf("second processor published %v", got)
	}
}

func testOpsSimLoginClearsHold(t *testing.T, e *env) {
	cleanSessions(t, e)
	p := sessProc(t, e, nil)
	u := p.units[sessDT]
	u.NoOperator = ptr(true)
	handle(t, p, simEv("login", simLoginTS, sessOpr))
	flush(t, p)
	at := time.Date(2020, 3, 1, 22, 10, 0, 0, time.UTC).UnixMilli()
	if u.NoOperator == nil || *u.NoOperator || deref(u.SimOperatorID.Val) != sessOpr || deref(p.operatorFor(sessDT, at)) != sessOpr {
		t.Errorf("noOperator %v sim %v operator %v", u.NoOperator, u.SimOperatorID.Val, p.operatorFor(sessDT, at))
	}
}

func testOpsSimSessionsClosed(t *testing.T, e *env) {
	cleanSessions(t, e)
	p := sessProc(t, e, nil)
	handle(t, p, simEv("login", simLoginTS, sessOpr))
	flush(t, p)
	e.rec.take()
	list, err := opsession.CloseEndedSim(t.Context(), e.pool, *p.cal, sessAt("12:00"))
	if err != nil {
		t.Fatal(err)
	}
	p.OnSimSessionsClosed(list)
	got := events(e.rec.take(), "operator_changed")
	if p.units[sessDT].SimOperatorID.Val != nil || len(got) != 1 || got[0] != opChangedNull("2020-03-02T10:00:00.000Z") ||
		loggedIn(p) {
		t.Errorf("sim %v events %v", p.units[sessDT].SimOperatorID.Val, got)
	}
}

func testOpsSimBreakdownResolved(t *testing.T, e *env) {
	cleanSessions(t, e)
	p := sessProc(t, e, nil)
	handle(t, p, simEv("login", simLoginTS, sessOpr))
	flush(t, p)
	u := p.units[sessDT]
	u.OpStatus = mining.StatusBreakdown
	handle(t, p, `{"type":"breakdown_updated","ts":"2020-03-01T23:00:00.000Z","actor":"dispatcher","unitId":"`+sessDT+
		`","breakdownId":null,"status":"resolved"}`)
	if u.OpStatus != mining.StatusOperating || u.OpReason != nil {
		t.Errorf("unit %s %v", u.OpStatus, u.OpReason)
	}
}
