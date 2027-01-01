package dispatch

import (
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/detect"
)

// Ported from W:dispatch.test.ts (09a6923, the Assign cases) and W:dispatch-deferred.test.ts. The deferred tests ran
// on a stubbed SQL in the old repo; here they run on a real database (the old seeded F1 is F4 here, DT-103 is DT-305).

const (
	gfT1 = "GF-DZ-T1"
	gfB1 = "GF-DZ-B1"
)

// assignPool is newPool plus the two dump areas and DT-305 open in F2 without its own dump area (old openF2).
func assignPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := newPool(t)
	for _, id := range []string{gfT1, gfB1, "GF-DZ-T2"} {
		exec(t, pool, `INSERT INTO geofence (id, name, type, geom)
			VALUES ($1, $1, 'dumping', ST_Multi(ST_GeomFromText('POLYGON((0 0,0 1,1 1,0 0))', 4326)))`, id)
	}
	exec(t, pool, `INSERT INTO fleet_assignment (unit_id, fleet_id, started_at) VALUES ('DT-305', 'F2', $1)`, at("00:30"))
	return pool
}

type assignment struct {
	FleetID, DumpGeofenceID *string
}

func dbAssignment(t *testing.T, pool *pgxpool.Pool) assignment {
	t.Helper()
	var a assignment
	if err := pool.QueryRow(t.Context(), `SELECT fleet_id, dump_geofence_id FROM fleet_assignment
		WHERE unit_id = $1 AND ended_at IS NULL`, dt).Scan(&a.FleetID, &a.DumpGeofenceID); err != nil {
		t.Fatal(err)
	}
	return a
}

func str(p *string) string {
	if p == nil {
		return "<nil>"
	}
	return *p
}

func (h *harness) ctxDump(t *testing.T) string {
	t.Helper()
	u, _ := h.sc.Units.Get(dt)
	return str(u.DumpGeofenceID)
}

func (h *harness) countEvents(sub string) int {
	n := 0
	for _, e := range h.events {
		if strings.Contains(e.json, sub) {
			n++
		}
	}
	return n
}

func ms(hhmm string) int64 { return at(hhmm).UnixMilli() }

func nextDump(t *testing.T, pool *pgxpool.Pool) int64 {
	t.Helper()
	return insertOrder(t, pool, orderOpts{kind: "next_dump", fleetID: ptr("F2"), target: `{"dumpGeofenceId":"GF-DZ-T1"}`})
}

func TestNextDumpAppliesAtNextLoadEnd(t *testing.T) {
	pool := assignPool(t)
	h := newHarness(t, pool, orderCtx(), nil)
	id := nextDump(t, pool)
	h.w.OnLoadState(dt, false, ms("01:59"), false)
	h.w.OnOrderAcked(id, dt, ms("02:00"), ptr(opr))
	h.flush(t)
	if got := order(t, pool, id).Status; got != "in_progress" {
		t.Fatalf("after ack = %s", got)
	}
	if a := dbAssignment(t, pool); a.DumpGeofenceID != nil {
		t.Fatalf("dump area set on ack: %s", *a.DumpGeofenceID)
	}
	h.w.OnLoadState(dt, false, ms("02:05"), false) // still empty: no trigger
	h.w.OnLoadState(dt, true, ms("02:10"), true)
	h.flush(t)
	if got := order(t, pool, id); got.Status != "completed" || !got.CompletedAt.Equal(at("02:10")) {
		t.Fatalf("after load end = %+v", got)
	}
	if a := dbAssignment(t, pool); str(a.FleetID) != "F2" || str(a.DumpGeofenceID) != gfT1 {
		t.Fatalf("assignment = %s %s", str(a.FleetID), str(a.DumpGeofenceID))
	}
	if got := h.ctxDump(t); got != gfT1 {
		t.Errorf("ctx dump = %s", got)
	}
	if h.countEvents(`"status":"completed"`) != 1 {
		t.Errorf("events = %+v", h.events)
	}
	// one load only: after the dump back to the fleet's dump area
	h.w.OnDumped(dt, dumpAt(gfT1, "02:15", "02:20"), nil)
	h.flush(t)
	if a := dbAssignment(t, pool); str(a.FleetID) != "F2" || a.DumpGeofenceID != nil {
		t.Errorf("after dump = %s %s", str(a.FleetID), str(a.DumpGeofenceID))
	}
	if got := h.ctxDump(t); got != "<nil>" {
		t.Errorf("ctx dump after dump = %s", got)
	}
	last := h.events[len(h.events)-1]
	if last.unitID != dt || last.json != `{"type":"order_updated","data":{"kind":"assignment","unitId":"DT-305"}}` {
		t.Errorf("last event = %+v", last)
	}
	h.w.OnDumped(dt, dumpAt(gfT1, "02:15", "02:20"), nil) // nothing left to clear: no job, no event
	h.flush(t)
	if h.countEvents(`"kind":"assignment"`) != 1 {
		t.Errorf("second OnDumped published again: %+v", h.events)
	}
}

func TestOnDumpedKeepsOtherDumpArea(t *testing.T) {
	pool := assignPool(t)
	h := newHarness(t, pool, orderCtx(), nil)
	h.w.setDump(dt, ptr(gfT1))
	exec(t, pool, `UPDATE fleet_assignment SET dump_geofence_id = 'GF-DZ-B1' WHERE unit_id = $1 AND ended_at IS NULL`, dt)
	h.w.OnDumped(dt, dumpAt(gfT1, "02:15", "02:20"), nil)
	h.flush(t)
	if a := dbAssignment(t, pool); str(a.DumpGeofenceID) != gfB1 {
		t.Errorf("dump area = %s, want GF-DZ-B1", str(a.DumpGeofenceID))
	}
}

// Old "next_dump yang dibatalkan di DB" and the deferred "Batalkan menang di DB": the trigger runs, the conditional
// update finds no in-progress order, so neither the assignment nor the memory changes.
func TestNextDumpCancelledInDB(t *testing.T) {
	pool := assignPool(t)
	h := newHarness(t, pool, orderCtx(), nil)
	id := nextDump(t, pool)
	h.w.OnLoadState(dt, false, ms("01:59"), false)
	h.w.OnOrderAcked(id, dt, ms("02:00"), ptr(opr))
	h.flush(t)
	exec(t, pool, `UPDATE dispatch_order SET status = 'cancelled' WHERE id = $1`, id)
	h.w.OnLoadState(dt, true, ms("02:10"), true)
	h.flush(t)
	if got := order(t, pool, id).Status; got != "cancelled" {
		t.Errorf("status = %s", got)
	}
	if a := dbAssignment(t, pool); a.DumpGeofenceID != nil {
		t.Errorf("dump area = %s", *a.DumpGeofenceID)
	}
	if got := h.ctxDump(t); got != "<nil>" {
		t.Errorf("ctx dump = %s", got)
	}
	if _, ok := h.w.PendingFor(dt); ok {
		t.Error("still pending after the trigger")
	}
}

func TestNextLoadOnNextCycle(t *testing.T) {
	pool := assignPool(t)
	exec(t, pool, `UPDATE fleet_assignment SET dump_geofence_id = 'GF-DZ-T1' WHERE unit_id = $1 AND ended_at IS NULL`, dt)
	sc := orderCtx()
	u, _ := sc.Units.Get(dt)
	u.FleetID, u.DumpGeofenceID = ptr("F2"), ptr(gfT1)
	sc.Units.Set(dt, u)
	h := newHarness(t, pool, sc, nil)
	id := insertOrder(t, pool, orderOpts{kind: "next_load", fleetID: ptr("F4")})
	h.w.OnOrderAcked(id, dt, ms("02:00"), ptr(opr))
	h.flush(t)
	if a := dbAssignment(t, pool); str(a.FleetID) != "F2" {
		t.Fatalf("fleet moved on ack: %s", str(a.FleetID))
	}
	h.w.OnCycle(dt, ptr("F2"), ms("01:59")) // a cycle before the ack (late) does not count
	h.w.OnLoadState(dt, false, ms("02:01"), false)
	h.w.OnLoadState(dt, true, ms("02:05"), true) // loading at the old excavator does not trigger
	h.flush(t)
	if got := order(t, pool, id).Status; got != "in_progress" {
		t.Fatalf("triggered early: %s", got)
	}
	h.w.OnCycle(dt, ptr("F2"), ms("02:20"))
	h.flush(t)
	if got := order(t, pool, id); got.Status != "completed" || !got.CompletedAt.Equal(at("02:20")) {
		t.Fatalf("order = %+v", got)
	}
	if a := dbAssignment(t, pool); str(a.FleetID) != "F4" || a.DumpGeofenceID != nil {
		t.Errorf("assignment = %s %s", str(a.FleetID), str(a.DumpGeofenceID))
	}
	checkNextLoadAssignment(t, pool)
	if u, _ := h.sc.Units.Get(dt); str(u.FleetID) != "F4" || u.DumpGeofenceID != nil {
		t.Errorf("ctx = %s %s", str(u.FleetID), str(u.DumpGeofenceID))
	}
	n := len(h.events)
	if n < 2 || !strings.Contains(h.events[n-2].json, `"status":"completed"`) ||
		h.events[n-1].json != `{"type":"order_updated","data":{"kind":"assignment","unitId":"DT-305"}}` {
		t.Errorf("events = %+v", h.events)
	}
}

// checkNextLoadAssignment: the new assignment has the order reason and no accept by an operator (old insert omits it).
func checkNextLoadAssignment(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	var reason, ackBy *string
	if err := pool.QueryRow(t.Context(), `SELECT reason, acknowledged_by FROM fleet_assignment
		WHERE unit_id = $1 AND ended_at IS NULL`, dt).Scan(&reason, &ackBy); err != nil {
		t.Fatal(err)
	}
	if reason == nil || !strings.HasPrefix(*reason, "Perintah dispatch #") || ackBy != nil {
		t.Errorf("new assignment reason %s ack by %s", str(reason), str(ackBy))
	}
}

func TestInitLoadsWaitingNextDump(t *testing.T) {
	pool := assignPool(t)
	id := insertOrder(t, pool, orderOpts{
		kind: "next_dump", fleetID: ptr("F2"), target: `{"dumpGeofenceId":"GF-DZ-T1"}`, status: "in_progress",
		acknowledgedAt: ptr(at("02:00")),
	})
	h := newHarness(t, pool, orderCtx(), nil)
	if err := h.w.Init(t.Context()); err != nil {
		t.Fatal(err)
	}
	if p, ok := h.w.PendingFor(dt); !ok || p != (Pending{id, "next_dump"}) {
		t.Fatalf("pending = %+v %v", p, ok)
	}
	h.w.OnLoadState(dt, true, ms("02:05"), true) // first load after a restart: only recorded
	h.w.OnLoadState(dt, false, ms("02:15"), false)
	h.w.OnLoadState(dt, true, ms("02:25"), true)
	h.flush(t)
	if got := order(t, pool, id).Status; got != "completed" {
		t.Errorf("status = %s", got)
	}
	if a := dbAssignment(t, pool); str(a.DumpGeofenceID) != gfT1 {
		t.Errorf("dump area = %s", str(a.DumpGeofenceID))
	}
}

func TestInitLoadsAcceptedLoadNow(t *testing.T) {
	pool := assignPool(t)
	id := insertOrder(t, pool, orderOpts{kind: "load_now", fleetID: ptr("F4"), status: "in_progress", acknowledgedAt: ptr(at("02:00"))})
	h := newHarness(t, pool, orderCtx(), nil)
	if err := h.w.Init(t.Context()); err != nil {
		t.Fatal(err)
	}
	h.w.OnCycle(dt, ptr("F4"), ms("02:30"))
	h.flush(t)
	if got := order(t, pool, id).Status; got != "completed" {
		t.Errorf("load_now after the first cycle in F4 = %s", got)
	}
}

func TestNextDumpLoadedWhenAccepted(t *testing.T) {
	pool := assignPool(t)
	h := newHarness(t, pool, orderCtx(), nil)
	id := nextDump(t, pool)
	h.w.OnLoadState(dt, false, ms("01:50"), false)
	h.w.OnLoadState(dt, true, ms("01:55"), true) // load end before the ack
	h.w.OnOrderAcked(id, dt, ms("02:00"), ptr(opr))
	h.flush(t)
	h.w.OnLoadState(dt, true, ms("02:01"), true)
	h.w.OnLoadState(dt, false, ms("02:10"), false) // dumps at the old area
	h.flush(t)
	if got := order(t, pool, id).Status; got != "in_progress" {
		t.Fatalf("triggered before the next load: %s", got)
	}
	h.w.OnLoadState(dt, true, ms("02:20"), true)
	h.flush(t)
	if got := order(t, pool, id).Status; got != "completed" || h.ctxDump(t) != gfT1 {
		t.Errorf("status %s ctx %s", got, h.ctxDump(t))
	}
}

func TestNextDumpLateAndDuplicateTelemetry(t *testing.T) {
	pool := assignPool(t)
	h := newHarness(t, pool, orderCtx(), nil)
	id := nextDump(t, pool)
	h.w.OnOrderAcked(id, dt, ms("02:00"), ptr(opr))
	h.flush(t)
	h.w.OnLoadState(dt, false, ms("01:58"), false)
	h.w.OnLoadState(dt, true, ms("01:59"), true) // a load before the ack, arriving late
	h.flush(t)
	if got := order(t, pool, id).Status; got != "in_progress" {
		t.Fatalf("late sample triggered: %s", got)
	}
	h.w.OnLoadState(dt, false, ms("02:01"), false)
	h.w.OnLoadState(dt, true, ms("02:02"), true)
	h.w.OnLoadState(dt, false, ms("02:03"), false)
	h.w.OnLoadState(dt, true, ms("02:04"), true)
	h.flush(t)
	if got := order(t, pool, id); got.Status != "completed" || !got.CompletedAt.Equal(at("02:02")) {
		t.Errorf("order = %+v", got)
	}
	if n := h.countEvents(`"status":"completed"`); n != 1 {
		t.Errorf("completed events = %d", n)
	}
}

func TestNextDumpFirstLoadAfterRestart(t *testing.T) {
	pool := assignPool(t)
	h := newHarness(t, pool, orderCtx(), nil)
	id := nextDump(t, pool)
	h.w.OnOrderAcked(id, dt, ms("02:00"), ptr(opr))
	h.flush(t)
	h.w.OnLoadState(dt, true, ms("02:01"), true)
	h.flush(t)
	if got := order(t, pool, id).Status; got != "in_progress" {
		t.Errorf("status = %s", got)
	}
}

func TestNextDumpCancelledBeforeLoadEnd(t *testing.T) {
	pool := assignPool(t)
	h := newHarness(t, pool, orderCtx(), nil)
	id := nextDump(t, pool)
	h.w.OnLoadState(dt, false, ms("01:59"), false)
	h.w.OnOrderAcked(id, dt, ms("02:00"), ptr(opr))
	h.flush(t)
	other := id + 100
	h.w.OnOrderGone(dt, &other, nil) // another order's cancel keeps it
	if _, ok := h.w.PendingFor(dt); !ok {
		t.Fatal("cancel of another order dropped the next_dump")
	}
	h.w.OnOrderGone(dt, &id, nil)
	h.w.OnLoadState(dt, true, ms("02:10"), true)
	h.flush(t)
	if got := order(t, pool, id).Status; got != "in_progress" || h.ctxDump(t) != "<nil>" {
		t.Errorf("status %s ctx %s", got, h.ctxDump(t))
	}
}

func TestNewOrderDropsWaitingAssign(t *testing.T) {
	pool := assignPool(t)
	h := newHarness(t, pool, orderCtx(), nil)
	id := nextDump(t, pool)
	h.w.OnOrderAcked(id, dt, ms("02:00"), ptr(opr))
	h.flush(t)
	if p, ok := h.w.PendingFor(dt); !ok || p != (Pending{id, "next_dump"}) {
		t.Fatalf("pending = %+v %v", p, ok)
	}
	h.w.OnOrderGone(dt, nil, &id) // the new order is this one: kept
	if _, ok := h.w.PendingFor(dt); !ok {
		t.Fatal("keep dropped the order itself")
	}
	newID := int64(99)
	h.w.OnOrderGone(dt, nil, &newID)
	if p, ok := h.w.PendingFor(dt); ok {
		t.Errorf("still pending %+v", p)
	}
}

func TestDumpNow(t *testing.T) {
	pool := assignPool(t)
	h := newHarness(t, pool, orderCtx(), nil)
	id := insertOrder(t, pool, orderOpts{kind: "dump_now", fleetID: ptr("F2"), target: `{"dumpGeofenceId":"GF-DZ-B1"}`})
	h.w.OnOrderAcked(id, dt, ms("02:00"), ptr(opr))
	h.flush(t)
	if h.ctxDump(t) != gfB1 || str(dbAssignment(t, pool).DumpGeofenceID) != gfB1 {
		t.Fatalf("dump area on ack: ctx %s db %s", h.ctxDump(t), str(dbAssignment(t, pool).DumpGeofenceID))
	}
	h.w.OnCycle(dt, ptr("F2"), ms("02:01")) // without a dump that counts
	if p, ok := h.w.PendingFor(dt); !ok || p != (Pending{id, "dump_now"}) {
		t.Fatalf("pending = %+v %v", p, ok)
	}
	h.w.OnOrderGone(dt, nil, nil) // replaced by a new order: a dump_now in effect stays tracked
	if _, ok := h.w.PendingFor(dt); !ok {
		t.Fatal("dump_now dropped by a new order")
	}
	h.w.OnDumped(dt, dumpAt(gfB1, "02:08", "02:10"), nil)
	if _, ok := h.w.PendingFor(dt); ok {
		t.Fatal("still pending after the cycle at the target")
	}
	h.flush(t)
	if got := order(t, pool, id); got.Status != "completed" || !got.CompletedAt.Equal(at("02:10")) {
		t.Errorf("order = %+v", got)
	}
}

func TestResetFromDBReadsDumpArea(t *testing.T) {
	pool := assignPool(t)
	exec(t, pool, `UPDATE fleet_assignment SET dump_geofence_id = 'GF-DZ-B1' WHERE unit_id = $1 AND ended_at IS NULL`, dt)
	h := newHarness(t, pool, orderCtx(), nil)
	id := nextDump(t, pool)
	h.w.OnOrderAcked(id, dt, ms("02:00"), ptr(opr))
	h.flush(t)
	if err := h.w.ResetFromDB(t.Context()); err != nil {
		t.Fatal(err)
	}
	if h.ctxDump(t) != gfB1 {
		t.Errorf("ctx dump = %s", h.ctxDump(t))
	}
	if _, ok := h.w.PendingFor(dt); ok {
		t.Error("pending kept after reset")
	}
}

// ---------------------------------------------------------------- 6c092b5: replaced orders and the end of dump_now

// dumpAt is a cycle as booked: the dump area, arrival and leaving.
func dumpAt(area, arrive, end string) *detect.CycleRecord {
	return &detect.CycleRecord{DumpGeofenceID: &area, DumpArriveAt: ptr(float64(ms(arrive))), DumpEndAt: ms(end)}
}

// cleanOrders is the state of assignPool again, so the cases of one test share a database (a migration takes seconds).
func cleanOrders(t *testing.T, pool *pgxpool.Pool) *pgxpool.Pool {
	t.Helper()
	exec(t, pool, `DELETE FROM dispatch_order`)
	exec(t, pool, `DELETE FROM fleet_assignment`)
	exec(t, pool, `INSERT INTO fleet_assignment (unit_id, fleet_id, started_at) VALUES ('DT-305', 'F2', $1)`, at("00:30"))
	return pool
}

// ack inserts an order and accepts it at hhmm.
func (h *harness) ack(t *testing.T, o orderOpts, hhmm string) int64 {
	t.Helper()
	id := insertOrder(t, h.pool, o)
	h.w.OnOrderAcked(id, dt, ms(hhmm), ptr(opr))
	h.flush(t)
	return id
}

func dumpNowTo(area string) orderOpts {
	return orderOpts{kind: "dump_now", target: `{"dumpGeofenceId":"` + area + `"}`}
}

func (h *harness) wantStatus(t *testing.T, step string, want map[int64]string) {
	t.Helper()
	for id, st := range want {
		if got := order(t, h.pool, id).Status; got != st {
			t.Errorf("%s: order %d = %s, want %s", step, id, got, st)
		}
	}
}

func (h *harness) wantDone(t *testing.T, id int64, hhmm string) {
	t.Helper()
	if got := order(t, h.pool, id); got.Status != "completed" || got.CompletedAt == nil || !got.CompletedAt.Equal(at(hhmm)) {
		t.Errorf("order %d = %+v, want completed at %s", id, got, hhmm)
	}
}

// restarted is a new worker after Init, with the dump area loadContext would have read.
func (h *harness) restarted(t *testing.T, dump string) *harness {
	t.Helper()
	n := newHarness(t, h.pool, orderCtx(), nil)
	if err := n.w.Init(t.Context()); err != nil {
		t.Fatal(err)
	}
	n.w.setDump(dt, &dump)
	return n
}

// A failed assignment leaves the order sent, not half accepted.
func TestAckFailedAssignment(t *testing.T) {
	pool := newPool(t)
	h := newHarness(t, pool, orderCtx(), nil)
	id := insertOrder(t, pool, orderOpts{kind: "assign_fleet", fleetID: ptr("F2")})
	h.w.OnOrderAcked(id, dt, ms("02:00"), ptr("OPR-TIDAK-ADA"))
	if err := h.writer.Flush(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(h.logs.String(), "level=ERROR"); n != 1 {
		t.Errorf("logged errors = %d, want 1", n)
	}
	u, _ := h.sc.Units.Get(dt)
	if got := order(t, pool, id).Status; got != "sent" || u.FleetID != nil || len(h.events) != 0 {
		t.Errorf("status %s, ctx fleet %s, events %v", got, str(u.FleetID), h.events)
	}
}

func TestLeaveFleetCompletesOnAck(t *testing.T) {
	h := newHarness(t, assignPool(t), orderCtx(), nil)
	id := h.ack(t, orderOpts{kind: "assign_fleet"}, "02:00")
	h.wantDone(t, id, "02:00")
	if a := dbAssignment(t, h.pool); a.FleetID != nil {
		t.Errorf("fleet = %s", *a.FleetID)
	}
}

func TestReplacedOrdersClosed(t *testing.T) {
	h := newHarness(t, newPool(t), orderCtx(), nil)
	park := func(kind string, fleet *string) orderOpts {
		return orderOpts{kind: kind, fleetID: fleet, target: `{"nodeId":"PARK"}`}
	}
	route := h.ack(t, park("follow_route", nil), "02:00")
	f2 := h.ack(t, park("assign_fleet", ptr("F2")), "02:01")
	h.wantStatus(t, "assign_fleet", map[int64]string{route: "cancelled"})
	h.ack(t, park("standby", nil), "02:02") // does not move the truck: F2 still waits for its first cycle
	h.wantStatus(t, "standby", map[int64]string{f2: "in_progress"})
	f4 := h.ack(t, park("load_now", ptr("F4")), "02:03")
	h.wantDone(t, f2, "02:03") // the move did happen
	again := h.ack(t, park("assign_fleet", ptr("F4")), "02:04")
	h.wantDone(t, f4, "02:04")
	h.w.OnCycle(dt, ptr("F4"), ms("02:30"))
	h.flush(t)
	h.wantDone(t, again, "02:30")
}

func TestDumpNowRefuelWorkshopReplaced(t *testing.T) {
	h := newHarness(t, assignPool(t), orderCtx(), nil)
	dump1 := h.ack(t, dumpNowTo(gfT1), "02:00")
	fuel1 := h.ack(t, orderOpts{kind: "refuel"}, "02:01")
	shop1 := h.ack(t, orderOpts{kind: "go_to_workshop"}, "02:02")
	h.ack(t, orderOpts{kind: "standby"}, "02:03")
	h.wantStatus(t, "standby", map[int64]string{dump1: "in_progress", fuel1: "in_progress", shop1: "in_progress"})
	dump2 := h.ack(t, dumpNowTo(gfB1), "02:04")
	h.wantStatus(t, "dump_now", map[int64]string{dump1: "cancelled", dump2: "in_progress"})
	if p, ok := h.w.PendingFor(dt); !ok || p != (Pending{dump2, "dump_now"}) {
		t.Errorf("pending = %+v %v", p, ok)
	}
	// a fleet move drops the dump area, the truck still has to go to the workshop and refuel
	h.ack(t, orderOpts{kind: "assign_fleet", fleetID: ptr("F4")}, "02:05")
	h.wantStatus(t, "assign_fleet", map[int64]string{dump2: "cancelled", fuel1: "in_progress", shop1: "in_progress"})
	fuel2 := h.ack(t, orderOpts{kind: "refuel"}, "02:06")
	shop2 := h.ack(t, orderOpts{kind: "go_to_workshop"}, "02:07")
	h.wantStatus(t, "same kind", map[int64]string{
		fuel1: "cancelled", fuel2: "in_progress", shop1: "cancelled", shop2: "in_progress",
	})
	if n := h.countEvents(`"status":"cancelled"`); n != 0 {
		t.Errorf("cancelled events = %d, want none", n)
	}
}

// dump_now next to a next_load/next_dump: dumped at the target = completed, elsewhere = cancelled, also after a restart.
func TestDumpNowThenNext(t *testing.T) {
	pool := assignPool(t)
	for _, c := range []struct {
		kind     string
		restart  bool
		dumpedAt string
		want     string
	}{
		{"next_load", false, gfB1, "completed"},
		{"next_load", false, gfT1, "cancelled"},
		{"next_load", true, gfB1, "completed"},
		{"next_dump", false, gfT1, "cancelled"},
		{"next_dump", true, gfB1, "completed"},
	} {
		t.Run(c.kind+" "+c.dumpedAt+" "+c.want, func(t *testing.T) {
			h := newHarness(t, cleanOrders(t, pool), orderCtx(), nil)
			dump := h.ack(t, dumpNowTo(gfB1), "02:00")
			next := orderOpts{kind: c.kind, fleetID: ptr("F4")}
			if c.kind == "next_dump" {
				next.target = `{"dumpGeofenceId":"GF-DZ-T1"}`
			}
			nextID := h.ack(t, next, "02:01")
			if c.restart {
				h = h.restarted(t, gfB1)
			}
			h.w.OnLoadState(dt, true, ms("02:02"), true)
			h.w.OnDumped(dt, dumpAt(c.dumpedAt, "02:08", "02:10"), nil)
			h.w.OnCycle(dt, ptr("F2"), ms("02:10"))
			h.w.OnLoadState(dt, false, ms("02:11"), false)
			h.w.OnLoadState(dt, true, ms("02:30"), true)
			h.flush(t)
			h.wantStatus(t, "end", map[int64]string{nextID: "completed", dump: c.want})
			if p, ok := h.w.PendingFor(dt); ok {
				t.Errorf("still pending %+v", p)
			}
		})
	}
}

func TestNextLoadClosesOlderMove(t *testing.T) {
	h := newHarness(t, newPool(t), orderCtx(), nil)
	f2 := h.ack(t, orderOpts{kind: "assign_fleet", fleetID: ptr("F2")}, "02:00")
	next := h.ack(t, orderOpts{kind: "next_load", fleetID: ptr("F4")}, "02:01")
	h.wantStatus(t, "ack", map[int64]string{f2: "in_progress"})
	h.w.OnCycle(dt, ptr("F3"), ms("02:20")) // a load from the fleet before F2
	h.flush(t)
	h.wantDone(t, next, "02:20")
	h.wantDone(t, f2, "02:20")
	if n := h.countEvents(`"id":` + jsonInt(f2) + `,`); n != 1 {
		t.Errorf("events of the replaced order = %d, want only its ack", n)
	}
	if a := dbAssignment(t, h.pool); str(a.FleetID) != "F4" || a.DumpGeofenceID != nil {
		t.Errorf("assignment = %s %s", str(a.FleetID), str(a.DumpGeofenceID))
	}
}

// Without OnCycle: dumped elsewhere, or at the target in a trip that is not valid. Also after a restart.
func TestDumpNowEndsWithDumpAfterRestart(t *testing.T) {
	pool := assignPool(t)
	for dumpedAt, want := range map[string]string{gfB1: "completed", gfT1: "cancelled"} {
		t.Run(want, func(t *testing.T) {
			h := newHarness(t, cleanOrders(t, pool), orderCtx(), nil)
			id := insertOrder(t, h.pool, dumpNowTo(gfB1))
			// inserted after id, so the ack of id does not replace it
			o := dumpNowTo("GF-DZ-T2")
			o.status = "in_progress"
			other := insertOrder(t, h.pool, o)
			h.w.OnOrderAcked(id, dt, ms("02:00"), ptr(opr))
			h.flush(t)
			h = h.restarted(t, gfB1)
			h.w.OnDumped(dt, dumpAt(dumpedAt, "02:15", "02:20"), nil)
			h.flush(t)
			h.wantStatus(t, "dumped", map[int64]string{id: want, other: "in_progress"})
			if want == "completed" {
				h.wantDone(t, id, "02:20")
			} else if got := order(t, h.pool, id); got.CompletedAt != nil {
				t.Errorf("cancelled with completed_at %v", got.CompletedAt)
			}
			if a := dbAssignment(t, h.pool); str(a.FleetID) != "F2" || a.DumpGeofenceID != nil {
				t.Errorf("assignment = %s %s", str(a.FleetID), str(a.DumpGeofenceID))
			}
		})
	}
}

// Accepted at 02:00 with a load; B1 is the target, T1 another area.
func TestDumpNowWhichDumpCounts(t *testing.T) {
	pool := assignPool(t)
	for _, c := range []struct {
		name, dumpedAt, arrive, end string
		sensor                      *bool
		want                        string
	}{
		{"waiting at T1, leaves loaded, no sensor", gfT1, "01:50", "02:05", nil, "in_progress"},
		{"arrives at T1 after the ack, sensor loaded", gfT1, "02:03", "02:05", ptr(true), "in_progress"},
		{"arrives at B1, sensor loaded", gfB1, "02:03", "02:05", ptr(true), "in_progress"},
		{"late telemetry of the dump before at B1", gfB1, "01:50", "01:55", nil, "in_progress"},
		{"late telemetry of the dump before at T1, sensor empty", gfT1, "01:50", "01:55", ptr(false), "in_progress"},
		{"already waiting at B1 when accepted", gfB1, "01:50", "02:05", nil, "completed"},
		{"waiting at T1, sensor empty: dumped there", gfT1, "01:50", "02:05", ptr(false), "cancelled"},
		{"dumped at T1 after the ack", gfT1, "02:03", "02:05", nil, "cancelled"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t, cleanOrders(t, pool), orderCtx(), nil)
			id := h.ack(t, dumpNowTo(gfB1), "02:00")
			next := h.ack(t, orderOpts{kind: "next_load", fleetID: ptr("F4")}, "02:01")
			h.w.OnDumped(dt, dumpAt(c.dumpedAt, c.arrive, c.end), c.sensor)
			h.w.OnCycle(dt, ptr("F2"), ms(c.end))
			h.flush(t)
			a := dbAssignment(t, h.pool)
			if c.want != "in_progress" {
				h.wantStatus(t, "dumped", map[int64]string{id: c.want, next: "completed"})
				if h.ctxDump(t) != "<nil>" || str(a.FleetID) != "F4" || a.DumpGeofenceID != nil {
					t.Errorf("ctx %s assignment %s %s", h.ctxDump(t), str(a.FleetID), str(a.DumpGeofenceID))
				}
				return
			}
			// next_load waits for the same load to be dumped
			h.wantStatus(t, "not dumped", map[int64]string{id: "in_progress", next: "in_progress"})
			if h.ctxDump(t) != gfB1 || str(a.FleetID) != "F2" || str(a.DumpGeofenceID) != gfB1 {
				t.Errorf("ctx %s assignment %s %s", h.ctxDump(t), str(a.FleetID), str(a.DumpGeofenceID))
			}
			h.w.OnDumped(dt, dumpAt(gfB1, "02:20", "02:25"), nil)
			h.flush(t)
			h.wantDone(t, id, "02:25")
			if a := dbAssignment(t, h.pool); a.DumpGeofenceID != nil {
				t.Errorf("dump area kept: %s", *a.DumpGeofenceID)
			}
		})
	}
}

// Leaving T1, where it already waited at the ack, does not count without a sensor: the next load closes the dump_now.
func TestDumpNowCancelledByNextLoad(t *testing.T) {
	h := newHarness(t, assignPool(t), orderCtx(), nil)
	h.w.OnLoadState(dt, true, ms("01:50"), true)
	id := h.ack(t, dumpNowTo(gfB1), "02:00")
	h.w.OnLoadState(dt, false, ms("02:05"), false)
	h.w.OnDumped(dt, dumpAt(gfT1, "01:50", "02:05"), nil)
	h.flush(t)
	h.wantStatus(t, "unread dump", map[int64]string{id: "in_progress"})
	h.w.OnLoadState(dt, true, ms("02:20"), true)
	h.flush(t)
	if got := order(t, h.pool, id); got.Status != "cancelled" || got.CompletedAt != nil {
		t.Errorf("order = %+v", got)
	}
	if a := dbAssignment(t, h.pool); a.DumpGeofenceID != nil || h.ctxDump(t) != "<nil>" {
		t.Errorf("dump area db %s ctx %s", str(a.DumpGeofenceID), h.ctxDump(t))
	}
	if _, ok := h.w.PendingFor(dt); ok {
		t.Error("still pending")
	}
}

// Every sample here is the load dump_now is about, not a new one.
func TestDumpNowKeepsWaiting(t *testing.T) {
	pool := assignPool(t)
	type sample struct {
		loaded bool
		at     string
		front  bool
	}
	for name, samples := range map[string][]sample{
		"no new load":                         {{true, "01:50", true}, {false, "02:05", false}},
		"load before the ack arrives late":    {{false, "01:40", false}, {true, "01:50", true}},
		"sensor only reads while dumping":     {{true, "01:50", true}, {false, "02:05", false}, {true, "02:20", false}},
		"accepted at the front, sensor is on": {{false, "01:50", false}, {true, "01:55", false}, {true, "02:05", true}},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, cleanOrders(t, pool), orderCtx(), nil)
			id := h.ack(t, dumpNowTo(gfB1), "02:00")
			for _, s := range samples {
				h.w.OnLoadState(dt, s.loaded, ms(s.at), s.front)
			}
			h.flush(t)
			h.wantStatus(t, "samples", map[int64]string{id: "in_progress"})
			if h.ctxDump(t) != gfB1 {
				t.Errorf("ctx dump = %s", h.ctxDump(t))
			}
			h.w.OnDumped(dt, dumpAt(gfB1, "02:20", "02:25"), nil)
			h.flush(t)
			h.wantDone(t, id, "02:25")
			if !slices.ContainsFunc(h.events, func(e published) bool {
				return e.unitID == dt && strings.Contains(e.json, `"id":`+jsonInt(id)+`,`) && strings.Contains(e.json, `"status":"completed"`)
			}) {
				t.Errorf("no completed event: %+v", h.events)
			}
		})
	}
}
