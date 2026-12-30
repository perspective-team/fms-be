package trail

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/config"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/sitestate"
)

const (
	wantUnauthorized = `{"error":{"code":"UNAUTHORIZED","message":"Sesi berakhir. Silakan masuk lagi."}}`
	wantForbidden    = `{"error":{"code":"FORBIDDEN","message":"Akun ini tidak punya akses ke fitur tersebut. Minta admin menambah akses."}}`
)

func at(iso string) time.Time {
	t, err := time.Parse(time.RFC3339, iso)
	if err != nil {
		panic(err)
	}
	return t
}

// cell is the position of a grid cell (x, y) of the old test: lon and lat in degrees. The window of the old test is in
// 2020 so live telemetry never counts.
func cell(x, y int) (lon, lat float64) { return float64(1168500+x) / 1e4, float64(-6200+y) / 1e4 }

type env struct {
	pool *pgxpool.Pool
	rdb  *redis.Client
	repo *Repository
	h    http.Handler
	tok  map[string]string
}

// newEnv is a migrated database with two trucks and an excavator, fleet F1 with the first truck as the only assignment, and
// the trail route behind the real access middleware.
func newEnv(t *testing.T) *env {
	t.Helper()
	pool := migratetest.Migrated(t)
	rdb := testenv.Redis(t)
	e := &env{pool: pool, rdb: rdb, repo: NewRepository(pool), tok: map[string]string{}}
	for _, q := range []string{
		`INSERT INTO equipment_model (id, class, brand, model, icon) VALUES ('M-DT', 'dump_truck', 'Komatsu', 'HD785', 'truck'), ('M-EX', 'excavator', 'Komatsu', 'PC1250', 'excavator')`,
		`INSERT INTO unit (id, model_id, class) VALUES ('DT-101', 'M-DT', 'dump_truck'), ('DT-102', 'M-DT', 'dump_truck'), ('EX-01', 'M-EX', 'excavator')`,
		`INSERT INTO material (code, name, unit, kind, sort, color) VALUES ('OB', 'Overburden', 'BCM', 'waste', 1, 'chart-1')`,
		`INSERT INTO geofence (id, name, type, geom) VALUES ('GF-LZ-01', 'Front 1', 'loading',
		   ST_Multi(ST_GeomFromText('POLYGON((116.90 -0.70, 116.901 -0.70, 116.901 -0.701, 116.90 -0.701, 116.90 -0.70))', 4326)))`,
		`INSERT INTO fleet (id, name, loader_unit_id, material_code, load_geofence_id) VALUES ('F1', 'Fleet 1', 'EX-01', 'OB', 'GF-LZ-01')`,
		`INSERT INTO test_role (id, name, sort, full_access, home_key) VALUES ('nokeys', 'Tanpa akses', 7, false, 'live')`,
		`INSERT INTO test_account (id, full_name, role, password_hash) VALUES ('dispatcher', 'Rizky', 'dispatcher', 'x'), ('nokeys', 'Tamu', 'nokeys', 'x')`,
	} {
		e.exec(t, q)
	}
	store := auth.NewStore(pool, rdb, config.Config{})
	mux := http.NewServeMux()
	api := httpx.NewAPI(mux)
	api.UseMiddleware(sitestate.Middleware(sitestate.NewProvider(pool, rdb)))
	RegisterRoutes(api, NewHandler(NewService(pool), rdb), store)
	e.h = httpx.Wrap(mux)
	for _, id := range []string{"dispatcher", "nokeys"} {
		tok, err := store.IssueControl(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		e.tok[id] = tok
	}
	return e
}

func (e *env) exec(t *testing.T, q string, args ...any) {
	t.Helper()
	if _, err := e.pool.Exec(t.Context(), q, args...); err != nil {
		t.Fatalf("%s: %v", strings.Join(strings.Fields(q), " "), err)
	}
}

// point inserts one telemetry sample of a unit at a grid cell.
func (e *env) point(t *testing.T, unit, ts string, x, y int) {
	t.Helper()
	lon, lat := cell(x, y)
	e.exec(t, `INSERT INTO telemetry (unit_id, ts, geom, speed_kmh) VALUES ($1, $2, ST_SetSRID(ST_MakePoint($3, $4), 4326), 20)`, unit, at(ts), lon, lat)
}

func (e *env) get(t *testing.T, path, user, lang string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
	if user != "" {
		req.Header.Set("Authorization", "Bearer "+e.tok[user])
	}
	if lang != "" {
		req.Header.Set("Cookie", "fms_lang="+lang)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func expect(t *testing.T, rec *httptest.ResponseRecorder, status int, body string) {
	t.Helper()
	if got := strings.TrimSpace(rec.Body.String()); rec.Code != status || got != body {
		t.Fatalf("got %d %s\nwant %d %s", rec.Code, got, status, body)
	}
}

// Ported from trail.test.ts: a segment becomes a line of two points from Pts, with flat properties.
func TestGeoJSON(t *testing.T) {
	if Grid != 10_000 {
		t.Errorf("Grid = %d", Grid)
	}
	b, err := json.Marshal(GeoJSON([]Row{{
		X1: 1168500, Y1: -6012, X2: 1168501, Y2: -6011, N: 7, NU: 2,
		Units: []string{"DT-101", "DT-102"}, UnitN: []int32{4, 3}, Fleets: []string{"F1"},
		Pts: []float64{116.85, -0.6012, 116.85012, -0.60108},
	}}))
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"type":"FeatureCollection","features":[{"type":"Feature","geometry":{"type":"LineString","coordinates":[[116.85,-0.6012],[116.85012,-0.60108]]},` +
		`"properties":{"n":7,"nu":2,"units":"DT-101,DT-102","unitN":"4,3","fleets":"F1"}}]}`; string(b) != want {
		t.Errorf("got %s\nwant %s", b, want)
	}
	// no rows: an empty collection, features is [] and not null
	b, err = json.Marshal(GeoJSON(nil))
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"type":"FeatureCollection","features":[]}`; string(b) != want {
		t.Errorf("got %s\nwant %s", b, want)
	}
}

// Ported from trail.test.ts: the long windows read merged cells.
func TestCell(t *testing.T) {
	for _, c := range [][2]int{{1, 1}, {8, 1}, {24, 1}, {72, 2}, {168, 3}} {
		if got := Cell(c[0]); got != c[1] {
			t.Errorf("Cell(%d) = %d, want %d", c[0], got, c[1])
		}
	}
}

// offRoad is a row far from any road: the line ends are the cells / Grid.
func offRoad(r Row) Row {
	r.Pts = []float64{float64(r.X1) / Grid, float64(r.Y1) / Grid, float64(r.X2) / Grid, float64(r.Y2) / Grid}
	return r
}

func seedTrucks(t *testing.T, e *env) {
	t.Helper()
	// DT-101: (0,0) to (1,0), the same cell, a pause of 55 s, then (5,5) to (5,6)
	for _, p := range []struct {
		ts   string
		x, y int
	}{{"2020-01-01T00:00:00Z", 0, 0}, {"2020-01-01T00:00:05Z", 1, 0}, {"2020-01-01T00:00:10Z", 1, 0}, {"2020-01-01T00:01:05Z", 5, 5}, {"2020-01-01T00:01:10Z", 5, 6}} {
		e.point(t, "DT-101", p.ts, p.x, p.y)
	}
	// DT-102 drives the same segment the other way round
	e.point(t, "DT-102", "2020-01-01T00:00:00Z", 1, 0)
	e.point(t, "DT-102", "2020-01-01T00:00:05Z", 0, 0)
	// an excavator is not counted
	e.point(t, "EX-01", "2020-01-01T00:00:00Z", 0, 0)
	e.point(t, "EX-01", "2020-01-01T00:00:05Z", 1, 0)
	// DT-101 is in F1 until second 30, DT-102 is in no fleet
	e.exec(t, `INSERT INTO fleet_assignment (unit_id, fleet_id, started_at, ended_at) VALUES ('DT-101', 'F1', $1, $2)`,
		at("2019-12-31T23:59:50Z"), at("2020-01-01T00:00:30Z"))
}

// Ported from trail.test.ts: segments per cell with the direction normalised, a pause over 30 s and a move inside one
// cell skipped, haulers only; and the filter by the assignment that was active at the time of the point.
func TestSegments(t *testing.T) {
	e := newEnv(t)
	seedTrucks(t, e)
	from, to := at("2019-12-31T23:59:00Z"), at("2020-01-01T00:02:00Z")
	got, err := e.repo.Segments(t.Context(), from, to, nil, 1)
	if err != nil {
		t.Fatal(err)
	}
	want := []Row{
		offRoad(Row{X1: 1168500, Y1: -6200, X2: 1168501, Y2: -6200, N: 2, NU: 2, Units: []string{"DT-101", "DT-102"}, UnitN: []int32{1, 1}, Fleets: []string{"F1"}}),
		offRoad(Row{X1: 1168505, Y1: -6195, X2: 1168505, Y2: -6194, N: 1, NU: 1, Units: []string{"DT-101"}, UnitN: []int32{1}, Fleets: []string{}}),
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("all fleets: got %v, want %v", got, want)
	}
	f1 := "F1"
	got, err = e.repo.Segments(t.Context(), from, to, &f1, 1)
	if err != nil {
		t.Fatal(err)
	}
	want = []Row{offRoad(Row{X1: 1168500, Y1: -6200, X2: 1168501, Y2: -6200, N: 1, NU: 1, Units: []string{"DT-101"}, UnitN: []int32{1}, Fleets: []string{"F1"}})}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("fleet F1: got %v, want %v", got, want)
	}
	// nothing in the window: no rows
	got, err = e.repo.Segments(t.Context(), at("2020-01-02T00:00:00Z"), at("2020-01-02T01:00:00Z"), nil, 1)
	if err != nil || len(got) != 0 {
		t.Errorf("empty window: %v, %v", got, err)
	}
}

// A window with whole hours that were summarised reads those hours from trail_hourly and only the edges from the
// telemetry: raw samples inside the summarised hours do not count twice.
func TestSegmentsUseTheRollup(t *testing.T) {
	e := newEnv(t)
	// F1 for DT-101 over the whole test time
	e.exec(t, `INSERT INTO fleet_assignment (unit_id, fleet_id, started_at) VALUES ('DT-101', 'F1', '2019-12-31T00:00:00Z')`)
	pair := func(start string, x int) {
		ts := at(start)
		e.point(t, "DT-101", start, x, 0)
		e.point(t, "DT-101", ts.Add(5*time.Second).Format(time.RFC3339), x+1, 0)
	}
	pair("2020-01-01T00:40:00Z", 0)  // before the first summarised hour: raw, segment A
	pair("2020-01-01T01:30:00Z", 20) // inside a summarised hour: the rollup rules, so it is not counted (segment D)
	pair("2020-01-01T03:05:00Z", 9)  // after the last summarised hour: raw, segment C
	segA := [4]int{1168500, -6200, 1168501, -6200}
	segB := [4]int{1168505, -6195, 1168505, -6194}
	roll := `INSERT INTO trail_hourly (hour_start, unit_id, fleet_id, x1, y1, x2, y2, n) VALUES ($1, 'DT-101', $2, $3, $4, $5, $6, $7)`
	e.exec(t, roll, at("2020-01-01T01:00:00Z"), "F1", segA[0], segA[1], segA[2], segA[3], 5)
	e.exec(t, roll, at("2020-01-01T02:00:00Z"), nil, segA[0], segA[1], segA[2], segA[3], 3)
	e.exec(t, roll, at("2020-01-01T02:00:00Z"), "F1", segB[0], segB[1], segB[2], segB[3], 2)
	from, to := at("2020-01-01T00:30:00Z"), at("2020-01-01T03:15:00Z")
	one := func(x1, y1, x2, y2, n int32) Row {
		return offRoad(Row{X1: x1, Y1: y1, X2: x2, Y2: y2, N: n, NU: 1, Units: []string{"DT-101"}, UnitN: []int32{n}, Fleets: []string{"F1"}})
	}

	got, err := e.repo.Segments(t.Context(), from, to, nil, 1)
	if err != nil {
		t.Fatal(err)
	}
	want := []Row{one(1168500, -6200, 1168501, -6200, 9), one(1168505, -6195, 1168505, -6194, 2), one(1168509, -6200, 1168510, -6200, 1)}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("no filter: got %v, want %v", got, want)
	}
	f1 := "F1"
	got, err = e.repo.Segments(t.Context(), from, to, &f1, 1)
	if err != nil {
		t.Fatal(err)
	}
	want = []Row{one(1168500, -6200, 1168501, -6200, 6), one(1168505, -6195, 1168505, -6194, 2), one(1168509, -6200, 1168510, -6200, 1)}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("fleet F1: got %v, want %v", got, want)
	}
}

// Ported from packages/db trail.test.ts: the trail read from the rollup plus raw edges is the same as from raw telemetry
// alone (a segment across the hour boundary counts once), per unit and fleet, also with merged cells; writing an hour
// again does not double it.
func TestRollupMatchesRaw(t *testing.T) {
	e := newEnv(t)
	h1 := at("2020-01-01T01:00:00Z")
	sec := func(s int) time.Time { return h1.Add(time.Duration(s) * time.Second) }
	for _, p := range []struct {
		unit    string
		s, x, y int
	}{
		{"DT-101", -5, 0, 0}, {"DT-101", 5, 1, 0}, {"DT-101", 10, 2, 0}, // across the hour boundary: still one segment
		{"DT-101", 3600, 2, 0}, {"DT-101", 3605, 3, 0}, // the next hour is whole
		{"DT-102", -3000, 1, 0}, {"DT-102", -2995, 0, 0},
	} {
		e.point(t, p.unit, sec(p.s).Format(time.RFC3339), p.x, p.y)
	}
	e.exec(t, `INSERT INTO fleet_assignment (unit_id, fleet_id, started_at, ended_at) VALUES ('DT-101', 'F1', $1, $2)`, sec(-7200), sec(7200))
	from, to := sec(-3500), sec(7300)
	f1 := "F1"
	read := func(fleet *string, cell int) []Row {
		t.Helper()
		rows, err := e.repo.Segments(t.Context(), from, to, fleet, cell)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	raw, rawF1 := read(nil, 1), read(&f1, 1)
	both := offRoad(Row{X1: 1168500, Y1: -6200, X2: 1168501, Y2: -6200, N: 2, NU: 2, Units: []string{"DT-101", "DT-102"}, UnitN: []int32{1, 1}, Fleets: []string{"F1"}})
	if !slices.ContainsFunc(raw, func(r Row) bool { return reflect.DeepEqual(r, both) }) {
		t.Errorf("raw: %v has no %v", raw, both)
	}
	onlyF1 := offRoad(Row{X1: 1168500, Y1: -6200, X2: 1168501, Y2: -6200, N: 1, NU: 1, Units: []string{"DT-101"}, UnitN: []int32{1}, Fleets: []string{"F1"}})
	if !slices.ContainsFunc(rawF1, func(r Row) bool { return reflect.DeepEqual(r, onlyF1) }) {
		t.Errorf("raw F1: %v has no %v", rawF1, onlyF1)
	}
	for range 2 { // the second write must not double anything (ON CONFLICT DO NOTHING)
		for _, h := range []time.Time{h1.Add(-time.Hour), h1} {
			if err := e.repo.InsertHour(t.Context(), h); err != nil {
				t.Fatal(err)
			}
		}
		if got := read(nil, 1); !reflect.DeepEqual(got, raw) {
			t.Errorf("from the rollup: got %v, want %v", got, raw)
		}
		if got := read(&f1, 1); !reflect.DeepEqual(got, rawF1) {
			t.Errorf("F1 from the rollup: got %v, want %v", got, rawF1)
		}
	}
	// cells 2x2: a segment inside one merged cell is gone, a segment between merged cells stays
	want := []Row{offRoad(Row{X1: 1168500, Y1: -6200, X2: 1168502, Y2: -6200, N: 1, NU: 1, Units: []string{"DT-101"}, UnitN: []int32{1}, Fleets: []string{"F1"}})}
	if got := read(nil, 2); !reflect.DeepEqual(got, want) {
		t.Errorf("cell 2: got %v, want %v", got, want)
	}
}

// Ported from packages/db trail.test.ts: a point near a road is moved onto it and two points in a row on the same road
// follow the road's bend, split per cell; a point far from the road stays a straight line.
func TestSnapToRoad(t *testing.T) { //nolint:cyclop // one scenario, every row checked field by field
	e := newEnv(t)
	// an L-shaped road outside the site, 0,3 cell from the cell centres: (0; 0,3) -> (10,3; 0,3) -> (10,3; 10)
	const x0, y0 = 1169000, -7000
	deg := func(x, y float64) [2]float64 { return [2]float64{(x0 + x) / 1e4, (y0 + y) / 1e4} }
	pt := func(x, y float64) string {
		d := deg(x, y)
		return "ST_SetSRID(ST_MakePoint(" + strconv.FormatFloat(d[0], 'g', -1, 64) + ", " + strconv.FormatFloat(d[1], 'g', -1, 64) + "), 4326)"
	}
	e.exec(t, `INSERT INTO road_node (id, kind, name, geom) VALUES ('TST-A', 'junction', 'Tes A', `+pt(0, 0.3)+`), ('TST-B', 'junction', 'Tes B', `+pt(10.3, 10)+`)`)
	e.exec(t, `INSERT INTO road_segment (id, road_code, road_name, from_node, to_node, kind, length_m, speed_limit_kmh, geom)
		VALUES ('TST-1', 'TST', 'Tes', 'TST-A', 'TST-B', 'haul', 220, 40, ST_MakeLine(ARRAY[`+pt(0, 0.3)+`, `+pt(10.3, 0.3)+`, `+pt(10.3, 10)+`]))`)
	t0 := at("2020-01-01T01:00:00Z")
	// 3,3 m from the road: (2; 0,6) and (10,6; 5) on the same road, then (30; 5) far from it
	for i, p := range [][2]float64{{2, 0.6}, {10.6, 5}, {30, 5}} {
		e.exec(t, `INSERT INTO telemetry (unit_id, ts, geom, speed_kmh) VALUES ('DT-101', $1, `+pt(p[0], p[1])+`, 20)`, t0.Add(time.Duration(5*i)*time.Second))
	}
	got, err := e.repo.Segments(t.Context(), t0.Add(-time.Second), t0.Add(time.Minute), nil, 1)
	if err != nil {
		t.Fatal(err)
	}
	onRoad := func(x, y float64) [2]float64 {
		switch {
		case x <= 10 && y == 0:
			return deg(x, 0.3)
		case x == 10:
			return deg(10.3, y)
		}
		return deg(x, y)
	}
	type seg struct{ x1, y1, x2, y2 float64 }
	var want []seg
	for i := range 8 {
		want = append(want, seg{float64(2 + i), 0, float64(3 + i), 0})
	}
	for i := range 5 {
		want = append(want, seg{10, float64(i), 10, float64(i + 1)})
	}
	want = append(want, seg{10, 5, 30, 5})
	if len(got) != len(want) {
		t.Fatalf("got %d rows %v, want %d", len(got), got, len(want))
	}
	for i, w := range want {
		g := got[i]
		a, b := onRoad(w.x1, w.y1), onRoad(w.x2, w.y2)
		if g.X1 != x0+int32(w.x1) || g.Y1 != y0+int32(w.y1) || g.X2 != x0+int32(w.x2) || g.Y2 != y0+int32(w.y2) ||
			g.N != 1 || g.NU != 1 || !slices.Equal(g.Units, []string{"DT-101"}) || !slices.Equal(g.UnitN, []int32{1}) || len(g.Fleets) != 0 {
			t.Errorf("row %d: got %+v, want %+v", i, g, w)
		}
		for j, v := range []float64{a[0], a[1], b[0], b[1]} {
			if math.Abs(g.Pts[j]-v) > 5e-10 { // expect.closeTo(v, 9)
				t.Errorf("row %d pts[%d] = %v, want %v", i, j, g.Pts[j], v)
			}
		}
	}
}

func TestTrailJSON(t *testing.T) {
	e := newEnv(t)
	seedTrucks(t, e)
	if err := e.rdb.HSet(t.Context(), realtime.KeySimClock, "simTime", "2020-01-01T00:02:00.000Z").Err(); err != nil {
		t.Fatal(err)
	}
	const head = `{"data":{"from":"2019-12-31T23:02:00.000Z","to":"2020-01-01T00:02:00.000Z","hours":1,`
	expect(t, e.get(t, "/api/site/trail?hours=1", "dispatcher", ""), http.StatusOK, head+`"fleetId":null,"maxN":2,"geojson":{"type":"FeatureCollection","features":[`+
		`{"type":"Feature","geometry":{"type":"LineString","coordinates":[[116.85,-0.62],[116.8501,-0.62]]},"properties":{"n":2,"nu":2,"units":"DT-101,DT-102","unitN":"1,1","fleets":"F1"}},`+
		`{"type":"Feature","geometry":{"type":"LineString","coordinates":[[116.8505,-0.6195],[116.8505,-0.6194]]},"properties":{"n":1,"nu":1,"units":"DT-101","unitN":"1","fleets":""}}]}}}`)
	expect(t, e.get(t, "/api/site/trail?hours=1&fleetId=F1", "dispatcher", ""), http.StatusOK, head+`"fleetId":"F1","maxN":1,"geojson":{"type":"FeatureCollection","features":[`+
		`{"type":"Feature","geometry":{"type":"LineString","coordinates":[[116.85,-0.62],[116.8501,-0.62]]},"properties":{"n":1,"nu":1,"units":"DT-101","unitN":"1","fleets":"F1"}}]}}}`)
	// 3 days: cells merged 2x2, so (0,0)-(1,0) falls inside one merged cell and is gone; (5,5)-(5,6) becomes (4,4)-(4,6)
	expect(t, e.get(t, "/api/site/trail?hours=72", "dispatcher", ""), http.StatusOK,
		`{"data":{"from":"2019-12-29T00:02:00.000Z","to":"2020-01-01T00:02:00.000Z","hours":72,"fleetId":null,"maxN":1,"geojson":{"type":"FeatureCollection","features":[`+
			`{"type":"Feature","geometry":{"type":"LineString","coordinates":[[116.8504,-0.6196],[116.8504,-0.6194]]},"properties":{"n":1,"nu":1,"units":"DT-101","unitN":"1","fleets":""}}]}}}`)
	// an empty fleetId is no filter (`q.get('fleetId') || undefined`); a fleet nobody drove has an empty collection
	if got := e.get(t, "/api/site/trail?hours=1&fleetId=", "dispatcher", "").Body.String(); !strings.Contains(got, `"fleetId":null,"maxN":2`) {
		t.Errorf("empty fleetId: %s", got)
	}
	expect(t, e.get(t, "/api/site/trail?hours=24&fleetId=F9", "dispatcher", ""), http.StatusOK,
		`{"data":{"from":"2019-12-31T00:02:00.000Z","to":"2020-01-01T00:02:00.000Z","hours":24,"fleetId":"F9","maxN":0,"geojson":{"type":"FeatureCollection","features":[]}}}`)
}

// 401 comes first, then 403, both before the query is read; then the zod texts of the query in field order, in both
// languages (expected values are what zod 4 says for the same input).
func TestTrailAccessAndInput(t *testing.T) {
	e := newEnv(t)
	expect(t, e.get(t, "/api/site/trail?hours=bogus", "", ""), http.StatusUnauthorized, wantUnauthorized)
	expect(t, e.get(t, "/api/site/trail?hours=bogus", "nokeys", ""), http.StatusForbidden, wantForbidden)
	v := func(where, text string) string {
		return `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid` + where + `: ` + text + `."}}`
	}
	const span = "Jendela jejak harus 1, 8, 24, 72, atau 168 jam"
	for _, c := range []struct{ path, want string }{
		{"/api/site/trail", v(" (hours)", "Input tidak valid: diharapkan number, diterima NaN")},
		{"/api/site/trail?fleetId=F1", v(" (hours)", "Input tidak valid: diharapkan number, diterima NaN")},
		{"/api/site/trail?hours=", v(" (hours)", span)},
		{"/api/site/trail?hours=2", v(" (hours)", span)},
		{"/api/site/trail?hours=-1", v(" (hours)", span)},
		{"/api/site/trail?hours=720", v(" (hours)", span)},
		{"/api/site/trail?hours=abc", v(" (hours)", "Input tidak valid: diharapkan number, diterima NaN")},
		{"/api/site/trail?hours=8abc", v(" (hours)", "Input tidak valid: diharapkan number, diterima NaN")},
		{"/api/site/trail?hours=Infinity", v(" (hours)", "Input tidak valid: diharapkan number, diterima number")},
		{"/api/site/trail?hours=1&fleetId=x", v(" (fleetId)", "Fleet tidak valid")},
		{"/api/site/trail?hours=1&fleetId=F1234", v(" (fleetId)", "Fleet tidak valid")},
		{"/api/site/trail?hours=1&fleetId=f1", v(" (fleetId)", "Fleet tidak valid")},
		// hours is checked before the fleet
		{"/api/site/trail?hours=abc&fleetId=x", v(" (hours)", "Input tidak valid: diharapkan number, diterima NaN")},
		{"/api/site/trail?hours=2&fleetId=x", v(" (hours)", span)},
	} {
		expect(t, e.get(t, c.path, "dispatcher", ""), http.StatusBadRequest, c.want)
	}
	ven := func(where, text string) string {
		return `{"error":{"code":"VALIDATION","message":"The submitted data is not valid` + where + `: ` + text + `."}}`
	}
	// the old dictionary has no English for the new window text (old bug, copied): zod's English locale says "Invalid input"
	expect(t, e.get(t, "/api/site/trail?hours=2", "dispatcher", "en"), http.StatusBadRequest, ven(" (hours)", "Invalid input"))
	expect(t, e.get(t, "/api/site/trail?hours=abc", "dispatcher", "en"), http.StatusBadRequest, ven(" (hours)", "Invalid input: expected number, received undefined"))
	expect(t, e.get(t, "/api/site/trail?hours=1&fleetId=x", "dispatcher", "en"), http.StatusBadRequest, ven(" (fleetId)", "Invalid fleet"))
	// numbers JS Number accepts: padded, hex, 1.0, and the first value of a repeated key
	for _, p := range []string{"hours=%208", "hours=0x8", "hours=1.0", "hours=24&hours=bogus", "hours=1&fleetId=F1&fleetId=x", "hours=1&fleetId=F123", "hours=72", "hours=168"} {
		if got := e.get(t, "/api/site/trail?"+p, "dispatcher", "").Code; got != http.StatusOK {
			t.Errorf("%s: %d", p, got)
		}
	}
}
