package road

// Fixture of the Site Editor tests: a small site network shaped like the demo seed where the old tests (roads.service.test.ts,
// road-points.test.ts) lean on it, in a migrated database of its own, Redis recorded, and the old helpers that put a
// point beside a segment.
//
//	ROM --E02 (HR-01, 3 points)-- JA --E05 (HR-01, 3 points)-- LP01     fleet F1: haul ROM to LP01 over E02 and E05
//	ROM --E21 (AC-02)-- FS          FS is reachable only over E21
//	JA  --E18 (AC-01)-- WS          WS (workshop) hangs on E18

import (
	"context"
	"math"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/geo"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/unitops/redisrec"
)

const (
	edSimNow = "2026-11-05T02:00:00.000Z"
	edActor  = "dispatcher"
	// edFreeNorthOfWS is a point more than 250 m from any road of the fixture, edFreeNorthOfLP the same near LP01.
	edFreeLon  = 116.846
	edFreeLat  = -0.612
	edFreeLPLo = 116.858
	edFreeLPLa = -0.6075
)

var (
	edFreeNorthOfWS = geo.LonLat{edFreeLon, edFreeLat}
	edFreeNorthOfLP = geo.LonLat{edFreeLPLo, edFreeLPLa}
)

type edEnv struct {
	pool  *pgxpool.Pool
	rdb   *redis.Client
	rec   *redisrec.Recorder
	roads *GraphCache
	svc   *EditorService
}

func edExec(t *testing.T, pool *pgxpool.Pool, stmts ...string) {
	t.Helper()
	for _, q := range stmts {
		if _, err := pool.Exec(t.Context(), q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

func edClearRedis(t *testing.T, rdb *redis.Client) {
	t.Helper()
	rdb.Del(context.WithoutCancel(t.Context()), realtime.StreamOps, realtime.KeySimClock)
}

func edSeedSite(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	edExec(t, pool,
		`INSERT INTO test_account (id, full_name, role, password_hash) VALUES
		   ('dispatcher', 'Rizky', 'dispatcher', 'x'), ('sfty', 'Safety', 'safety', 'x'), ('admin', 'Admin', 'admin', 'x')`,
		`INSERT INTO road_node (id, kind, name, geom) VALUES
		   ('ROM', 'facility', 'ROM', ST_SetSRID(ST_MakePoint(116.8500, -0.6200), 4326)),
		   ('JA', 'junction', 'JA', ST_SetSRID(ST_MakePoint(116.8500, -0.6160), 4326)),
		   ('LP01', 'loading_point', 'LP01', ST_SetSRID(ST_MakePoint(116.8540, -0.6120), 4326)),
		   ('WS', 'facility', 'WS', ST_SetSRID(ST_MakePoint(116.8460, -0.6160), 4326)),
		   ('FS', 'facility', 'FS', ST_SetSRID(ST_MakePoint(116.8460, -0.6200), 4326))`,
		`INSERT INTO road_segment (id, road_code, road_name, from_node, to_node, kind, length_m, speed_limit_kmh, width_m, two_way, geom)
		 SELECT v.id, v.code, v.name, v.f, v.t, v.kind, round(ST_Length(v.g::geography)::numeric, 1), v.kmh, 15, true, v.g
		 FROM (VALUES
		   ('E02', 'HR-01', 'Hauling utama', 'ROM', 'JA', 'haul', 40,
		    ST_GeomFromText('LINESTRING(116.8500 -0.6200, 116.8505 -0.6180, 116.8500 -0.6160)', 4326)),
		   ('E05', 'HR-01', 'Hauling utama', 'JA', 'LP01', 'haul', 40,
		    ST_GeomFromText('LINESTRING(116.8500 -0.6160, 116.8520 -0.6150, 116.8540 -0.6120)', 4326)),
		   ('E18', 'AC-01', 'Akses bengkel', 'JA', 'WS', 'access', 25,
		    ST_GeomFromText('LINESTRING(116.8500 -0.6160, 116.8460 -0.6160)', 4326)),
		   ('E21', 'AC-02', 'Akses BBM', 'ROM', 'FS', 'access', 25,
		    ST_GeomFromText('LINESTRING(116.8500 -0.6200, 116.8460 -0.6200)', 4326))
		 ) AS v(id, code, name, f, t, kind, kmh, g)`,
		`INSERT INTO equipment_model (id, class, brand, model, icon) VALUES
		   ('HD785-7', 'dump_truck', 'Komatsu', 'HD785-7', 'dt'), ('PC2000-8', 'excavator', 'Komatsu', 'PC2000-8', 'ex')`,
		`INSERT INTO unit (id, model_id, class) VALUES ('EX-01', 'PC2000-8', 'excavator'), ('DT-101', 'HD785-7', 'dump_truck')`,
		`INSERT INTO material (code, name, unit, kind, density_t_per_bcm, color, sort, is_active) VALUES
		   ('OB', 'Overburden', 'BCM', 'waste', 2.35, 'chart-1', 1, true)`,
		`INSERT INTO route (id, name, kind, from_node, to_node, node_ids, edges, length_m) VALUES
		   ('R-F1-HAUL', 'F1 haul', 'haul', 'ROM', 'LP01', '{ROM,JA,LP01}',
		    '[{"edge":"E02","dir":"forward"},{"edge":"E05","dir":"forward"}]', 900),
		   ('R-F1-RETURN', 'F1 return', 'return', 'LP01', 'ROM', '{LP01,JA,ROM}',
		    '[{"edge":"E05","dir":"reverse"},{"edge":"E02","dir":"reverse"}]', 900)`,
		// a fleet is keyed on a loading front (fleet_front_key); the front has no road node here
		`INSERT INTO geofence (id, name, type, geom) VALUES ('GF-LZ-01', 'Front 1', 'loading',
		   ST_Multi(ST_GeomFromText('POLYGON((116.90 -0.70, 116.901 -0.70, 116.901 -0.701, 116.90 -0.701, 116.90 -0.70))', 4326)))`,
		`INSERT INTO fleet (id, name, loader_unit_id, material_code, load_geofence_id, haul_route_id, return_route_id, is_active)
		   VALUES ('F1', 'Fleet 1', 'EX-01', 'OB', 'GF-LZ-01', 'R-F1-HAUL', 'R-F1-RETURN', true)`,
	)
	if _, err := RebuildRouteGeom(t.Context(), pool, nil); err != nil {
		t.Fatal(err)
	}
}

// edNewEnv is a migrated database with the fixture, a Redis whose publishes are recorded, and the editor on a fresh graph
// cache.
func edNewEnv(t *testing.T) *edEnv {
	t.Helper()
	pool := migratetest.Migrated(t)
	rdb := testenv.Redis(t)
	edClearRedis(t, rdb)
	t.Cleanup(func() { edClearRedis(t, rdb) })
	if err := rdb.HSet(t.Context(), realtime.KeySimClock, "simTime", edSimNow).Err(); err != nil {
		t.Fatal(err)
	}
	edSeedSite(t, pool)
	roads := NewGraphCache(pool)
	e := &edEnv{pool: pool, rdb: rdb, roads: roads, svc: NewEditorService(pool, rdb, roads)}
	e.rec = redisrec.Attach(rdb)
	return e
}

func (e *edEnv) count(t *testing.T, q string, args ...any) int {
	t.Helper()
	var n int
	if err := e.pool.QueryRow(t.Context(), q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func (e *edEnv) graph(t *testing.T) *geo.RoadGraph {
	t.Helper()
	g, err := buildGraph(t.Context(), e.pool)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func (e *edEnv) nodeLonLat(t *testing.T, id string) geo.LonLat {
	t.Helper()
	var ll geo.LonLat
	if err := e.pool.QueryRow(t.Context(), `SELECT ST_X(geom), ST_Y(geom) FROM road_node WHERE id = $1`, id).Scan(&ll[0], &ll[1]); err != nil {
		t.Fatal(err)
	}
	return ll
}

// edAlong is the point of segment id at fraction f of its length, moved sideM metres at a right angle (the old `along`
// and `midOf` of the tests).
func edAlong(t *testing.T, g *geo.RoadGraph, id string, f, sideM float64) geo.LonLat {
	t.Helper()
	e, ok := g.Edge(id)
	if !ok {
		t.Fatalf("no segment %s", id)
	}
	acc := 0.0
	for i := 1; i < len(e.Pts); i++ {
		a, b := e.Pts[i-1], e.Pts[i]
		l := geo.Dist(a, b)
		if l > 0 && acc+l >= e.LengthM*f {
			tt := (e.LengthM*f - acc) / l
			x := a.X + (b.X-a.X)*tt - ((b.Y-a.Y)/l)*sideM
			y := a.Y + (b.Y-a.Y)*tt + ((b.X-a.X)/l)*sideM
			return g.Proj.ToLonLat(x, y)
		}
		acc += l
	}
	t.Fatalf("no point on %s", id)
	return geo.LonLat{}
}

// lines are the Redis writes since the last call, then forgotten.
func (e *edEnv) lines() []string {
	l := e.rec.Lines()
	e.rec.Reset()
	return l
}

// edAnnounced is what one saved road change publishes (old announce): the worker, the screens, the simulator.
func edAnnounced(actor string, segments ...string) []string {
	ids := ""
	for i, s := range segments {
		if i > 0 {
			ids += ","
		}
		ids += `"` + s + `"`
	}
	return []string{
		`XADD evt:ops {"ts":"` + edSimNow + `","actor":"` + actor + `","type":"road_changed","segmentIds":[` + ids + `]}`,
		`PUBLISH ui:events {"type":"site_changed","data":{"kind":"road"}}`,
		`PUBLISH cmd:sim {"cmd":"roads_changed"}`,
	}
}

func edEqualLines(t *testing.T, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("published\n got  %q\n want %q", got, want)
	}
}

func edNear(a, b geo.LonLat, g *geo.RoadGraph) float64 {
	p, q := g.Proj.ToXY(a[0], a[1]), g.Proj.ToXY(b[0], b[1])
	return math.Hypot(p.X-q.X, p.Y-q.Y)
}
