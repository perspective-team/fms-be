package dispatch

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/dbwriter"
	"github.com/perspective-team/fms-be/internal/geo"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/sitectx"
	"github.com/perspective-team/fms-be/internal/testvec"
)

// Ported from W:dispatch.test.ts and W:dispatch-snapshot.test.ts. The DB tests use a fresh migrated database with
// the few rows they need (the old ones ran in a rollback on the seeded demo database).

const (
	dt  = "DT-305"
	opr = "OPR-1001"
)

// at is 2030-03-02 hh:mm UTC, like the old test.
func at(hhmm string) time.Time {
	t, err := time.Parse(time.RFC3339, "2030-03-02T"+hhmm+":00Z")
	if err != nil {
		panic(err)
	}
	return t
}

func ptr[T any](v T) *T { return &v }

type published struct {
	unitID string
	json   string
}

type harness struct {
	w      *Worker
	writer *dbwriter.Writer
	sc     *sitectx.Ctx
	pool   *pgxpool.Pool
	logs   *bytes.Buffer
	events []published
}

func (h *harness) flush(t *testing.T) {
	t.Helper()
	if err := h.writer.Flush(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(h.logs.String(), "level=ERROR") {
		t.Fatalf("writer logged an error: %s", h.logs.String())
	}
}

func newHarness(t *testing.T, pool *pgxpool.Pool, sc *sitectx.Ctx, statusOf StatusFunc) *harness {
	t.Helper()
	h := &harness{sc: sc, pool: pool, logs: &bytes.Buffer{}}
	log := slog.New(slog.NewTextHandler(h.logs, nil))
	h.writer = dbwriter.New(pool, log)
	publish := func(ev realtime.Event, unitID string) {
		b, err := jsjson.Marshal(ev)
		if err != nil {
			t.Fatal(err)
		}
		h.events = append(h.events, published{unitID, string(b)})
		if pool != nil {
			checkCommitted(t, pool, b)
		}
	}
	h.w = NewWorker(sc, pool, h.writer, publish, statusOf, log)
	return h
}

// eventTables is the table each published event type describes.
var eventTables = map[string]string{"order_updated": "dispatch_order", "suggestion": "dispatch_suggestion", "alert": "alert"}

// checkCommitted reads the row of a published event from another connection: it must already be committed with the
// published status (events go out only after the writer job's transaction commits).
func checkCommitted(t *testing.T, pool *pgxpool.Pool, event []byte) {
	t.Helper()
	var ev struct {
		Type string `json:"type"`
		Data struct {
			ID     int64  `json:"id"`
			Status string `json:"status"`
			Kind   string `json:"kind"`
		} `json:"data"`
	}
	if err := json.Unmarshal(event, &ev); err != nil {
		t.Fatal(err)
	}
	if ev.Data.Kind == kindAssignment { // {kind:'assignment', unitId}: names no row
		return
	}
	var status string
	err := pool.QueryRow(t.Context(), "SELECT status FROM "+eventTables[ev.Type]+" WHERE id = $1", ev.Data.ID).Scan(&status)
	if err != nil || status != ev.Data.Status {
		t.Errorf("%s %d published before commit: db status %q (%v), event %q", ev.Type, ev.Data.ID, status, err, ev.Data.Status)
	}
}

func exec(t *testing.T, pool *pgxpool.Pool, q string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

// newPool is a migrated database with DT-305, the F2 and F4 fleets (and their excavators) and OPR-1001.
func newPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := migratetest.Migrated(t)
	for _, q := range []string{
		`INSERT INTO equipment_model (id, class, brand, model, icon) VALUES ('HD465-7R', 'dump_truck', 'K', 'HD', 'i')`,
		`INSERT INTO equipment_model (id, class, brand, model, icon) VALUES ('PC1250-8', 'excavator', 'K', 'PC', 'i')`,
		`INSERT INTO unit (id, model_id, class) VALUES ('DT-305', 'HD465-7R', 'dump_truck')`,
		`INSERT INTO unit (id, model_id, class) VALUES ('EX-02', 'PC1250-8', 'excavator')`,
		`INSERT INTO unit (id, model_id, class) VALUES ('EX-04', 'PC1250-8', 'excavator')`,
		`INSERT INTO material (code, name, unit, kind) VALUES ('OB', 'Overburden', 'BCM', 'waste') ON CONFLICT DO NOTHING`,
		`INSERT INTO geofence (id, name, type, geom) VALUES
		   ('GF-LZ-02', 'Area Front EX-02', 'loading', ST_Multi(ST_GeomFromText('POLYGON((110 -3, 110.001 -3, 110.001 -3.001, 110 -3))', 4326))),
		   ('GF-LZ-04', 'Area Front EX-04', 'loading', ST_Multi(ST_GeomFromText('POLYGON((111 -3, 111.001 -3, 111.001 -3.001, 111 -3))', 4326)))`,
		`INSERT INTO fleet (id, name, loader_unit_id, material_code, load_geofence_id) VALUES ('F2', 'Fleet EX-02', 'EX-02', 'OB', 'GF-LZ-02')`,
		`INSERT INTO fleet (id, name, loader_unit_id, material_code, load_geofence_id) VALUES ('F4', 'Fleet EX-04', 'EX-04', 'OB', 'GF-LZ-04')`,
		`INSERT INTO operator (id, full_name, crew, role) VALUES ('OPR-1001', 'N', 'A', 'operator')`,
	} {
		exec(t, pool, q)
	}
	return pool
}

// orderCtx is the old setup() context: DT-305 without a fleet and one road node PARK at the origin.
func orderCtx() *sitectx.Ctx {
	sc := &sitectx.Ctx{
		Proj:      geo.NewProjection(geo.SiteOrigin),
		Units:     sitectx.NewOrdered[sitectx.UnitInfo](),
		Fleets:    sitectx.NewOrdered[sitectx.FleetInfo](),
		Materials: sitectx.NewOrdered[sitectx.MaterialInfo](),
		Nodes:     sitectx.NewOrdered[geo.XY](),
	}
	sc.Units.Set(dt, sitectx.UnitInfo{ID: dt, Cls: "dump_truck"})
	sc.Nodes.Set("PARK", geo.XY{X: 0, Y: 0})
	return sc
}

type orderOpts struct {
	kind           string
	fleetID        *string
	target         string
	status         string
	acknowledgedAt *time.Time
}

func insertOrder(t *testing.T, pool *pgxpool.Pool, o orderOpts) int64 {
	t.Helper()
	if o.target == "" {
		o.target = "{}"
	}
	if o.status == "" {
		o.status = "sent"
	}
	var id int64
	err := pool.QueryRow(t.Context(), `
		INSERT INTO dispatch_order (unit_id, kind, fleet_id, target, status, created_at, acknowledged_at)
		VALUES ($1, $2, $3, $4::jsonb, $5, $6, $7) RETURNING id`,
		dt, o.kind, o.fleetID, o.target, o.status, at("01:00"), o.acknowledgedAt).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

type orderState struct {
	Status      string
	CompletedAt *time.Time
}

func order(t *testing.T, pool *pgxpool.Pool, id int64) orderState {
	t.Helper()
	var o orderState
	if err := pool.QueryRow(t.Context(), `SELECT status, completed_at FROM dispatch_order WHERE id = $1`, id).
		Scan(&o.Status, &o.CompletedAt); err != nil {
		t.Fatal(err)
	}
	return o
}

func TestAssignFleetAcked(t *testing.T) {
	pool := newPool(t)
	exec(t, pool, `INSERT INTO fleet_assignment (unit_id, fleet_id, started_at) VALUES ('DT-305', 'F4', $1)`, at("00:00"))
	h := newHarness(t, pool, orderCtx(), nil)
	id := insertOrder(t, pool, orderOpts{kind: "assign_fleet", fleetID: ptr("F2")})
	ts := at("02:00")
	h.w.OnOrderAcked(id, dt, ts.UnixMilli(), ptr(opr))
	h.flush(t)

	var fleet, by *string
	var ackAt *time.Time
	err := pool.QueryRow(t.Context(), `SELECT fleet_id, acknowledged_at, acknowledged_by FROM fleet_assignment
		WHERE unit_id = $1 AND ended_at IS NULL`, dt).Scan(&fleet, &ackAt, &by)
	if err != nil || *fleet != "F2" || !ackAt.Equal(ts) || *by != opr {
		t.Fatalf("open assignment = %v %v %v, %v", fleet, ackAt, by, err)
	}
	var ended int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM fleet_assignment WHERE unit_id = $1 AND ended_at = $2`, dt, ts).
		Scan(&ended); err != nil || ended != 1 {
		t.Fatalf("ended assignments = %d, %v; want 1", ended, err)
	}
	if got := order(t, pool, id).Status; got != "in_progress" {
		t.Errorf("status = %s, want in_progress", got)
	}
	// the context sees the new fleet (Get, modify, Set) and the order waits for its first cycle there
	if u, _ := h.sc.Units.Get(dt); u.FleetID == nil || *u.FleetID != "F2" {
		t.Errorf("ctx fleet = %v, want F2", u.FleetID)
	}
	h.w.OnCycle(dt, ptr("F1"), at("02:30").UnixMilli())
	h.flush(t)
	if got := order(t, pool, id).Status; got != "in_progress" {
		t.Errorf("cycle in another fleet completed the order: %s", got)
	}
	h.w.OnCycle(dt, ptr("F2"), at("02:31").UnixMilli())
	h.flush(t)
	if got := order(t, pool, id); got.Status != "completed" || !got.CompletedAt.Equal(at("02:31")) {
		t.Errorf("after the first cycle in F2 = %+v", got)
	}
}

func TestFollowRouteRunsStandbyCompletes(t *testing.T) {
	pool := newPool(t)
	h := newHarness(t, pool, orderCtx(), nil)
	fr := insertOrder(t, pool, orderOpts{kind: "follow_route", target: `{"nodeId":"PARK"}`})
	h.w.OnOrderAcked(fr, dt, at("02:00").UnixMilli(), ptr(opr))
	h.flush(t)
	if got := order(t, pool, fr); got.Status != "in_progress" || got.CompletedAt != nil {
		t.Errorf("follow_route = %+v", got)
	}
	sb := insertOrder(t, pool, orderOpts{kind: "standby"})
	h.w.OnOrderAcked(sb, dt, at("02:05").UnixMilli(), ptr(opr))
	h.flush(t)
	if got := order(t, pool, sb).Status; got != "completed" {
		t.Errorf("standby = %s, want completed", got)
	}
}

func TestGoToCompletesOnArrival(t *testing.T) {
	pool := newPool(t)
	h := newHarness(t, pool, orderCtx(), nil)
	id := insertOrder(t, pool, orderOpts{kind: "go_to", target: `{"nodeId":"PARK"}`})
	h.w.OnOrderAcked(id, dt, at("02:00").UnixMilli(), ptr(opr))
	h.flush(t)
	if h.w.OnPosition(dt, geo.XY{X: 25}, 10, at("02:10").UnixMilli()) {
		t.Fatal("arrived at 10 km/h")
	}
	t2 := at("02:11")
	if !h.w.OnPosition(dt, geo.XY{X: 25}, 2, t2.UnixMilli()) {
		t.Fatal("not arrived at 25 m and 2 km/h")
	}
	h.flush(t)
	if got := order(t, pool, id); got.Status != "completed" || !got.CompletedAt.Equal(t2) {
		t.Errorf("go_to = %+v", got)
	}
	last := h.events[len(h.events)-1]
	if last.unitID != dt || !strings.HasPrefix(last.json, `{"type":"order_updated","data":{"id":`) ||
		!strings.Contains(last.json, `"status":"completed"`) {
		t.Errorf("last event = %+v", last)
	}
	if h.w.OnPosition(dt, geo.XY{}, 0, at("02:12").UnixMilli()) {
		t.Error("still tracked after completion")
	}
}

func TestGoToReplacedByResume(t *testing.T) {
	pool := newPool(t)
	h := newHarness(t, pool, orderCtx(), nil)
	gt := insertOrder(t, pool, orderOpts{kind: "go_to", target: `{"nodeId":"PARK"}`})
	rs := insertOrder(t, pool, orderOpts{kind: "resume"})
	h.w.OnOrderAcked(gt, dt, at("02:00").UnixMilli(), ptr(opr))
	h.w.OnOrderAcked(rs, dt, at("02:01").UnixMilli(), ptr(opr))
	h.flush(t)
	if h.w.OnPosition(dt, geo.XY{}, 0, at("02:10").UnixMilli()) {
		t.Error("replaced go_to is still tracked")
	}
	h.flush(t)
	if got := order(t, pool, gt); got.Status != "cancelled" || got.CompletedAt != nil {
		t.Errorf("go_to = %+v, want cancelled", got)
	}
	// the tablet only hears about the new order, no popup about the old one
	if len(h.events) != 2 || h.countEvents(`"status":"in_progress"`) != 1 || h.countEvents(`"status":"completed"`) != 1 {
		t.Errorf("events = %+v", h.events)
	}
}

func TestInitTracksFollowRouteUnlessReplaced(t *testing.T) {
	pool := newPool(t)
	insertOrder(t, pool, orderOpts{
		kind: "follow_route", target: `{"nodeId":"PARK"}`, status: "in_progress", acknowledgedAt: ptr(at("02:00")),
	})
	a := newHarness(t, pool, orderCtx(), nil)
	if err := a.w.Init(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !a.w.OnPosition(dt, geo.XY{}, 0, at("02:30").UnixMilli()) {
		t.Error("in-progress follow_route not tracked after Init")
	}

	insertOrder(t, pool, orderOpts{kind: "resume", status: "completed", acknowledgedAt: ptr(at("02:05"))})
	b := newHarness(t, pool, orderCtx(), nil)
	if err := b.w.Init(t.Context()); err != nil {
		t.Fatal(err)
	}
	if b.w.OnPosition(dt, geo.XY{}, 0, at("02:30").UnixMilli()) {
		t.Error("replaced follow_route tracked after Init")
	}
}

// ---------------------------------------------------------------- snapshots (W:dispatch-snapshot.test.ts)

var (
	f2Trucks = []string{"DT-201", "DT-202", "DT-203", "DT-204", "DT-205", "DT-206", "DT-207", "DT-208", "DT-209"}
	f4Trucks = []string{"DT-210", "DT-211", "DT-212", "DT-213"}
)

func snapshotCtx() *sitectx.Ctx {
	sc := orderCtx()
	sc.Units.Clear()
	passes := json.RawMessage(`{"HD465-7R":5,"HD785-7":8}`)
	for _, ex := range []string{"EX-02", "EX-04"} {
		sc.Units.Set(ex, sitectx.UnitInfo{ID: ex, Cls: "excavator", ModelID: "PC1250-8", Specs: sitectx.UnitSpecs{Passes: passes}})
	}
	for _, id := range f2Trucks {
		sc.Units.Set(id, sitectx.UnitInfo{ID: id, Cls: "dump_truck", ModelID: "HD465-7R", FleetID: ptr("F2")})
	}
	for _, id := range f4Trucks {
		sc.Units.Set(id, sitectx.UnitInfo{ID: id, Cls: "dump_truck", ModelID: "HD465-7R", FleetID: ptr("F4")})
	}
	fleet := func(id, loader string, ct float64) sitectx.FleetInfo {
		return sitectx.FleetInfo{
			ID: id, Name: "Fleet " + loader, LoaderUnitID: &loader, MaterialCode: "OB", IsActive: true,
			Calibration: sitectx.FleetCalibration{LoadMin: 2.8, CycleTimeMinNoQueue: ct, TruckModel: "HD465-7R"},
		}
	}
	sc.Fleets.Set("F2", fleet("F2", "EX-02", 18.7))
	sc.Fleets.Set("F4", fleet("F4", "EX-04", 24.2))
	sc.Materials.Set("OB", sitectx.MaterialInfo{Code: "OB", Unit: "BCM"})
	sc.Payloads = []mining.PayloadRow{{ModelID: "HD465-7R", MaterialCode: "OB", Payload: 24}}
	return sc
}

func statuses(st map[string]mining.UnitStatus) StatusFunc {
	return func(id string) mining.UnitStatus { return st[id] }
}

func snapshot(t *testing.T, list []mining.FleetSnapshot, id string) mining.FleetSnapshot {
	t.Helper()
	for _, s := range list {
		if s.ID == id {
			return s
		}
	}
	t.Fatalf("no snapshot %s", id)
	return mining.FleetSnapshot{}
}

func TestSnapshotsNoBrokenUnits(t *testing.T) {
	h := newHarness(t, nil, snapshotCtx(), statuses(nil))
	f2 := snapshot(t, h.w.Snapshots(), "F2")
	if f2.Trucks != 9 || !f2.Active || !slices.Equal(f2.MovableTruckIDs[:2], []string{"DT-209", "DT-208"}) {
		t.Errorf("F2 = %+v", f2)
	}
	if f2.Payload != 24 || !slices.Contains(f2.AcceptsTruckModels, "HD785-7") {
		t.Errorf("F2 payload/models = %v %v", f2.Payload, f2.AcceptsTruckModels)
	}
}

func TestSnapshotsSkipOutOfServiceTrucks(t *testing.T) {
	h := newHarness(t, nil, snapshotCtx(), statuses(map[string]mining.UnitStatus{
		"DT-204": mining.StatusBreakdown, "DT-209": mining.StatusMaintenance, "DT-208": mining.StatusOffline,
	}))
	f2 := snapshot(t, h.w.Snapshots(), "F2")
	if f2.Trucks != 7 || slices.Contains(f2.MovableTruckIDs, "DT-204") || slices.Contains(f2.MovableTruckIDs, "DT-209") ||
		f2.MovableTruckIDs[0] != "DT-208" {
		t.Errorf("F2 = %+v", f2)
	}
}

func TestSnapshotsLoaderBreakdown(t *testing.T) {
	h := newHarness(t, nil, snapshotCtx(), statuses(map[string]mining.UnitStatus{"EX-04": mining.StatusBreakdown}))
	s := h.w.Snapshots()
	if snapshot(t, s, "F4").Active || !snapshot(t, s, "F2").Active {
		t.Errorf("F4 active %v, F2 active %v", snapshot(t, s, "F4").Active, snapshot(t, s, "F2").Active)
	}
}

// ---------------------------------------------------------------- Go additions

func TestEvaluateThrottle(t *testing.T) {
	h := newHarness(t, nil, snapshotCtx(), statuses(nil))
	t0 := at("03:00").UnixMilli()
	h.w.Evaluate(t0)
	h.w.Evaluate(t0 + 59_000)
	if got := h.writer.Backlog(); got != 1 {
		t.Fatalf("59 s apart: %d suggestion passes, want 1", got)
	}
	h.w.Evaluate(t0 + 60_000)
	if got := h.writer.Backlog(); got != 2 {
		t.Fatalf("60 s apart: %d suggestion passes, want 2", got)
	}
	h.w.ForceEvaluate()
	h.w.Evaluate(t0 + 61_000)
	if got := h.writer.Backlog(); got != 3 {
		t.Fatalf("after ForceEvaluate: %d suggestion passes, want 3", got)
	}
}

func TestEventsThroughPublish(t *testing.T) {
	pool := newPool(t)
	sc := snapshotCtx()
	st := map[string]mining.UnitStatus{}
	h := newHarness(t, pool, sc, statuses(st))

	// 1. F2 has too many trucks, F4 too few: a suggestion with its alert, alert first.
	t0 := at("03:00")
	h.w.Evaluate(t0.UnixMilli())
	h.flush(t)
	if len(h.events) != 2 {
		t.Fatalf("events = %+v", h.events)
	}
	var id int64
	if err := pool.QueryRow(t.Context(), `SELECT id FROM dispatch_suggestion`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	checkOpenEvents(t, h, id)

	// 2. Same situation a minute later: nothing new, nothing expired.
	h.w.Evaluate(t0.Add(time.Minute).UnixMilli())
	h.flush(t)
	if len(h.events) != 2 {
		t.Fatalf("repeat pass published %+v", h.events[2:])
	}

	// 3. EX-04 breaks down: no suggestion any more, the open one expires and its alert is dismissed.
	st["EX-04"] = mining.StatusBreakdown
	h.w.Evaluate(t0.Add(2 * time.Minute).UnixMilli())
	h.flush(t)
	if len(h.events) != 3 || h.events[2].json != `{"type":"suggestion","data":{"id":`+jsonInt(id)+`,"status":"expired"}}` {
		t.Fatalf("events = %+v", h.events)
	}
	var alertStatus string
	if err := pool.QueryRow(t.Context(), `SELECT status FROM alert WHERE ref_table = 'dispatch_suggestion' AND ref_id = $1`, id).
		Scan(&alertStatus); err != nil || alertStatus != "dismissed" {
		t.Errorf("alert status = %q, %v", alertStatus, err)
	}

	// 4. An acked order publishes order_updated on the unit channel in the TS key order.
	oid := insertOrder(t, pool, orderOpts{kind: "standby"})
	h.w.OnOrderAcked(oid, dt, at("04:00").UnixMilli(), nil)
	h.flush(t)
	want := `{"type":"order_updated","data":{"id":` + jsonInt(oid) + `,"unitId":"DT-305","kind":"standby","fleetId":null,` +
		`"status":"completed","createdAt":"2030-03-02T01:00:00.000Z","acknowledgedAt":"2030-03-02T04:00:00.000Z",` +
		`"completedAt":"2030-03-02T04:00:00.000Z"}}`
	if last := h.events[len(h.events)-1]; last.unitID != dt || last.json != want {
		t.Errorf("order event = %+v\nwant %s", last, want)
	}
}

// checkOpenEvents checks the alert and suggestion events of a new suggestion and the stored expected.
func checkOpenEvents(t *testing.T, h *harness, id int64) {
	t.Helper()
	alert := h.events[0]
	if alert.unitID != "" || !strings.HasPrefix(alert.json, `{"type":"alert","data":{"id":`) ||
		!strings.Contains(alert.json, `"type":"dispatch_suggestion","severity":"info","unitId":null,"title":"Saran dispatch: DT-208 & DT-209 ke Fleet EX-04"`) ||
		!strings.Contains(alert.json, `"createdAt":"2030-03-02T03:00:00.000Z","targetRoles":["dispatcher"],"lat":null,"lon":null}}`) {
		t.Errorf("alert event = %s", alert.json)
	}
	// fleet names since the front key (old 9834d03), not the loader units
	reason := "Pindahkan DT-208 & DT-209 dari Fleet EX-02 ke Fleet EX-04. Antre Fleet EX-02 6,5 jadi 0,9 mnt/rit, produksi naik ~99 BCM/jam."
	sug := h.events[1]
	wantPrefix := `{"type":"suggestion","data":{"id":` + jsonInt(id) + `,"status":"open","reason":"` + reason +
		`","unitIds":["DT-208","DT-209"],"fromFleetId":"F2","toFleetId":"F4","expected":{"before":{"F2":{"mf":`
	if sug.unitID != "" || !strings.HasPrefix(sug.json, wantPrefix) ||
		!strings.Contains(sug.json, `},"after":{"F2":{"mf":`) || !strings.Contains(sug.json, `,"prodPerHour":`) ||
		!strings.Contains(sug.json, `,"gain_per_shift":`) || !strings.HasSuffix(sug.json, `,"unit":"BCM"}}}`) {
		t.Errorf("suggestion event = %s", sug.json)
	}
	checkStoredExpected(t, h, id, sug.json)
}

// checkStoredExpected compares the stored expected with the published one (jsonb normalises key order: compare decoded).
func checkStoredExpected(t *testing.T, h *harness, id int64, event string) {
	t.Helper()
	var stored json.RawMessage
	if err := h.pool.QueryRow(t.Context(), `SELECT expected FROM dispatch_suggestion WHERE id = $1`, id).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	var ev struct {
		Data struct{ Expected any } `json:"data"`
	}
	var dbExpected any
	if json.Unmarshal([]byte(event), &ev) != nil || json.Unmarshal(stored, &dbExpected) != nil ||
		!reflect.DeepEqual(ev.Data.Expected, dbExpected) {
		t.Errorf("stored expected %s differs from the event", stored)
	}
}

// TestSuggestionEventVector pins the full `suggestion` event bytes against the old worker (tools/vectors/cases/dispatch.ts):
// the snapshots of snapshotCtx are the vector input, the event of a fresh database (id 1) its output.
func TestSuggestionEventVector(t *testing.T) {
	testvec.Run(t, "dispatch", map[string]testvec.Handler{
		"suggestionEvent": func(t *testing.T, in, out json.RawMessage) {
			var input struct {
				Snapshots []mining.FleetSnapshot `json:"snapshots"`
			}
			testvec.Decode(t, in, &input)
			var want string
			if err := json.Unmarshal(out, &want); err != nil {
				t.Fatal(err)
			}
			h := newHarness(t, newPool(t), snapshotCtx(), statuses(nil))
			got := h.w.Snapshots()
			for i := range got {
				slices.Sort(got[i].AcceptsTruckModels) // map key order; only includes() reads it
			}
			if !reflect.DeepEqual(got, input.Snapshots) {
				t.Fatalf("snapshots = %+v\nwant %+v", got, input.Snapshots)
			}
			h.w.Evaluate(at("03:00").UnixMilli())
			h.flush(t)
			if len(h.events) != 2 || h.events[1].json != want {
				t.Errorf("events = %+v\nwant suggestion %s", h.events, want)
			}
		},
	})
}

func TestResetFromDB(t *testing.T) {
	pool := newPool(t)
	exec(t, pool, `INSERT INTO fleet_assignment (unit_id, fleet_id, started_at) VALUES ('DT-305', 'F4', $1)`, at("01:00"))
	sc := orderCtx()
	sc.Fleets.Set("F9", sitectx.FleetInfo{ID: "F9"})
	sc.Fleets.Set("F4", sitectx.FleetInfo{ID: "F4", Name: "stale"})
	h := newHarness(t, pool, sc, nil)
	h.w.TrackArrival(dt, 1, geo.XY{})
	if err := h.w.ResetFromDB(t.Context()); err != nil {
		t.Fatal(err)
	}
	// F9 is gone, F4 keeps its place with the new row, F2 is appended (JS Map order)
	var ids []string
	sc.Fleets.Each(func(id string, f sitectx.FleetInfo) { ids = append(ids, id+"/"+f.Name) })
	if !slices.Equal(ids, []string{"F4/Fleet EX-04", "F2/Fleet EX-02"}) {
		t.Errorf("fleets = %v", ids)
	}
	if u, _ := sc.Units.Get(dt); u.FleetID == nil || *u.FleetID != "F4" {
		t.Errorf("unit fleet = %v, want F4", u.FleetID)
	}
	if h.w.OnPosition(dt, geo.XY{}, 0, at("02:00").UnixMilli()) {
		t.Error("arrival still tracked after reset")
	}
}

func jsonInt(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func TestPayloadTypes(t *testing.T) {
	jsjson.CheckType(t, reflect.TypeFor[OrderUpdated]())
	jsjson.CheckType(t, reflect.TypeFor[SuggestionExpired]())
	jsjson.CheckType(t, reflect.TypeFor[SuggestionOpen]())
	jsjson.CheckType(t, reflect.TypeFor[AssignmentUpdated]())
}
