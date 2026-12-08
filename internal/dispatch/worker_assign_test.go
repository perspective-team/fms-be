package dispatch

import (
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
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
	for _, id := range []string{gfT1, gfB1} {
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
	h.w.OnLoadState(dt, false, ms("01:59"))
	h.w.OnOrderAcked(id, dt, ms("02:00"), ptr(opr))
	h.flush(t)
	if got := order(t, pool, id).Status; got != "in_progress" {
		t.Fatalf("after ack = %s", got)
	}
	if a := dbAssignment(t, pool); a.DumpGeofenceID != nil {
		t.Fatalf("dump area set on ack: %s", *a.DumpGeofenceID)
	}
	h.w.OnLoadState(dt, false, ms("02:05")) // still empty: no trigger
	h.w.OnLoadState(dt, true, ms("02:10"))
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
	h.w.OnDumped(dt)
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
	h.w.OnDumped(dt) // nothing left to clear: no job, no event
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
	h.w.OnDumped(dt)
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
	h.w.OnLoadState(dt, false, ms("01:59"))
	h.w.OnOrderAcked(id, dt, ms("02:00"), ptr(opr))
	h.flush(t)
	exec(t, pool, `UPDATE dispatch_order SET status = 'cancelled' WHERE id = $1`, id)
	h.w.OnLoadState(dt, true, ms("02:10"))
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
	h.w.OnCycle(dt, ptr("F2"), ms("01:59"), nil) // a cycle before the ack (late) does not count
	h.w.OnLoadState(dt, false, ms("02:01"))
	h.w.OnLoadState(dt, true, ms("02:05")) // loading at the old excavator does not trigger
	h.flush(t)
	if got := order(t, pool, id).Status; got != "in_progress" {
		t.Fatalf("triggered early: %s", got)
	}
	h.w.OnCycle(dt, ptr("F2"), ms("02:20"), ptr(gfT1))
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
	h.w.OnLoadState(dt, true, ms("02:05")) // first load after a restart: only recorded
	h.w.OnLoadState(dt, false, ms("02:15"))
	h.w.OnLoadState(dt, true, ms("02:25"))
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
	h.w.OnCycle(dt, ptr("F4"), ms("02:30"), nil)
	h.flush(t)
	if got := order(t, pool, id).Status; got != "completed" {
		t.Errorf("load_now after the first cycle in F4 = %s", got)
	}
}

func TestNextDumpLoadedWhenAccepted(t *testing.T) {
	pool := assignPool(t)
	h := newHarness(t, pool, orderCtx(), nil)
	id := nextDump(t, pool)
	h.w.OnLoadState(dt, false, ms("01:50"))
	h.w.OnLoadState(dt, true, ms("01:55")) // load end before the ack
	h.w.OnOrderAcked(id, dt, ms("02:00"), ptr(opr))
	h.flush(t)
	h.w.OnLoadState(dt, true, ms("02:01"))
	h.w.OnLoadState(dt, false, ms("02:10")) // dumps at the old area
	h.flush(t)
	if got := order(t, pool, id).Status; got != "in_progress" {
		t.Fatalf("triggered before the next load: %s", got)
	}
	h.w.OnLoadState(dt, true, ms("02:20"))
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
	h.w.OnLoadState(dt, false, ms("01:58"))
	h.w.OnLoadState(dt, true, ms("01:59")) // a load before the ack, arriving late
	h.flush(t)
	if got := order(t, pool, id).Status; got != "in_progress" {
		t.Fatalf("late sample triggered: %s", got)
	}
	h.w.OnLoadState(dt, false, ms("02:01"))
	h.w.OnLoadState(dt, true, ms("02:02"))
	h.w.OnLoadState(dt, false, ms("02:03"))
	h.w.OnLoadState(dt, true, ms("02:04"))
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
	h.w.OnLoadState(dt, true, ms("02:01"))
	h.flush(t)
	if got := order(t, pool, id).Status; got != "in_progress" {
		t.Errorf("status = %s", got)
	}
}

func TestNextDumpCancelledBeforeLoadEnd(t *testing.T) {
	pool := assignPool(t)
	h := newHarness(t, pool, orderCtx(), nil)
	id := nextDump(t, pool)
	h.w.OnLoadState(dt, false, ms("01:59"))
	h.w.OnOrderAcked(id, dt, ms("02:00"), ptr(opr))
	h.flush(t)
	other := id + 100
	h.w.OnOrderGone(dt, &other, nil) // another order's cancel keeps it
	if _, ok := h.w.PendingFor(dt); !ok {
		t.Fatal("cancel of another order dropped the next_dump")
	}
	h.w.OnOrderGone(dt, &id, nil)
	h.w.OnLoadState(dt, true, ms("02:10"))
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
	h.w.OnCycle(dt, ptr("F2"), ms("02:01"), ptr(gfT1))
	if p, ok := h.w.PendingFor(dt); !ok || p != (Pending{id, "dump_now"}) {
		t.Fatalf("pending = %+v %v", p, ok)
	}
	h.w.OnOrderGone(dt, nil, nil) // replaced by a new order: a dump_now in effect stays tracked
	if _, ok := h.w.PendingFor(dt); !ok {
		t.Fatal("dump_now dropped by a new order")
	}
	h.w.OnCycle(dt, ptr("F2"), ms("02:10"), ptr(gfB1))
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
