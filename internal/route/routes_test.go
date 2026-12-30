package route_test

// Tests of the custom route editor (Task 16) through the real handler stack with a real Postgres and Redis. The road
// network is four nodes in a row (N1 to N4 over E1, E2, E3 with 40, 20 and 5 km/h) and one node nobody reaches (N9). A
// recorder keeps the XADD and PUBLISH lines in send order, so the publishes are asserted like the parity harness will.

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/dispatch"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/config"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/road"
	"github.com/perspective-team/fms-be/internal/route"
	"github.com/perspective-team/fms-be/internal/sitestate"
	"github.com/perspective-team/fms-be/internal/unitops/redisrec"
)

const (
	simNow   = "2030-03-02T02:00:00.000Z"
	liveList = `[{"id":"DT-103","st":"breakdown"},{"id":"DT-305","st":"standby"},{"id":"DT-306","st":"standby"},{"id":"EX-01","st":"operating"}]`
	siteMsg  = `PUBLISH ui:events {"type":"site_changed","data":{"kind":"route","id":"%s"}}`

	msgNoRoad    = "Tidak ada jalan yang menghubungkan titik-titik ini. Ganti waypoint atau tujuan."
	msgRouteGone = "Rute tidak ditemukan. Muat ulang halaman lalu coba lagi."
	msgSession   = "Sesi berakhir. Silakan masuk lagi."
	msgForbidden = "Akun ini tidak punya akses ke fitur tersebut. Minta admin menambah akses."
)

type env struct {
	pool       *pgxpool.Pool
	rdb        *redis.Client
	rec        *redisrec.Recorder
	roads      *road.GraphCache
	svc        *route.Service
	h          http.Handler
	dispatcher string // bearer tokens: a role with site_editor and dispatch, and one with neither
	safety     string
}

func exec(t *testing.T, pool *pgxpool.Pool, q string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), q, args...); err != nil {
		t.Fatalf("%v\n%s", err, q)
	}
}

func count(t *testing.T, pool *pgxpool.Pool, q string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(t.Context(), q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// newEnv is a migrated database with trucks DT-103, DT-305, DT-306 and DT-104, the loader EX-01 and fleet F1 (active;
// DT-103 and DT-305 are in it, DT-104 left it), the users dispatcher and safety, the road network, a pinned sim clock
// and a live snapshot (DT-103 is in breakdown).
func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{pool: migratetest.Migrated(t), rdb: testenv.Redis(t)}
	ctx := context.WithoutCancel(t.Context())
	for _, q := range []string{
		`INSERT INTO equipment_model (id, class, brand, model, icon) VALUES ('HD465-7R', 'dump_truck', 'K', 'HD', 'i'),
		   ('PC1250-8', 'excavator', 'K', 'PC', 'i')`,
		`INSERT INTO unit (id, model_id, class, role) VALUES ('DT-103', 'HD465-7R', 'dump_truck', NULL),
		   ('DT-104', 'HD465-7R', 'dump_truck', NULL), ('DT-305', 'HD465-7R', 'dump_truck', NULL),
		   ('DT-306', 'HD465-7R', 'dump_truck', NULL), ('EX-01', 'PC1250-8', 'excavator', 'loader')`,
		`INSERT INTO material (code, name, unit, kind) VALUES ('OB', 'Overburden', 'BCM', 'waste') ON CONFLICT DO NOTHING`,
		`INSERT INTO test_account (id, full_name, role, password_hash) VALUES
		   ('dispatcher', 'Dina Dispatcher', 'dispatcher', 'x'), ('safety', 'Dewi', 'safety', 'x')`,
		`INSERT INTO geofence (id, name, type, geom) VALUES ('GF-LZ-01', 'Front 1', 'loading',
		   ST_Multi(ST_GeomFromText('POLYGON((116.85 -0.62, 116.851 -0.62, 116.851 -0.621, 116.85 -0.621, 116.85 -0.62))', 4326)))`,
		`INSERT INTO fleet (id, name, loader_unit_id, material_code, load_geofence_id, is_active, calibration)
		   VALUES ('F1', 'Fleet EX-01', 'EX-01', 'OB', 'GF-LZ-01', true, '{}')`,
		`INSERT INTO fleet_assignment (unit_id, fleet_id, started_at) VALUES
		   ('DT-103', 'F1', '2030-03-02T00:30:00Z'), ('DT-305', 'F1', '2030-03-02T00:30:00Z')`,
		`INSERT INTO fleet_assignment (unit_id, fleet_id, started_at, ended_at) VALUES
		   ('DT-104', 'F1', '2030-03-01T00:30:00Z', '2030-03-01T12:00:00Z')`,
		`INSERT INTO road_node (id, kind, name, geom) VALUES
		   ('N1', 'junction', 'N1', ST_SetSRID(ST_MakePoint(116.85, -0.62), 4326)),
		   ('N2', 'junction', 'N2', ST_SetSRID(ST_MakePoint(116.85, -0.61), 4326)),
		   ('N3', 'junction', 'N3', ST_SetSRID(ST_MakePoint(116.85, -0.60), 4326)),
		   ('N4', 'junction', 'N4', ST_SetSRID(ST_MakePoint(116.85, -0.59), 4326)),
		   ('N9', 'junction', 'N9', ST_SetSRID(ST_MakePoint(116.86, -0.62), 4326))`,
		`INSERT INTO road_segment (id, road_code, road_name, from_node, to_node, kind, length_m, speed_limit_kmh, source, is_active, geom) VALUES
		   ('E1', 'HR-01', 'Hauling', 'N1', 'N2', 'haul', 1111.9, 40, 'site', true, ST_GeomFromText('LINESTRING(116.85 -0.62, 116.85 -0.61)', 4326)),
		   ('E2', 'HR-01', 'Hauling', 'N2', 'N3', 'haul', 1111.9, 20, 'site', true, ST_GeomFromText('LINESTRING(116.85 -0.61, 116.85 -0.60)', 4326)),
		   ('E3', 'HR-01', 'Hauling', 'N3', 'N4', 'haul', 1111.9, 5, 'site', true, ST_GeomFromText('LINESTRING(116.85 -0.60, 116.85 -0.59)', 4326))`,
	} {
		exec(t, e.pool, q)
	}
	clear := func() { e.rdb.Del(ctx, realtime.StreamOps, realtime.KeySimClock, realtime.KeyLiveSnapshot) }
	clear()
	e.rdb.HSet(ctx, realtime.KeySimClock, "simTime", simNow)
	e.rdb.Set(ctx, realtime.KeyLiveSnapshot, liveList, 0)
	t.Cleanup(clear)
	e.rec = redisrec.Attach(e.rdb)
	e.roads = road.NewGraphCache(e.pool)
	disp := dispatch.NewAPIService(e.pool, e.rdb, func(context.Context, string) (*int64, error) { return nil, nil }).WithRoads(e.roads)
	e.svc = route.NewService(e.pool, e.rdb, e.roads, disp.FollowRoute())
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
	route.RegisterRoutes(api, route.NewHandler(e.svc), store)
	e.h = httpx.Wrap(mux)
	return e
}

type call struct{ method, path, body, token, lang string }

func (e *env) do(t *testing.T, c call) (int, string) {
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
func (e *env) as(t *testing.T, method, path, body string) (int, string) {
	t.Helper()
	return e.do(t, call{method: method, path: path, body: body, token: e.dispatcher})
}

func (e *env) lines(t *testing.T, want ...string) {
	t.Helper()
	if got := e.rec.Lines(); !slices.Equal(got, want) {
		t.Errorf("published\n got  %q\n want %q", got, want)
	}
}

func eq(t *testing.T, code int, body string, wantCode int, want string) {
	t.Helper()
	if code != wantCode || body != want {
		t.Errorf("got %d %s\nwant %d %s", code, body, wantCode, want)
	}
}

// errBody is the error contract with msg as JSON.stringify writes it.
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

func num(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

// plan is what the old compute() made of the stops N1 to N4: the route over E1, E2 and E3, its length rounded to metres
// and the trip estimate (every segment at 70% of its limit, at least 5 km/h), taken from the graph itself.
func plan(t *testing.T, e *env, stops ...string) (lengthM, etaMin float64) {
	t.Helper()
	g, err := e.roads.Get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	p, ok := g.RouteVia(stops)
	if !ok {
		t.Fatalf("no route over %v", stops)
	}
	secs := 0.0
	for i, s := range p.Segs {
		secs += (p.Cum[i+1] - p.Cum[i]) / (math.Max(5, s.SpeedLimitKmh*0.7) / 3.6)
	}
	return math.Round(p.LengthM), math.Round(secs/60*10) / 10
}

// previewData is the `data` object of a preview of N1 to N4.
func previewData(t *testing.T, e *env) string {
	t.Helper()
	length, eta := plan(t, e, "N1", "N4")
	return `{"edges":[{"edge":"E1","dir":"forward"},{"edge":"E2","dir":"forward"},{"edge":"E3","dir":"forward"}],` +
		`"nodeIds":["N1","N2","N3","N4"],"lengthM":` + num(length) + `,"etaMin":` + num(eta) + `,` +
		`"geometry":{"type":"LineString","coordinates":[[116.85,-0.62],[116.85,-0.61],[116.85,-0.6],[116.85,-0.59]]}}`
}

// ---- preview ----

// The route, its length, the trip estimate and the line; a waypoint adds a leg (also back over the same edge).
func TestRoutePreview(t *testing.T) {
	e := newEnv(t)
	code, body := e.as(t, http.MethodPost, "/api/site/routes/preview", `{"from":"N1","to":"N4"}`)
	eq(t, code, body, http.StatusOK, `{"data":`+previewData(t, e)+`}`)
	code, body = e.as(t, http.MethodPost, "/api/site/routes/preview", `{"from":"N1","to":"N1","via":["N2"]}`)
	length, eta := plan(t, e, "N1", "N2", "N1")
	eq(t, code, body, http.StatusOK, `{"data":{"edges":[{"edge":"E1","dir":"forward"},{"edge":"E1","dir":"reverse"}],`+
		`"nodeIds":["N1","N2","N1"],"lengthM":`+num(length)+`,"etaMin":`+num(eta)+`,`+
		`"geometry":{"type":"LineString","coordinates":[[116.85,-0.62],[116.85,-0.61],[116.85,-0.62]]}}}`)
	e.lines(t)
	if n := count(t, e.pool, `SELECT count(*)::int FROM route`); n != 0 {
		t.Errorf("preview saved %d routes", n)
	}
}

// 422 NO_ROUTE for points that are not connected, 400 for a point that is not on the network (the first one of from,
// via, to), in both languages. Nothing is saved or published.
func TestRoutePreviewNoRoute(t *testing.T) {
	e := newEnv(t)
	const path = "/api/site/routes/preview"
	code, body := e.as(t, http.MethodPost, path, `{"from":"N1","to":"N9"}`)
	eq(t, code, body, http.StatusUnprocessableEntity, errBody("NO_ROUTE", msgNoRoad))
	code, body = e.as(t, http.MethodPost, path, `{"from":"N1","to":"N4","via":["N9"]}`)
	eq(t, code, body, http.StatusUnprocessableEntity, errBody("NO_ROUTE", msgNoRoad))
	code, body = e.do(t, call{method: http.MethodPost, path: path, token: e.dispatcher, lang: "en", body: `{"from":"N1","to":"N9"}`})
	eq(t, code, body, http.StatusUnprocessableEntity, errBody("NO_ROUTE", "No road connects these points. Change the waypoint or destination."))
	code, body = e.as(t, http.MethodPost, path, `{"from":"N1","to":"N7","via":["N8"]}`)
	eq(t, code, body, http.StatusBadRequest, errBody("BAD_REQUEST", "Titik N8 tidak ada di jaringan jalan. Pilih titik di peta."))
	code, body = e.as(t, http.MethodPost, path, `{"from":"N5","to":"N7"}`)
	eq(t, code, body, http.StatusBadRequest, errBody("BAD_REQUEST", "Titik N5 tidak ada di jaringan jalan. Pilih titik di peta."))
	code, body = e.do(t, call{method: http.MethodPost, path: path, token: e.dispatcher, lang: "en", body: `{"from":"N1","to":"N7"}`})
	eq(t, code, body, http.StatusBadRequest, errBody("BAD_REQUEST", "Point N7 is not on the road network. Select a point on the map."))
	// the same start and end need a waypoint (a body issue, before the graph is read)
	code, body = e.as(t, http.MethodPost, path, `{"from":"N1","to":"N1"}`)
	eq(t, code, body, http.StatusBadRequest, validation(" (to): Asal dan tujuan sama. Pilih tujuan lain atau tambah waypoint"))
	code, body = e.as(t, http.MethodPost, path, `nope`)
	eq(t, code, body, http.StatusBadRequest, errBody("BAD_REQUEST", "Body permintaan bukan JSON yang valid."))
	code, body = e.as(t, http.MethodPost, path, ``)
	eq(t, code, body, http.StatusBadRequest, errBody("BAD_REQUEST", "Body permintaan bukan JSON yang valid."))
	e.lines(t)
}

// ---- create ----

// create saves the route with the next R-C number, an audit row and one site_changed; the answer is the preview with
// the id first. The number is the highest R-C number plus one (gaps and other ids do not count), also when saves race.
func TestRouteCreate(t *testing.T) {
	e := newEnv(t)
	code, body := e.as(t, http.MethodPost, "/api/site/routes", `{"name":"  Rute uji ","stops":{"from":"N1","to":"N4"}}`)
	eq(t, code, body, http.StatusCreated, `{"data":{"id":"R-C-01",`+strings.TrimPrefix(previewData(t, e), "{")+`}`)
	e.lines(t, fmt.Sprintf(siteMsg, "R-C-01"))
	checkSavedRoute(t, e)

	// waypoints are saved as `{ nodeId }`, the next number is 2
	e.rec.Reset()
	code, body = e.as(t, http.MethodPost, "/api/site/routes", `{"name":"Lewat N2","stops":{"from":"N1","to":"N3","via":["N2"]}}`)
	if code != http.StatusCreated || !strings.HasPrefix(body, `{"data":{"id":"R-C-02",`) {
		t.Fatalf("second create %d %s", code, body)
	}
	var waypoints string
	if err := e.pool.QueryRow(t.Context(), `SELECT waypoints::text FROM route WHERE id = 'R-C-02'`).Scan(&waypoints); err != nil || waypoints != `[{"nodeId": "N2"}]` {
		t.Errorf("waypoints %s %v", waypoints, err)
	}
	e.lines(t, fmt.Sprintf(siteMsg, "R-C-02"))

	// the highest R-C number plus one, other ids are ignored
	exec(t, e.pool, `INSERT INTO route (id, name, kind) VALUES ('R-C-07', 'Tujuh', 'custom'), ('R-C-X1', 'Bukan nomor', 'custom'),
		('R-F1-HAUL', 'Bawaan', 'haul')`)
	code, body = e.as(t, http.MethodPost, "/api/site/routes", `{"name":"Delapan","stops":{"from":"N2","to":"N3"}}`)
	if code != http.StatusCreated || !strings.HasPrefix(body, `{"data":{"id":"R-C-08",`) {
		t.Errorf("after the gap %d %s", code, body)
	}
}

// A route that is refused (no road, a bad name, a point that does not exist) writes and publishes nothing.
func TestRouteCreateRefused(t *testing.T) {
	e := newEnv(t)
	code, body := e.as(t, http.MethodPost, "/api/site/routes", `{"name":"Putus","stops":{"from":"N1","to":"N9"}}`)
	eq(t, code, body, http.StatusUnprocessableEntity, errBody("NO_ROUTE", msgNoRoad))
	code, body = e.as(t, http.MethodPost, "/api/site/routes", `{"name":"ab","stops":{"from":"N1","to":"N2"}}`)
	eq(t, code, body, http.StatusBadRequest, validation(" (name): Nama minimal 3 huruf"))
	code, body = e.as(t, http.MethodPost, "/api/site/routes", `{"name":"Titik hilang","stops":{"from":"N1","to":"N5"}}`)
	eq(t, code, body, http.StatusBadRequest, errBody("BAD_REQUEST", "Titik N5 tidak ada di jaringan jalan. Pilih titik di peta."))
	if n := count(t, e.pool, `SELECT count(*)::int FROM route`); n != 0 {
		t.Errorf("%d routes saved", n)
	}
	if n := count(t, e.pool, `SELECT count(*)::int FROM audit_log WHERE entity = 'route'`); n != 0 {
		t.Errorf("%d audit rows", n)
	}
	e.lines(t)
}

// checkSavedRoute is the row and the audit row of the first route of TestRouteCreate.
func checkSavedRoute(t *testing.T, e *env) {
	t.Helper()
	length, _ := plan(t, e, "N1", "N4")
	var kind, from, to, edges, waypoints, by string
	var nodeIDs []string
	var lengthM float64
	var points int
	err := e.pool.QueryRow(t.Context(), `SELECT kind, from_node, to_node, node_ids, edges::text, waypoints::text, length_m::float8,
		ST_NPoints(geom), created_by FROM route WHERE id = 'R-C-01'`).Scan(&kind, &from, &to, &nodeIDs, &edges, &waypoints, &lengthM, &points, &by)
	if err != nil {
		t.Fatal(err)
	}
	if kind != "custom" || from != "N1" || to != "N4" || by != "dispatcher" || lengthM != length || points != 4 ||
		!slices.Equal(nodeIDs, []string{"N1", "N2", "N3", "N4"}) || waypoints != "[]" ||
		edges != `[{"dir": "forward", "edge": "E1"}, {"dir": "forward", "edge": "E2"}, {"dir": "forward", "edge": "E3"}]` {
		t.Errorf("row %s %s %s %v %s %s %v %d %s", kind, from, to, nodeIDs, edges, waypoints, lengthM, points, by)
	}
	if n := count(t, e.pool, `SELECT count(*)::int FROM audit_log WHERE actor = 'dispatcher' AND action = 'route_create' AND entity = 'route'
		AND entity_id = 'R-C-01' AND data = '{"name":"Rute uji","from":"N1","to":"N4","via":[]}'::jsonb`); n != 1 {
		t.Errorf("audit rows %d", n)
	}
}

// Saves at the same moment get different numbers (the advisory lock of nextId).
func TestRouteCreateRace(t *testing.T) {
	e := newEnv(t)
	const saves = 6
	var wg sync.WaitGroup
	ids := make([]string, saves)
	codes := make([]int, saves)
	for i := range saves {
		wg.Go(func() {
			code, body := e.as(t, http.MethodPost, "/api/site/routes", fmt.Sprintf(`{"name":"Rute %d","stops":{"from":"N1","to":"N2"}}`, i))
			codes[i] = code
			if _, rest, ok := strings.Cut(body, `"id":"`); ok {
				ids[i], _, _ = strings.Cut(rest, `"`)
			}
		})
	}
	wg.Wait()
	slices.Sort(ids)
	want := []string{"R-C-01", "R-C-02", "R-C-03", "R-C-04", "R-C-05", "R-C-06"}
	if !slices.Equal(ids, want) || slices.ContainsFunc(codes, func(c int) bool { return c != http.StatusCreated }) {
		t.Errorf("ids %v codes %v", ids, codes)
	}
}

// ---- list ----

// Custom routes first, newest first, then the others; the key order of the old query, jsonb key order inside, the line as
// GeoJSON (null without one) and `used` for a route a fleet or an order points at.
func TestRouteList(t *testing.T) {
	e := newEnv(t)
	exec(t, e.pool, `INSERT INTO route (id, name, kind, fleet_id, from_node, to_node, node_ids, edges, waypoints, length_m, geom, created_at) VALUES
	  ('R-F1-HAUL', 'Haul F1', 'haul', 'F1', 'N1', 'N2', '{N1,N2}', '[{"edge":"E1","dir":"forward"}]', '[]', NULL, NULL, '2030-03-01T01:00:00Z'),
	  ('R-C-01', 'Lama', 'custom', NULL, 'N1', 'N2', '{N1,N2}', '[{"edge":"E1","dir":"forward"}]', '[]', 1111.9,
	     ST_GeomFromText('LINESTRING(116.85 -0.62, 116.85 -0.61)', 4326), '2030-03-02T01:00:00Z'),
	  ('R-C-02', 'Baru', 'custom', NULL, 'N1', 'N3', '{N1,N2,N3}', '[{"edge":"E1","dir":"forward"},{"edge":"E2","dir":"forward"}]',
	     '[{"nodeId":"N2"}]', 2223.8, ST_GeomFromText('LINESTRING(116.85 -0.62, 116.85 -0.61, 116.85 -0.6)', 4326), '2030-03-03T01:00:00.123Z')`)
	exec(t, e.pool, `UPDATE fleet SET haul_route_id = 'R-F1-HAUL' WHERE id = 'F1'`)
	exec(t, e.pool, `INSERT INTO dispatch_order (unit_id, kind, status, route_id, created_by) VALUES ('DT-305', 'follow_route', 'completed', 'R-C-01', 'dispatcher')`)

	code, body := e.as(t, http.MethodGet, "/api/site/routes", "")
	eq(t, code, body, http.StatusOK, `{"data":[`+
		`{"id":"R-C-02","name":"Baru","kind":"custom","fleetId":null,"fromNode":"N1","toNode":"N3","nodeIds":["N1","N2","N3"],`+
		`"edges":[{"dir":"forward","edge":"E1"},{"dir":"forward","edge":"E2"}],"waypoints":[{"nodeId":"N2"}],"lengthM":2223.8,`+
		`"geometry":{"type":"LineString","coordinates":[[116.85,-0.62],[116.85,-0.61],[116.85,-0.6]]},`+
		`"createdAt":"2030-03-03T01:00:00.123Z","used":false},`+
		`{"id":"R-C-01","name":"Lama","kind":"custom","fleetId":null,"fromNode":"N1","toNode":"N2","nodeIds":["N1","N2"],`+
		`"edges":[{"dir":"forward","edge":"E1"}],"waypoints":[],"lengthM":1111.9,`+
		`"geometry":{"type":"LineString","coordinates":[[116.85,-0.62],[116.85,-0.61]]},"createdAt":"2030-03-02T01:00:00.000Z","used":true},`+
		`{"id":"R-F1-HAUL","name":"Haul F1","kind":"haul","fleetId":"F1","fromNode":"N1","toNode":"N2","nodeIds":["N1","N2"],`+
		`"edges":[{"dir":"forward","edge":"E1"}],"waypoints":[],"lengthM":null,"geometry":null,`+
		`"createdAt":"2030-03-01T01:00:00.000Z","used":true}]}`)

	exec(t, e.pool, `UPDATE fleet SET haul_route_id = NULL`)
	exec(t, e.pool, `DELETE FROM dispatch_order`)
	exec(t, e.pool, `DELETE FROM route`)
	code, body = e.as(t, http.MethodGet, "/api/site/routes", "")
	eq(t, code, body, http.StatusOK, `{"data":[]}`)
}

// ---- delete ----

// Only a custom route nobody used is deleted (404, 409 built-in, 409 used by an order or by a fleet); a delete writes an
// audit row and tells the browsers, a refusal does neither.
func TestRouteDelete(t *testing.T) {
	e := newEnv(t)
	exec(t, e.pool, `INSERT INTO route (id, name, kind, from_node, to_node) VALUES ('R-C-01', 'Bebas', 'custom', 'N1', 'N2'),
	  ('R-C-02', 'Pernah dikirim', 'custom', 'N1', 'N2'), ('R-C-03', 'Dipakai fleet', 'custom', 'N1', 'N2'),
	  ('R-C-04', 'Dipakai fleet balik', 'custom', 'N1', 'N2'), ('R-F1-HAUL', 'Bawaan', 'haul', 'N1', 'N2')`)
	exec(t, e.pool, `INSERT INTO dispatch_order (unit_id, kind, status, route_id, created_by) VALUES ('DT-305', 'follow_route', 'sent', 'R-C-02', 'dispatcher')`)
	exec(t, e.pool, `UPDATE fleet SET haul_route_id = 'R-C-03', return_route_id = 'R-C-04' WHERE id = 'F1'`)

	const used = "Rute ini sudah pernah dikirim ke unit, jadi disimpan sebagai riwayat."
	for _, c := range []struct {
		id, lang string
		status   int
		want     string
	}{
		{"R-C-02", "", http.StatusConflict, errBody("CONFLICT", used)},
		{"R-C-03", "", http.StatusConflict, errBody("CONFLICT", used)},
		{"R-C-04", "", http.StatusConflict, errBody("CONFLICT", used)},
		{"R-F1-HAUL", "", http.StatusConflict, errBody("CONFLICT", "Rute bawaan fleet tidak bisa dihapus.")},
		{"R-F1-HAUL", "en", http.StatusConflict, errBody("CONFLICT", "Built-in fleet routes cannot be deleted.")},
		{"R-C-99", "", http.StatusNotFound, errBody("NOT_FOUND", msgRouteGone)},
		{"R-C-99", "en", http.StatusNotFound, errBody("NOT_FOUND", "Routes not found. Reload the page, then try again.")},
		{"r1", "", http.StatusBadRequest, validation(": ID rute tidak valid")},
		{"r1", "en", http.StatusBadRequest, errBody("VALIDATION", "The submitted data is not valid: Invalid route ID.")},
	} {
		code, body := e.do(t, call{method: http.MethodDelete, path: "/api/site/routes/" + c.id, token: e.dispatcher, lang: c.lang})
		eq(t, code, body, c.status, c.want)
	}
	e.lines(t)
	if n := count(t, e.pool, `SELECT count(*)::int FROM route`); n != 5 {
		t.Errorf("%d routes left after the refusals", n)
	}
	if n := count(t, e.pool, `SELECT count(*)::int FROM audit_log WHERE entity = 'route'`); n != 0 {
		t.Errorf("%d audit rows after the refusals", n)
	}

	code, body := e.as(t, http.MethodDelete, "/api/site/routes/R-C-01", "")
	eq(t, code, body, http.StatusOK, `{"data":{"id":"R-C-01"}}`)
	e.lines(t, fmt.Sprintf(siteMsg, "R-C-01"))
	if n := count(t, e.pool, `SELECT count(*)::int FROM route WHERE id = 'R-C-01'`); n != 0 {
		t.Error("route not deleted")
	}
	if n := count(t, e.pool, `SELECT count(*)::int FROM audit_log WHERE actor = 'dispatcher' AND action = 'route_delete' AND entity = 'route'
		AND entity_id = 'R-C-01' AND data = '{}'::jsonb`); n != 1 {
		t.Errorf("audit rows %d", n)
	}
}

// ---- send ----

func sendFixture(t *testing.T, e *env) {
	t.Helper()
	exec(t, e.pool, `INSERT INTO route (id, name, kind, from_node, to_node, node_ids, edges) VALUES
	  ('R-C-01', 'Rute uji', 'custom', 'N1', 'N2', '{N1,N2}', '[{"edge":"E1","dir":"forward"}]'),
	  ('R-C-02', 'Tanpa ruas', 'custom', 'N1', 'N2', '{}', '[]'),
	  ('R-C-03', 'Tanpa ujung', 'custom', NULL, NULL, '{}', '[{"edge":"E1","dir":"forward"}]')`)
}

// A route goes to the listed units and the trucks now in the fleet, each once, as follow_route orders (one transaction
// and four publishes each). A unit that cannot take the order is skipped with the reason.
func TestRouteSendCreatesOrder(t *testing.T) {
	e := newEnv(t)
	sendFixture(t, e)
	code, body := e.as(t, http.MethodPost, "/api/site/routes/R-C-01/send",
		`{"unitIds":["DT-306","DT-103","DT-999","DT-306"],"fleetId":"F1","note":"  Ikuti rute "}`)
	eq(t, code, body, http.StatusOK, `{"data":{"sent":["DT-306","DT-305"],"skipped":[`+
		`{"unitId":"DT-103","reason":"DT-103 sedang breakdown. Selesaikan perbaikan dulu."},`+
		`{"unitId":"DT-999","reason":"Unit DT-999 tidak ditemukan. Muat ulang halaman lalu coba lagi."}]}}`)
	rows, err := e.pool.Query(t.Context(), `SELECT unit_id, kind, route_id, note, status, created_by,
		target::text FROM dispatch_order ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var unit, kind, routeID, note, status, by, target string
		if err := rows.Scan(&unit, &kind, &routeID, &note, &status, &by, &target); err != nil {
			t.Fatal(err)
		}
		got = append(got, strings.Join([]string{unit, kind, routeID, note, status, by, target}, "|"))
	}
	want := []string{
		`DT-306|follow_route|R-C-01|Ikuti rute|sent|dispatcher|{"label": "Rute uji", "nodeId": "N2", "routeId": "R-C-01"}`,
		`DT-305|follow_route|R-C-01|Ikuti rute|sent|dispatcher|{"label": "Rute uji", "nodeId": "N2", "routeId": "R-C-01"}`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("orders\n got  %q\n want %q", got, want)
	}
	// per sent unit: evt:ops, the board, the unit's tablet and the simulator, with the route's start node and edges
	lines := e.rec.Lines()
	if len(lines) != 8 {
		t.Fatalf("%d publishes: %q", len(lines), lines)
	}
	for i, unit := range []string{"DT-306", "DT-305"} {
		l := lines[i*4 : i*4+4]
		if !strings.HasPrefix(l[0], "XADD evt:ops ") || !strings.Contains(l[0], `"type":"order_created","unitId":"`+unit+`"`) ||
			!strings.HasPrefix(l[1], "PUBLISH ui:events ") || !strings.HasPrefix(l[2], "PUBLISH ui:unit:"+unit+" ") ||
			!strings.HasPrefix(l[3], "PUBLISH cmd:sim ") ||
			!strings.Contains(l[3], `"unitId":"`+unit+`","kind":"follow_route"`) ||
			!strings.Contains(l[3], `"nodeId":"N2"`) || !strings.Contains(l[3], `"fromNode":"N1","edges":[{"edge":"E1","dir":"forward"}]`) {
			t.Errorf("unit %s publishes %q", unit, l)
		}
	}
}

// The refusals before any order: the route must exist with a start, an end and edges (404), and there must be a truck to
// send to (400, also for a fleet that does not exist).
func TestRouteSendRefused(t *testing.T) {
	e := newEnv(t)
	sendFixture(t, e)
	for _, id := range []string{"R-X-99", "R-C-02", "R-C-03"} {
		code, body := e.as(t, http.MethodPost, "/api/site/routes/"+id+"/send", `{"unitIds":["DT-306"]}`)
		eq(t, code, body, http.StatusNotFound, errBody("NOT_FOUND", msgRouteGone))
	}
	noTrucks := errBody("BAD_REQUEST", "Fleet ini belum punya truk. Pilih unit lain.")
	code, body := e.as(t, http.MethodPost, "/api/site/routes/R-C-01/send", `{"fleetId":"F9"}`)
	eq(t, code, body, http.StatusBadRequest, noTrucks)
	exec(t, e.pool, `UPDATE fleet_assignment SET ended_at = '2030-03-02T01:00:00Z' WHERE ended_at IS NULL`)
	code, body = e.as(t, http.MethodPost, "/api/site/routes/R-C-01/send", `{"fleetId":"F1"}`)
	eq(t, code, body, http.StatusBadRequest, noTrucks)
	code, body = e.do(t, call{method: http.MethodPost, path: "/api/site/routes/R-C-01/send", token: e.dispatcher, lang: "en", body: `{"fleetId":"F1"}`})
	eq(t, code, body, http.StatusBadRequest, errBody("BAD_REQUEST", "This fleet has no trucks yet. Select another unit."))
	// the id of the URL is checked before the body
	code, body = e.as(t, http.MethodPost, "/api/site/routes/x/send", `nope`)
	eq(t, code, body, http.StatusBadRequest, validation(": ID rute tidak valid"))
	code, body = e.as(t, http.MethodPost, "/api/site/routes/R-C-01/send", `{}`)
	eq(t, code, body, http.StatusBadRequest, validation(" (unitIds): Pilih unit atau fleet tujuan"))
	e.lines(t)
	if n := count(t, e.pool, `SELECT count(*)::int FROM dispatch_order`); n != 0 {
		t.Errorf("%d orders saved", n)
	}
}

// A route over a road that was switched off is refused for every unit with ROUTE_ROAD_INACTIVE's text, as a skip: the send
// itself answers 200 and no order is saved.
func TestRouteRoadInactive(t *testing.T) {
	e := newEnv(t)
	sendFixture(t, e)
	exec(t, e.pool, `UPDATE road_segment SET is_active = false WHERE id = 'E1'`)
	e.roads.Reset()
	code, body := e.as(t, http.MethodPost, "/api/site/routes/R-C-01/send", `{"unitIds":["DT-305","DT-306"]}`)
	msg := "Rute ini melewati ruas nonaktif E1. Aktifkan ruasnya atau buat rute baru."
	eq(t, code, body, http.StatusOK, `{"data":{"sent":[],"skipped":[{"unitId":"DT-305","reason":"`+msg+`"},{"unitId":"DT-306","reason":"`+msg+`"}]}}`)
	e.lines(t)
	if n := count(t, e.pool, `SELECT count(*)::int FROM dispatch_order`); n != 0 {
		t.Errorf("%d orders saved", n)
	}
	// the preview does not use a road that is switched off either
	code, body = e.as(t, http.MethodPost, "/api/site/routes/preview", `{"from":"N1","to":"N2"}`)
	eq(t, code, body, http.StatusUnprocessableEntity, errBody("NO_ROUTE", msgNoRoad))
}

// The send keeps going after a business error but stops at any other (an error that is not an AppError, or a validation
// one, which the old code threw as a ZodError); the orders already given stay.
func TestRouteSendStopsOnOtherError(t *testing.T) {
	e := newEnv(t)
	sendFixture(t, e)
	for name, boom := range map[string]error{
		"plain error": errors.New("boom"),
		"validation":  apperr.New(apperr.CodeValidation, "bukan json", nil),
	} {
		var calls []string
		order := func(_ context.Context, unitID, routeID string, note *string, actor string) error {
			calls = append(calls, fmt.Sprintf("%s %s %v %s", unitID, routeID, note != nil, actor))
			switch unitID {
			case "DT-103":
				return apperr.Conflict("lewati")
			case "DT-305":
				return boom
			}
			return nil
		}
		svc := route.NewService(e.pool, e.rdb, e.roads, order)
		target := route.SendTarget{UnitIDs: []string{"DT-306", "DT-103", "DT-305", "DT-104"}}
		got, err := svc.Send(t.Context(), "R-C-01", target, "dispatcher")
		if !errors.Is(err, boom) || got.Sent != nil {
			t.Errorf("%s: got %+v, %v", name, got, err)
		}
		if want := []string{"DT-306 R-C-01 false dispatcher", "DT-103 R-C-01 false dispatcher", "DT-305 R-C-01 false dispatcher"}; !slices.Equal(calls, want) {
			t.Errorf("%s: calls %q, want %q", name, calls, want)
		}
	}
	// without the failing unit the skip is the business error's text
	order := func(_ context.Context, unitID, _ string, _ *string, _ string) error {
		if unitID == "DT-103" {
			return apperr.Conflict("lewati")
		}
		return nil
	}
	got, err := route.NewService(e.pool, e.rdb, e.roads, order).Send(t.Context(), "R-C-01",
		route.SendTarget{UnitIDs: []string{"DT-306", "DT-103"}}, "dispatcher")
	if err != nil || !slices.Equal(got.Sent, []string{"DT-306"}) || len(got.Skipped) != 1 || got.Skipped[0] != (route.Skipped{UnitID: "DT-103", Reason: "lewati"}) {
		t.Errorf("got %+v, %v", got, err)
	}
}

// ---- access ----

// No session is 401, a role without the key is 403, both before the input is read (a bad body or a bad id gives no
// 400); the list needs a session only.
func TestAccessRoutes(t *testing.T) {
	e := newEnv(t)
	for _, r := range []struct{ method, path, body string }{
		{http.MethodPost, "/api/site/routes/preview", `nope`},
		{http.MethodPost, "/api/site/routes", `{}`},
		{http.MethodDelete, "/api/site/routes/x", ""},
		{http.MethodPost, "/api/site/routes/x/send", `nope`},
	} {
		code, body := e.do(t, call{method: r.method, path: r.path, body: r.body})
		eq(t, code, body, http.StatusUnauthorized, errBody("UNAUTHORIZED", msgSession))
		code, body = e.do(t, call{method: r.method, path: r.path, body: r.body, token: e.safety})
		eq(t, code, body, http.StatusForbidden, errBody("FORBIDDEN", msgForbidden))
	}
	code, body := e.do(t, call{method: http.MethodGet, path: "/api/site/routes"})
	eq(t, code, body, http.StatusUnauthorized, errBody("UNAUTHORIZED", msgSession))
	code, body = e.do(t, call{method: http.MethodGet, path: "/api/site/routes", token: e.safety})
	eq(t, code, body, http.StatusOK, `{"data":[]}`)
	e.lines(t)
}

// The unit and fleet id patterns of the send body are copies of dispatch's (route cannot import it): they must agree.
func TestIDPatterns(t *testing.T) {
	if route.UnitIDPattern != dispatch.UnitIDRe.String() || route.FleetIDPattern != dispatch.FleetIDRe.String() {
		t.Errorf("route %q %q, dispatch %q %q", route.UnitIDPattern, route.FleetIDPattern, dispatch.UnitIDRe, dispatch.FleetIDRe)
	}
}
