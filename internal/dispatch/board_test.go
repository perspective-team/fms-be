package dispatch

// Tests of the control-room routes (Task 5): the board, orders, suggestions and the fleet action, through the real
// handler stack with a real Postgres and Redis. A recorder keeps the XADD and PUBLISH lines in send order, so the
// publish order and the payload bytes are asserted like the parity harness will compare them.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/geo"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/platform/config"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/road"
	"github.com/perspective-team/fms-be/internal/sitestate"
	"github.com/perspective-team/fms-be/internal/unitops/redisrec"
)

const (
	ctlSim  = "2030-03-02T02:00:00.000Z"
	ctlLive = `[{"id":"DT-103","st":"operating"},{"id":"DT-305","st":"standby"},{"id":"EX-01","st":"operating"},{"id":"EX-05","st":"standby"}]`
)

type ctlEnv struct {
	pool       *pgxpool.Pool
	rdb        *redis.Client
	rec        *redisrec.Recorder
	svc        *APIService
	roads      *road.GraphCache
	h          http.Handler
	dispatcher string // bearer tokens
	safety     string
}

// newCtlEnv is the apiPool database (units DT-103, DT-305, EX-01, EX-05, fleets F1 active with EX-01 and F5 inactive with
// EX-05, users dispatcher and safety), a pinned sim clock and a live snapshot of four units.
func newCtlEnv(t *testing.T) *ctlEnv {
	t.Helper()
	e := &ctlEnv{pool: apiPool(t), rdb: testenv.Redis(t)}
	ctx := context.WithoutCancel(t.Context())
	exec(t, e.pool, `INSERT INTO test_account (id, full_name, role, password_hash) VALUES ('safety', 'Dewi', 'safety', 'x')`)
	clear := func() { e.rdb.Del(ctx, "evt:ops", "sim:clock", "live:snapshot") }
	clear()
	e.rdb.HSet(ctx, "sim:clock", "simTime", ctlSim)
	e.rdb.Set(ctx, "live:snapshot", ctlLive, 0)
	t.Cleanup(clear)
	e.rec = redisrec.Attach(e.rdb)
	e.roads = road.NewGraphCache(e.pool)
	e.svc = NewAPIService(e.pool, e.rdb, func(context.Context, string) (*int64, error) { return nil, nil }).WithRoads(e.roads)
	store := auth.NewStore(e.pool, e.rdb, config.Config{})
	for user, dst := range map[string]*string{"dispatcher": &e.dispatcher, "safety": &e.safety} {
		tok, err := store.IssueControl(ctx, user)
		if err != nil {
			t.Fatal(err)
		}
		*dst = tok
	}
	mux := http.NewServeMux()
	api := httpx.NewAPI(mux)
	api.UseMiddleware(sitestate.Middleware(sitestate.NewProvider(e.pool, e.rdb)))
	RegisterRoutes(api, NewHandler(e.svc), store)
	e.h = httpx.Wrap(mux)
	return e
}

type ctlCall struct {
	method, path, body, token string
	lang                      string
}

func (e *ctlEnv) do(t *testing.T, c ctlCall) (int, string) {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), c.method, c.path, strings.NewReader(c.body))
	if c.body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	if c.lang != "" {
		req.AddCookie(&http.Cookie{Name: "fms_lang", Value: c.lang})
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec.Code, strings.TrimSpace(rec.Body.String())
}

// as is a call by the dispatcher.
func (e *ctlEnv) as(t *testing.T, method, path, body string) (int, string) {
	t.Helper()
	return e.do(t, ctlCall{method: method, path: path, body: body, token: e.dispatcher})
}

func (e *ctlEnv) lines(t *testing.T, want ...string) {
	t.Helper()
	if got := e.rec.Lines(); !slices.Equal(got, want) {
		t.Errorf("published\n got  %q\n want %q", got, want)
	}
}

func eq2(t *testing.T, code int, body string, wantCode int, want string) {
	t.Helper()
	if code != wantCode || body != want {
		t.Errorf("got %d %s\nwant %d %s", code, body, wantCode, want)
	}
}

// errBody is the error contract with msg as JSON.stringify writes it (quotes and backslashes escaped).
func errBody(code, msg string) string {
	m, err := jsjson.Marshal(msg)
	if err != nil {
		panic(err)
	}
	return `{"error":{"code":"` + code + `","message":` + string(m) + `}}`
}

func validation(msg string) string {
	return errBody("VALIDATION", "Data yang dikirim tidak valid"+msg+".")
}

// ctlOrder is the JSON of an order the way the old toOrder wrote it.
func ctlOrder(id int64, unit, kind, fleet, note, target, status, by, suggestion string) string {
	return fmt.Sprintf(`{"id":%d,"unitId":"%s","kind":"%s","fleetId":%s,"status":"%s","note":%s,"target":%s,"createdBy":%s,`+
		`"createdAt":"%s","acknowledgedAt":null,"completedAt":null,"suggestionId":%s}`,
		id, unit, kind, fleet, status, note, target, by, ctlSim, suggestion)
}

func opsCreated(id int64, unit string) string {
	return fmt.Sprintf(`XADD evt:ops {"ts":"%s","actor":"dispatcher","type":"order_created","unitId":"%s","orderId":%d}`, ctlSim, unit, id)
}

// orderLines are the four publishes of an announced order: ops, then the order to the board and the unit's tablet, then
// the simulator.
func orderLines(id int64, unit, order, simRest string) []string {
	ev := `{"type":"order","data":` + order + `}`
	return []string{
		opsCreated(id, unit),
		"PUBLISH ui:events " + ev,
		"PUBLISH ui:unit:" + unit + " " + ev,
		fmt.Sprintf(`PUBLISH cmd:sim {"cmd":"order","unitId":"%s",%s"execute":false}`, unit, simRest),
	}
}

func idOf(t *testing.T, body string) int64 {
	t.Helper()
	var r struct {
		Data struct {
			ID int64 `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &r); err != nil || r.Data.ID == 0 {
		t.Fatalf("no data.id in %s: %v", body, err)
	}
	return r.Data.ID
}

func ctlCount(t *testing.T, pool *pgxpool.Pool, q string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(t.Context(), q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// ---- board ----

// The board: key order of the old service, the pit of the loading area, the badge of the tablet session, the open and
// recent orders, the open suggestions. GET /orders is the same controller.
func TestBoardShape(t *testing.T) {
	e := newCtlEnv(t)
	pits, err := e.svc.pits.pitsOf("bka")
	if err != nil || len(pits) == 0 {
		t.Fatalf("pits: %v (%d)", err, len(pits))
	}
	ring := pits[0].Geometry[0][0]
	var x, y float64
	for _, p := range ring {
		x, y = x+p[0], y+p[1]
	}
	x, y = x/float64(len(ring)), y/float64(len(ring))
	if name, ok := geo.PitAt(x, y, pits); !ok || name != pits[0].Name {
		t.Fatalf("test point not inside %s", pits[0].Name)
	}
	exec(t, e.pool, `INSERT INTO geofence (id, name, type, geom) VALUES ('GF-PIT', 'Loading Pit', 'loading',
		ST_Multi(ST_MakeEnvelope($1::float8 - 0.00001, $2::float8 - 0.00001, $1::float8 + 0.00001, $2::float8 + 0.00001, 4326)))`, x, y)
	exec(t, e.pool, `UPDATE fleet SET load_geofence_id = 'GF-PIT' WHERE id = 'F5'`)
	exec(t, e.pool, `INSERT INTO unit_roster (unit_id, crew, operator_id) VALUES ('DT-103', 'A', 'OPR-1027')`)
	assign(t, e.pool, "DT-103", ptr("F1"), at("00:30"))
	openSession(t, e.pool, "DT-103", at("01:00"))
	exec(t, e.pool, `INSERT INTO dispatch_order (unit_id, kind, fleet_id, status, created_at, created_by) VALUES
		('DT-103', 'standby', NULL, 'sent', $1, 'dispatcher'),
		('DT-305', 'resume', NULL, 'completed', $2, 'dispatcher'),
		('DT-305', 'refuel', NULL, 'in_progress', $2, 'dispatcher')`, at("01:30"), at("22:00").AddDate(0, 0, -1))
	exec(t, e.pool, `INSERT INTO dispatch_suggestion (created_at, from_fleet_id, to_fleet_id, unit_ids, reason, expected, status)
		VALUES ($1, 'F1', 'F5', '{DT-103}', 'Kelebihan truk', '{"gain_per_hour": 25.5}', 'open'),
		       ($1, 'F1', 'F5', '{DT-103}', 'Lama', '{}', 'approved')`, at("01:45"))

	code, body := e.as(t, http.MethodGet, "/api/dispatch/board", "")
	var got struct {
		Data struct {
			Fleets []map[string]json.RawMessage `json:"fleets"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &got); err != nil || code != http.StatusOK {
		t.Fatalf("board %d %s: %v", code, body, err)
	}
	// key order of the old object: query columns, then pitName
	// fleet keyed on a front (9834d03): no loader columns, loadGeofenceId before loadName
	wantKeys := `{"id":"F1","name":"Fleet EX-01","materialCode":"OB",` +
		`"materialName":"Overburden","materialUnit":"BCM","isActive":true,"loadGeofenceId":"GF-LZ-01","loadName":"Loading 01","dumpName":"Dumping T1",` +
		`"haulKm":null,"calibration":{"per_shift_est":5710,"ritase_per_truck_per_shift":20.4},"loadLon":110.0005,` +
		`"loadLat":-3.0004999999999997,"pitName":null}`
	if !strings.Contains(body, `"fleets":[`+wantKeys+`,{"id":"F5","name":"Fleet EX-05","materialCode":"OB",`) {
		t.Errorf("fleet F1 not as expected:\n%s", body)
	}
	if !strings.Contains(body, `"loadName":"Loading Pit","dumpName":null,"haulKm":null,"calibration":{},`) ||
		!strings.Contains(body, `"pitName":"`+pits[0].Name+`"}`) {
		t.Errorf("fleet F5 has no pit name:\n%s", body)
	}
	wantTail := `"trucks":[` +
		`{"id":"DT-103","modelId":"HD465-7R","fleetId":"F1","crewAName":"Joko Susilo","crewBName":null,` +
		`"session":{"operatorName":"Joko Susilo","loginAt":"2030-03-02T01:00:00.000Z","acknowledged":false}},` +
		`{"id":"DT-305","modelId":"HD465-7R","fleetId":null,"crewAName":null,"crewBName":null,"session":null}],` +
		`"orders":[` +
		strings.Replace(ctlOrder(1, "DT-103", "standby", "null", "null", "{}", "sent", `"dispatcher"`, "null"), ctlSim, "2030-03-02T01:30:00.000Z", 1) + `,` +
		strings.Replace(ctlOrder(3, "DT-305", "refuel", "null", "null", "{}", "in_progress", `"dispatcher"`, "null"), ctlSim, "2030-03-01T22:00:00.000Z", 1) + `],` +
		`"suggestions":[{"id":1,"createdAt":"2030-03-02T01:45:00.000Z","fromFleetId":"F1","toFleetId":"F5","unitIds":["DT-103"],` +
		`"reason":"Kelebihan truk","expected":{"gain_per_hour":25.5},"status":"open"}]}}`
	if !strings.HasSuffix(body, wantTail) {
		t.Errorf("tail\n got  %s\n want ...%s", body[max(0, len(body)-len(wantTail)-40):], wantTail)
	}
	if !strings.HasPrefix(body, `{"data":{"now":"`+ctlSim+`","fleets":[`) {
		t.Errorf("head %s", body[:60])
	}
	// the crew name query reads the roster; the old route file gives GET /orders the same controller
	c2, b2 := e.as(t, http.MethodGet, "/api/dispatch/orders", "")
	eq2(t, c2, b2, code, body)
}

func TestBoardEmptyLists(t *testing.T) {
	e := newCtlEnv(t)
	exec(t, e.pool, `DELETE FROM fleet`)
	exec(t, e.pool, `DELETE FROM unit`)
	code, body := e.as(t, http.MethodGet, "/api/dispatch/board", "")
	eq2(t, code, body, http.StatusOK, `{"data":{"now":"`+ctlSim+`","fleets":[],"trucks":[],"orders":[],"suggestions":[]}}`)
}

// ---- create order ----

// The order is saved, then the worker, the board and tablet and the simulator hear about it, in the old order.
func TestCreateOrderPublishes(t *testing.T) {
	e := newCtlEnv(t)
	code, body := e.as(t, http.MethodPost, "/api/dispatch/orders",
		`{"unitId":"DT-305","kind":"assign_fleet","fleetId":"F1","note":"  Pindah dulu "}`)
	id := idOf(t, body)
	order := ctlOrder(id, "DT-305", "assign_fleet", `"F1"`, `"Pindah dulu"`, "{}", "sent", `"dispatcher"`, "null")
	eq2(t, code, body, http.StatusCreated, `{"data":`+order+`}`)
	e.lines(t, orderLines(id, "DT-305", order, `"kind":"assign_fleet","orderId":`+fmt.Sprint(id)+`,"fleetId":"F1","reasonCode":null,`)...)
	if n := ctlCount(t, e.pool, `SELECT count(*)::int FROM dispatch_order WHERE route_id IS NULL AND suggestion_id IS NULL`); n != 1 {
		t.Errorf("rows %d", n)
	}
}

// A free point, a standby reason and a label go into `target`; the simulator gets the point and the reason.
func TestCreateOrderTargets(t *testing.T) {
	e := newCtlEnv(t)
	code, body := e.as(t, http.MethodPost, "/api/dispatch/orders",
		`{"unitId":"DT-305","kind":"go_to","lon":116.85,"lat":-0.62,"label":"Titik uji","nodeId":""}`)
	id := idOf(t, body)
	order := ctlOrder(id, "DT-305", "go_to", "null", "null", `{"lat":-0.62,"lon":116.85,"label":"Titik uji"}`, "sent", `"dispatcher"`, "null")
	eq2(t, code, body, http.StatusCreated, `{"data":`+order+`}`)
	// nodeId "" is sent to the simulator but not kept in target (an empty string is falsy in the old code)
	e.lines(t, orderLines(id, "DT-305", order,
		`"kind":"go_to","orderId":`+fmt.Sprint(id)+`,"fleetId":null,"nodeId":"","lon":116.85,"lat":-0.62,"reasonCode":null,`)...)
	e.rec.Reset()
	code, body = e.as(t, http.MethodPost, "/api/dispatch/orders", `{"unitId":"DT-305","kind":"standby","reasonCode":"S12"}`)
	id = idOf(t, body)
	order = ctlOrder(id, "DT-305", "standby", "null", "null", `{"reasonCode":"S12"}`, "sent", `"dispatcher"`, "null")
	eq2(t, code, body, http.StatusCreated, `{"data":`+order+`}`)
}

// A newer order replaces the unaccepted one: the tablet and the board hear that the old one was cancelled first.
func TestCreateOrderReplacesSent(t *testing.T) {
	e := newCtlEnv(t)
	_, first := e.as(t, http.MethodPost, "/api/dispatch/orders", `{"unitId":"DT-305","kind":"standby"}`)
	firstID := idOf(t, first)
	e.rec.Reset()
	_, second := e.as(t, http.MethodPost, "/api/dispatch/orders", `{"unitId":"DT-305","kind":"resume"}`)
	id := idOf(t, second)
	cancel := fmt.Sprintf(`{"type":"order_updated","data":{"id":%d,"unitId":"DT-305","status":"cancelled"}}`, firstID)
	want := []string{"PUBLISH ui:events " + cancel, "PUBLISH ui:unit:DT-305 " + cancel}
	order := ctlOrder(id, "DT-305", "resume", "null", "null", "{}", "sent", `"dispatcher"`, "null")
	want = append(want, orderLines(id, "DT-305", order, `"kind":"resume","orderId":`+fmt.Sprint(id)+`,"fleetId":null,"reasonCode":null,`)...)
	e.lines(t, want...)
	if n := ctlCount(t, e.pool, `SELECT count(*)::int FROM dispatch_order WHERE status = 'sent'`); n != 1 {
		t.Errorf("%d orders still sent", n)
	}
	if n := ctlCount(t, e.pool, `SELECT count(*)::int FROM dispatch_order WHERE id = $1 AND status = 'cancelled'`, firstID); n != 1 {
		t.Error("first order not cancelled")
	}
}

func routeFixture(t *testing.T, e *ctlEnv) {
	t.Helper()
	for _, q := range []string{
		`INSERT INTO road_node (id, kind, name, geom) VALUES
		   ('N1', 'junction', 'N1', ST_SetSRID(ST_MakePoint(116.85, -0.62), 4326)),
		   ('N2', 'junction', 'N2', ST_SetSRID(ST_MakePoint(116.85, -0.61), 4326))`,
		`INSERT INTO road_segment (id, road_code, road_name, from_node, to_node, kind, length_m, speed_limit_kmh, source, is_active, geom)
		   VALUES ('E1', 'HR-01', 'Hauling', 'N1', 'N2', 'haul', 1111.9, 40, 'site', true,
		           ST_GeomFromText('LINESTRING(116.85 -0.62, 116.85 -0.61)', 4326))`,
		`INSERT INTO route (id, name, kind, from_node, to_node, edges) VALUES
		   ('R-C-01', 'Rute uji', 'custom', 'N1', 'N2', '[{"edge":"E1","dir":"forward"}]'),
		   ('R-C-02', 'Rute kosong', 'custom', 'N1', 'N2', '[]'),
		   ('R-C-03', 'Rute tanpa ujung', 'custom', NULL, NULL, '[{"edge":"E1","dir":"forward"}]')`,
	} {
		exec(t, e.pool, q)
	}
}

// follow_route: the route's name, end node and id go into target; the simulator gets the route's start node and edges.
func TestCreateOrderFollowRoute(t *testing.T) {
	e := newCtlEnv(t)
	routeFixture(t, e)
	code, body := e.as(t, http.MethodPost, "/api/dispatch/orders", `{"unitId":"DT-305","kind":"follow_route","routeId":"R-C-01"}`)
	id := idOf(t, body)
	order := ctlOrder(id, "DT-305", "follow_route", "null", "null", `{"label":"Rute uji","nodeId":"N2","routeId":"R-C-01"}`, "sent", `"dispatcher"`, "null")
	eq2(t, code, body, http.StatusCreated, `{"data":`+order+`}`)
	e.lines(t, orderLines(id, "DT-305", order,
		`"kind":"follow_route","orderId":`+fmt.Sprint(id)+`,"fleetId":null,"nodeId":"N2","reasonCode":null,"fromNode":"N1",`+
			`"edges":[{"edge":"E1","dir":"forward"}],`)...)
	if n := ctlCount(t, e.pool, `SELECT count(*)::int FROM dispatch_order WHERE route_id = 'R-C-01'`); n != 1 {
		t.Errorf("route_id not saved (%d)", n)
	}
}

// A route that is gone, has no edges or no end nodes is 404 "Rute"; nothing is saved or published.
func TestCreateOrderNoRoute(t *testing.T) {
	e := newCtlEnv(t)
	routeFixture(t, e)
	for _, id := range []string{"R-X-99", "R-C-02", "R-C-03"} {
		code, body := e.as(t, http.MethodPost, "/api/dispatch/orders", `{"unitId":"DT-305","kind":"follow_route","routeId":"`+id+`"}`)
		eq2(t, code, body, http.StatusNotFound, errBody("NOT_FOUND", "Rute tidak ditemukan. Muat ulang halaman lalu coba lagi."))
	}
	e.lines(t)
	if n := ctlCount(t, e.pool, `SELECT count(*)::int FROM dispatch_order`); n != 0 {
		t.Errorf("%d orders saved", n)
	}
}

// A route over a road switched off is 409 ROUTE_ROAD_INACTIVE; the graph is read from the cache, rebuilt after a reset.
func TestCreateOrderRoadInactive(t *testing.T) {
	e := newCtlEnv(t)
	routeFixture(t, e)
	exec(t, e.pool, `UPDATE road_segment SET is_active = false WHERE id = 'E1'`)
	e.roads.Reset()
	code, body := e.as(t, http.MethodPost, "/api/dispatch/orders", `{"unitId":"DT-305","kind":"follow_route","routeId":"R-C-01"}`)
	eq2(t, code, body, http.StatusConflict,
		errBody("ROUTE_ROAD_INACTIVE", "Rute ini melewati ruas nonaktif E1. Aktifkan ruasnya atau buat rute baru."))
	e.lines(t)
	code, body = e.do(t, ctlCall{
		method: http.MethodPost, path: "/api/dispatch/orders", token: e.dispatcher, lang: "en",
		body: `{"unitId":"DT-305","kind":"follow_route","routeId":"R-C-01"}`,
	})
	eq2(t, code, body, http.StatusConflict,
		errBody("ROUTE_ROAD_INACTIVE", "This route passes inactive segment E1. Activate the segment or make a new route."))
}

// Every refusal of prepareOrder, in its status, and nothing is saved or published.
func TestCreateOrderRefused(t *testing.T) {
	e := newCtlEnv(t)
	assign(t, e.pool, "DT-103", ptr("F1"), at("00:30"))
	e.rdb.Set(t.Context(), "live:snapshot", `[{"id":"DT-103","st":"operating"},{"id":"DT-305","st":"breakdown"},{"id":"EX-01","st":"operating"}]`, 0)
	for _, c := range []struct {
		name, body string
		status     int
		want       string
	}{
		{"unit not live", `{"unitId":"DT-999","kind":"standby"}`, 404, errBody("NOT_FOUND", "Unit DT-999 tidak ditemukan. Muat ulang halaman lalu coba lagi.")},
		{"fleet move of a loader", `{"unitId":"EX-01","kind":"assign_fleet","fleetId":"F1"}`, 400, errBody("BAD_REQUEST", "Pindah fleet hanya untuk dump truck.")},
		{"already in that fleet", `{"unitId":"DT-103","kind":"assign_fleet","fleetId":"F1"}`, 409, errBody("CONFLICT", "DT-103 sudah di fleet itu.")},
		{"fleet inactive", `{"unitId":"DT-103","kind":"assign_fleet","fleetId":"F5"}`, 409, errBody("CONFLICT", "Fleet EX-05 belum aktif. Aktifkan fleet dulu.")},
		{"fleet unknown", `{"unitId":"DT-103","kind":"assign_fleet","fleetId":"F9"}`, 404, errBody("NOT_FOUND", "Fleet tidak ditemukan. Muat ulang halaman lalu coba lagi.")},
		{"breakdown", `{"unitId":"DT-305","kind":"standby"}`, 409, errBody("CONFLICT", "DT-305 sedang breakdown. Selesaikan perbaikan dulu.")},
	} {
		code, body := e.as(t, http.MethodPost, "/api/dispatch/orders", c.body)
		if code != c.status || body != c.want {
			t.Errorf("%s: got %d %s\nwant %d %s", c.name, code, body, c.status, c.want)
		}
	}
	e.lines(t)
	if n := ctlCount(t, e.pool, `SELECT count(*)::int FROM dispatch_order`); n != 0 {
		t.Errorf("%d orders saved", n)
	}
	// taking a truck out of its fleet (`fleetId: null`) is an assign_fleet order too; the truck is in F1, so it is allowed
	code, body := e.as(t, http.MethodPost, "/api/dispatch/orders", `{"unitId":"DT-103","kind":"assign_fleet","fleetId":null}`)
	id := idOf(t, body)
	eq2(t, code, body, http.StatusCreated, `{"data":`+ctlOrder(id, "DT-103", "assign_fleet", "null", "null", "{}", "sent", `"dispatcher"`, "null")+`}`)
}

// zod's first issue of the order body: the text, the path and the language.
func TestCreateOrderBodyIssues(t *testing.T) {
	e := newCtlEnv(t)
	oneOf := `Pilihan tidak valid: diharapkan salah satu dari "assign_fleet"|"go_to"|"follow_route"|"standby"|"resume"|"go_to_workshop"|"refuel"|"next_dump"|"next_load"|"load_now"|"dump_now"`
	for _, c := range []struct{ name, body, want string }{
		{"empty object", `{}`, validation(" (unitId): Input tidak valid: diharapkan string, diterima undefined")},
		{"unit pattern", `{"unitId":"x","kind":"standby"}`, validation(" (unitId): Kode unit tidak valid")},
		{"unit type", `{"unitId":5,"kind":"standby"}`, validation(" (unitId): Input tidak valid: diharapkan string, diterima number")},
		{"missing kind", `{"unitId":"DT-305"}`, validation(" (kind): " + oneOf)},
		{"bad kind", `{"unitId":"DT-305","kind":"fly"}`, validation(" (kind): " + oneOf)},
		{"fleet pattern", `{"unitId":"DT-305","kind":"assign_fleet","fleetId":"X1"}`, validation(" (fleetId): Fleet tidak valid")},
		{"reason pattern", `{"unitId":"DT-305","kind":"standby","reasonCode":"x"}`, validation(` (reasonCode): String tidak valid: harus sesuai pola /^S\d{2}$/`)},
		{"node too long", `{"unitId":"DT-305","kind":"go_to","nodeId":"` + strings.Repeat("N", 21) + `"}`, validation(" (nodeId): Terlalu besar: diharapkan string memiliki <=20 karakter")},
		{"lon too big", `{"unitId":"DT-305","kind":"go_to","lon":117,"lat":-0.62}`, validation(" (lon): Titik di luar area site")},
		{"lat too small", `{"unitId":"DT-305","kind":"go_to","lon":116.85,"lat":-1}`, validation(" (lat): Titik di luar area site")},
		{"label too long", `{"unitId":"DT-305","kind":"go_to","nodeId":"N","label":"` + strings.Repeat("l", 81) + `"}`, validation(" (label): Terlalu besar: diharapkan string memiliki <=80 karakter")},
		{"note too long", `{"unitId":"DT-305","kind":"standby","note":"` + strings.Repeat("n", 301) + `"}`, validation(" (note): Terlalu besar: diharapkan string memiliki <=300 karakter")},
		{"route pattern", `{"unitId":"DT-305","kind":"follow_route","routeId":"r1"}`, validation(` (routeId): String tidak valid: harus sesuai pola /^R-[A-Z0-9-]+$/`)},
		{"fleet needed", `{"unitId":"DT-305","kind":"assign_fleet"}`, validation(" (fleetId): Pilih fleet tujuan")},
		{"route needed", `{"unitId":"DT-305","kind":"follow_route"}`, validation(" (routeId): Pilih rute")},
		{"point needed", `{"unitId":"DT-305","kind":"go_to"}`, validation(" (nodeId): Pilih titik tujuan")},
		{"lon without lat", `{"unitId":"DT-305","kind":"go_to","lon":116.85}`, validation(" (nodeId): Pilih titik tujuan")},
		{"empty node is no point", `{"unitId":"DT-305","kind":"go_to","nodeId":""}`, validation(" (nodeId): Pilih titik tujuan")},
	} {
		code, body := e.as(t, http.MethodPost, "/api/dispatch/orders", c.body)
		if code != http.StatusBadRequest || body != c.want {
			t.Errorf("%s: got %d %s\nwant 400 %s", c.name, code, body, c.want)
		}
	}
	code, body := e.do(t, ctlCall{method: http.MethodPost, path: "/api/dispatch/orders", token: e.dispatcher, lang: "en", body: `{"unitId":"x","kind":"standby"}`})
	eq2(t, code, body, http.StatusBadRequest, errBody("VALIDATION", "The submitted data is not valid (unitId): Invalid unit code."))
	// the old dictionary has no entry for this text, so zod's own English shows (kept)
	code, body = e.do(t, ctlCall{method: http.MethodPost, path: "/api/dispatch/orders", token: e.dispatcher, lang: "en", body: `{"unitId":"DT-305","kind":"go_to","lon":117,"lat":-0.62}`})
	eq2(t, code, body, http.StatusBadRequest, errBody("VALIDATION", "The submitted data is not valid (lon): Invalid input."))
	code, body = e.as(t, http.MethodPost, "/api/dispatch/orders", `not json`)
	eq2(t, code, body, http.StatusBadRequest, errBody("BAD_REQUEST", "Body permintaan bukan JSON yang valid."))
	e.lines(t)
}

// ---- suggestions ----

func suggestionFixture(t *testing.T, e *ctlEnv, units, to string) int64 {
	t.Helper()
	var id int64
	err := e.pool.QueryRow(t.Context(), `INSERT INTO dispatch_suggestion (created_at, from_fleet_id, to_fleet_id, unit_ids, reason, expected)
		VALUES ($1, 'F5', $3, $2::text[], 'Uji', '{}') RETURNING id`, at("01:00"), units, to).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	exec(t, e.pool, `INSERT INTO alert (type, severity, ref_table, ref_id, title) VALUES ('dispatch_suggestion', 'info', 'dispatch_suggestion', $1, 'Saran')`, id)
	return id
}

// Approve: all trucks get their order in one transaction, announced after it, then the board hears the suggestion is
// approved; the alert of the suggestion is resolved by the user.
func TestSuggestionApprove(t *testing.T) {
	e := newCtlEnv(t)
	sid := suggestionFixture(t, e, "{DT-305}", "F1")
	code, body := e.as(t, http.MethodPost, fmt.Sprintf("/api/dispatch/suggestions/%d/approve", sid), "")
	oid := idOf2(t, body)
	order := ctlOrder(oid, "DT-305", "assign_fleet", `"F1"`, "null", "{}", "sent", `"dispatcher"`, fmt.Sprint(sid))
	eq2(t, code, body, http.StatusOK, fmt.Sprintf(`{"data":{"id":%d,"status":"approved","orders":[%s]}}`, sid, order))
	want := orderLines(oid, "DT-305", order, `"kind":"assign_fleet","orderId":`+fmt.Sprint(oid)+`,"fleetId":"F1","reasonCode":null,`)
	want = append(want, fmt.Sprintf(`PUBLISH ui:events {"type":"suggestion","data":{"id":%d,"status":"approved"}}`, sid))
	e.lines(t, want...)
	var status, by string
	if err := e.pool.QueryRow(t.Context(), `SELECT status, decided_by FROM dispatch_suggestion WHERE id = $1`, sid).Scan(&status, &by); err != nil || status != "approved" || by != "dispatcher" {
		t.Errorf("suggestion %q by %q: %v", status, by, err)
	}
	if err := e.pool.QueryRow(t.Context(), `SELECT status, resolved_by FROM alert WHERE ref_id = $1`, sid).Scan(&status, &by); err != nil || status != "resolved" || by != "dispatcher" {
		t.Errorf("alert %q by %q: %v", status, by, err)
	}
	// approved once: the second time it is stale and nothing more is saved
	e.rec.Reset()
	code, body = e.as(t, http.MethodPost, fmt.Sprintf("/api/dispatch/suggestions/%d/approve", sid), "")
	eq2(t, code, body, http.StatusConflict, errBody("CONFLICT", "Saran ini sudah diputuskan atau kedaluwarsa."))
	e.lines(t)
}

func idOf2(t *testing.T, body string) int64 {
	t.Helper()
	var r struct {
		Data struct {
			Orders []struct {
				ID int64 `json:"id"`
			} `json:"orders"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &r); err != nil || len(r.Data.Orders) == 0 {
		t.Fatalf("no data.orders in %s: %v", body, err)
	}
	return r.Data.Orders[0].ID
}

// One truck that cannot take the order (breakdown) stops the whole approve: 409, nothing saved, the suggestion stays open.
func TestSuggestionApproveAllOrNothing(t *testing.T) {
	e := newCtlEnv(t)
	e.rdb.Set(t.Context(), "live:snapshot", `[{"id":"DT-103","st":"breakdown"},{"id":"DT-305","st":"standby"}]`, 0)
	sid := suggestionFixture(t, e, "{DT-305,DT-103}", "F1")
	code, body := e.as(t, http.MethodPost, fmt.Sprintf("/api/dispatch/suggestions/%d/approve", sid), "")
	eq2(t, code, body, http.StatusConflict, errBody("CONFLICT", "DT-103 sedang breakdown. Selesaikan perbaikan dulu."))
	e.lines(t)
	if n := ctlCount(t, e.pool, `SELECT count(*)::int FROM dispatch_order`); n != 0 {
		t.Errorf("%d orders saved", n)
	}
	if n := ctlCount(t, e.pool, `SELECT count(*)::int FROM dispatch_suggestion WHERE id = $1 AND status = 'open'`, sid); n != 1 {
		t.Error("suggestion not open any more")
	}
}

func TestSuggestionReject(t *testing.T) {
	e := newCtlEnv(t)
	sid := suggestionFixture(t, e, "{DT-305}", "F1")
	code, body := e.as(t, http.MethodPost, fmt.Sprintf("/api/dispatch/suggestions/%d/reject", sid), "")
	eq2(t, code, body, http.StatusOK, fmt.Sprintf(`{"data":{"id":%d,"status":"rejected"}}`, sid))
	e.lines(t, fmt.Sprintf(`PUBLISH ui:events {"type":"suggestion","data":{"id":%d,"status":"rejected"}}`, sid))
	var status string
	if err := e.pool.QueryRow(t.Context(), `SELECT status FROM alert WHERE ref_id = $1`, sid).Scan(&status); err != nil || status != "resolved" {
		t.Errorf("alert %q: %v", status, err)
	}
	e.rec.Reset()
	code, body = e.as(t, http.MethodPost, fmt.Sprintf("/api/dispatch/suggestions/%d/reject", sid), "")
	eq2(t, code, body, http.StatusConflict, errBody("CONFLICT", "Saran ini sudah diputuskan atau kedaluwarsa."))
	code, body = e.as(t, http.MethodPost, "/api/dispatch/suggestions/99999/approve", "")
	eq2(t, code, body, http.StatusConflict, errBody("CONFLICT", "Saran ini sudah diputuskan atau kedaluwarsa."))
	e.lines(t)
}

// The id is parsed before the decision name; an unknown decision is 404 "Aksi saran".
func TestSuggestionDecisionInput(t *testing.T) {
	e := newCtlEnv(t)
	for _, c := range []struct {
		path, want string
		status     int
	}{
		{"/api/dispatch/suggestions/1/foo", errBody("NOT_FOUND", "Aksi saran tidak ditemukan. Muat ulang halaman lalu coba lagi."), 404},
		{"/api/dispatch/suggestions/abc/foo", validation(": Input tidak valid: diharapkan number, diterima NaN"), 400},
		{"/api/dispatch/suggestions/0/approve", validation(": Terlalu kecil: diharapkan number menjadi >0"), 400},
		{"/api/dispatch/suggestions/1.5/approve", validation(": Input tidak valid: diharapkan int, diterima number"), 400},
	} {
		code, body := e.as(t, http.MethodPost, c.path, "")
		if code != c.status || body != c.want {
			t.Errorf("%s: got %d %s\nwant %d %s", c.path, code, body, c.status, c.want)
		}
	}
}

// ---- fleet action ----

// Activate: the fleet switches on, the worker and simulator are told, every truck gets an order, the refused ones are
// skipped with their reason, and the board is told (no loader tablet channel since the front key).
func TestFleetActionToggles(t *testing.T) {
	e := newCtlEnv(t)
	e.rdb.Set(t.Context(), "live:snapshot", ctlLive, 0)
	code, body := e.as(t, http.MethodPost, "/api/fleets/F5/activate", `{"unitIds":["DT-305","DT-999","EX-01"]}`)
	oid := idOf2(t, body)
	order := ctlOrder(oid, "DT-305", "assign_fleet", `"F5"`, "null", "{}", "sent", `"dispatcher"`, "null")
	eq2(t, code, body, http.StatusOK, `{"data":{"id":"F5","active":true,"orders":[`+order+`],"skipped":[`+
		`{"unitId":"DT-999","reason":"Unit DT-999 tidak ditemukan. Muat ulang halaman lalu coba lagi."},`+
		`{"unitId":"EX-01","reason":"Pindah fleet hanya untuk dump truck."}]}}`)
	want := []string{
		`XADD evt:ops {"ts":"` + ctlSim + `","actor":"dispatcher","type":"fleet_changed","fleetId":"F5","active":true}`,
		`PUBLISH cmd:sim {"cmd":"fleet_active","fleetId":"F5","active":true}`,
	}
	want = append(want, orderLines(oid, "DT-305", order, `"kind":"assign_fleet","orderId":`+fmt.Sprint(oid)+`,"fleetId":"F5","reasonCode":null,`)...)
	fleetEv := `{"type":"order_updated","data":{"kind":"fleet","fleetId":"F5","active":true}}`
	want = append(want, "PUBLISH ui:events "+fleetEv)
	e.lines(t, want...)
	var active bool
	var by, updatedAt string
	if err := e.pool.QueryRow(t.Context(), `SELECT is_active, updated_by, to_char(updated_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI')
		FROM fleet WHERE id = 'F5'`).Scan(&active, &by, &updatedAt); err != nil || !active || by != "dispatcher" || updatedAt != "2030-03-02T02:00" {
		t.Errorf("fleet row %t %q %q: %v", active, by, updatedAt, err)
	}

	// the fleet has a truck now: it cannot be switched off
	assign(t, e.pool, "DT-305", ptr("F5"), at("02:00"))
	e.rec.Reset()
	code, body = e.as(t, http.MethodPost, "/api/fleets/F5/deactivate", "")
	eq2(t, code, body, http.StatusConflict, errBody("CONFLICT", "Masih ada truk di Fleet EX-05. Pindahkan truknya dulu sebelum menonaktifkan."))
	e.lines(t)
	assign(t, e.pool, "DT-305", nil, at("02:10"))
	code, body = e.as(t, http.MethodPost, "/api/fleets/F5/deactivate", "")
	eq2(t, code, body, http.StatusOK, `{"data":{"id":"F5","active":false,"orders":[],"skipped":[]}}`)
	e.lines(t,
		`XADD evt:ops {"ts":"`+ctlSim+`","actor":"dispatcher","type":"fleet_changed","fleetId":"F5","active":false}`,
		`PUBLISH cmd:sim {"cmd":"fleet_active","fleetId":"F5","active":false}`,
		`PUBLISH ui:events {"type":"order_updated","data":{"kind":"fleet","fleetId":"F5","active":false}}`,
	)
}

// The body of activate is lenient (any failure means no trucks); deactivate never reads it.
func TestFleetActionLenientBody(t *testing.T) {
	e := newCtlEnv(t)
	for _, body := range []string{``, `nope`, `{"unitIds":["x"]}`, `{"unitIds":null}`, `[]`} {
		code, got := e.as(t, http.MethodPost, "/api/fleets/F5/activate", body)
		eq2(t, code, got, http.StatusOK, `{"data":{"id":"F5","active":true,"orders":[],"skipped":[]}}`)
	}
	code, got := e.as(t, http.MethodPost, "/api/fleets/F5/deactivate", `{"unitIds":["DT-305"]}`)
	eq2(t, code, got, http.StatusOK, `{"data":{"id":"F5","active":false,"orders":[],"skipped":[]}}`)
}

// Refusals of the fleet action: the unknown action is 404 before the session is checked, then the fleet id, an unknown
// fleet, a loader another active fleet uses.
func TestFleetActionRefused(t *testing.T) {
	e := newCtlEnv(t)
	notFound := func(what string) string {
		return errBody("NOT_FOUND", what+" tidak ditemukan. Muat ulang halaman lalu coba lagi.")
	}
	code, body := e.do(t, ctlCall{method: http.MethodPost, path: "/api/fleets/F5/foo"})
	eq2(t, code, body, http.StatusNotFound, notFound("Aksi fleet"))
	code, body = e.do(t, ctlCall{method: http.MethodPost, path: "/api/fleets/F5/foo", token: e.dispatcher, lang: "en"})
	eq2(t, code, body, http.StatusNotFound, errBody("NOT_FOUND", "Fleet action not found. Reload the page, then try again."))
	code, body = e.as(t, http.MethodPost, "/api/fleets/F9/activate", "")
	eq2(t, code, body, http.StatusNotFound, notFound("Fleet"))
	code, body = e.as(t, http.MethodPost, "/api/fleets/x1/activate", "")
	eq2(t, code, body, http.StatusBadRequest, validation(": Fleet tidak valid"))
	// F6 shares the front GF-LZ-01 with the active F1
	exec(t, e.pool, `INSERT INTO fleet (id, name, load_geofence_id, material_code, is_active, calibration) VALUES ('F6', 'Fleet 6', 'GF-LZ-01', 'OB', false, '{}')`)
	code, body = e.as(t, http.MethodPost, "/api/fleets/F6/activate", "")
	eq2(t, code, body, http.StatusConflict, errBody("FLEET_FRONT_IN_USE", "Loading 01 sedang dipakai Fleet EX-01 yang aktif. Nonaktifkan Fleet EX-01 dulu."))
	e.lines(t)
}

// Two dispatchers at once: the partial unique index of the database refuses the second, like the check does.
func TestIsUniqueViolation(t *testing.T) {
	e := newCtlEnv(t)
	_, err := e.pool.Exec(t.Context(), `INSERT INTO test_account (id, full_name, role, password_hash) VALUES ('safety', 'x', 'safety', 'x')`)
	if err == nil {
		t.Fatal("duplicate accepted")
	}
	if !IsUniqueViolation(err) || !IsUniqueViolation(err, "app_user_pkey") || IsUniqueViolation(err, "other_idx") {
		t.Errorf("IsUniqueViolation(%v)", err)
	}
	if IsUniqueViolation(nil) || IsUniqueViolation(fmt.Errorf("x")) {
		t.Error("non-violation accepted")
	}
}

// ---- preview ----

func TestPreview(t *testing.T) {
	e := newCtlEnv(t)
	assign(t, e.pool, "DT-103", ptr("F1"), at("00:30"))
	exec(t, e.pool, `INSERT INTO model_payload (model_id, material_code, payload) VALUES ('HD465-7R', 'OB', 30)`)
	exec(t, e.pool, `UPDATE fleet SET calibration = '{"load_min": 2.8, "cycle_time_min_no_queue": 18.7}' WHERE id = 'F1'`)
	exec(t, e.pool, `UPDATE fleet SET calibration = '{"load_min": 4, "cycle_time_min_no_queue": 23.4}', is_active = true WHERE id = 'F5'`)
	fig := func(trucks float64, load, cycle float64) string {
		f := mining.Figures(mining.FleetLoadParams{Trucks: trucks, LoadMin: load, CycleMinNoQueue: cycle, Payload: 30})
		b, err := jsjson.Marshal(figuresDTO(f))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	want := `{"data":{"unitId":"DT-103",` +
		`"from":{"fleetId":"F1","before":` + fig(1, 2.8, 18.7) + `,"after":` + fig(0, 2.8, 18.7) + `},` +
		`"to":{"fleetId":"F5","before":` + fig(0, 4, 23.4) + `,"after":` + fig(1, 4, 23.4) + `}}}`
	code, body := e.as(t, http.MethodGet, "/api/dispatch/preview?unit=DT-103&fleet=F5", "")
	eq2(t, code, body, http.StatusOK, want)
	// no destination: the truck only leaves its fleet; a truck without a fleet has no `from`
	code, body = e.as(t, http.MethodGet, "/api/dispatch/preview?unit=DT-305&fleet=", "")
	eq2(t, code, body, http.StatusOK, `{"data":{"unitId":"DT-305","from":null,"to":null}}`)
	// a fleet without calibration numbers: NaN figures are null (JSON.stringify), but 0 trucks short-circuit mf, prod and hang to 0
	exec(t, e.pool, `UPDATE fleet SET calibration = '{}' WHERE id = 'F5'`)
	code, body = e.as(t, http.MethodGet, "/api/dispatch/preview?unit=DT-305&fleet=F5", "")
	eq2(t, code, body, http.StatusOK, `{"data":{"unitId":"DT-305","from":null,"to":{"fleetId":"F5",`+
		`"before":{"mf":0,"prodPerHour":0,"queueMin":null,"hangMin":0},`+
		`"after":{"mf":null,"prodPerHour":null,"queueMin":null,"hangMin":null}}}}`)
}

func TestPreviewInput(t *testing.T) {
	e := newCtlEnv(t)
	for _, c := range []struct {
		path, want string
		status     int
	}{
		{"/api/dispatch/preview", validation(": Input tidak valid: diharapkan string, diterima null"), 400},
		{"/api/dispatch/preview?unit=x", validation(": Kode unit tidak valid"), 400},
		{"/api/dispatch/preview?unit=DT-305&fleet=X", validation(": Fleet tidak valid"), 400},
		{"/api/dispatch/preview?unit=DT-999", errBody("NOT_FOUND", "Truk DT-999 tidak ditemukan. Muat ulang halaman lalu coba lagi."), 404},
	} {
		code, body := e.as(t, http.MethodGet, c.path, "")
		if code != c.status || body != c.want {
			t.Errorf("%s: got %d %s\nwant %d %s", c.path, code, body, c.status, c.want)
		}
	}
}

// ---- access ----

// No session is 401, a role without `dispatch` is 403, both before the input is read (a bad body, a bad id and a missing
// query give no 400); only the fleet action checks its action name first.
func TestAccessDispatch(t *testing.T) {
	e := newCtlEnv(t)
	for _, r := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/dispatch/board", ""},
		{http.MethodGet, "/api/dispatch/orders", ""},
		{http.MethodPost, "/api/dispatch/orders", `{}`},
		{http.MethodGet, "/api/dispatch/preview", ""},
		{http.MethodPost, "/api/dispatch/suggestions/abc/approve", ""},
		{http.MethodPost, "/api/dispatch/suggestions/1/foo", ""},
		{http.MethodPost, "/api/fleets/x1/activate", `nope`},
	} {
		code, body := e.do(t, ctlCall{method: r.method, path: r.path, body: r.body})
		if code != http.StatusUnauthorized || body != errBody("UNAUTHORIZED", "Sesi berakhir. Silakan masuk lagi.") {
			t.Errorf("%s %s without a session: %d %s", r.method, r.path, code, body)
		}
		code, body = e.do(t, ctlCall{method: r.method, path: r.path, body: r.body, token: e.safety})
		if code != http.StatusForbidden || body != errBody("FORBIDDEN", "Akun ini tidak punya akses ke fitur tersebut. Minta admin menambah akses.") {
			t.Errorf("%s %s as safety: %d %s", r.method, r.path, code, body)
		}
	}
	e.lines(t)
}
