package geofence

// Shared fixtures of the editor tests: the bka seed (db/fixtures/bka.sql.gz, the data the old tests ran on) in a fresh
// migrated database, a pinned sim clock, every unit live, a recorder of the Redis writes, and the fleet service the
// editor calls for stop points.

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/dispatch"
	"github.com/perspective-team/fms-be/internal/fleet"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/road"
	"github.com/perspective-team/fms-be/internal/seed"
	"github.com/perspective-team/fms-be/internal/seed/seedtest"
	"github.com/perspective-team/fms-be/internal/unitops/redisrec"
)

const (
	simNow = "2026-12-07T02:00:00.000Z"
	admin  = "admin"
)

type env struct {
	pool  *pgxpool.Pool
	rdb   *redis.Client
	rec   *redisrec.Recorder
	roads *road.GraphCache
	svc   *EditorService
}

func newEnv(t *testing.T) *env {
	t.Helper()
	pool := migratetest.Migrated(t)
	f, err := os.Open("../../db/fixtures/bka.sql.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := seed.Load(t.Context(), migratetest.SiteAdmin(t, pool), gz, time.Date(2026, 12, 7, 2, 0, 0, 0, time.UTC)); err != nil {
		t.Fatalf("load bka fixture: %v", err)
	}
	seedtest.Accounts(t, pool)
	e := &env{pool: pool, rdb: testenv.Redis(t)}
	ctx := context.WithoutCancel(t.Context())
	clear := func() { e.rdb.Del(ctx, "evt:ops", "sim:clock", "live:snapshot") }
	clear()
	t.Cleanup(clear)
	e.rdb.HSet(ctx, "sim:clock", "simTime", simNow)
	var ids []string
	if err := pool.QueryRow(ctx, `SELECT array_agg(id ORDER BY id) FROM unit`).Scan(&ids); err != nil {
		t.Fatal(err)
	}
	live := make([]map[string]string, len(ids))
	for i, id := range ids {
		live[i] = map[string]string{"id": id, "st": "operating"}
	}
	raw, err := json.Marshal(live)
	if err != nil {
		t.Fatal(err)
	}
	e.rdb.Set(ctx, "live:snapshot", raw, 0)
	e.rec = redisrec.Attach(e.rdb)
	e.roads = road.NewGraphCache(pool)
	orders := dispatch.NewAPIService(pool, e.rdb, func(context.Context, string) (*int64, error) { return nil, nil }).WithRoads(e.roads)
	e.svc = NewEditorService(pool, e.rdb, road.NewEditorService(pool, e.rdb, e.roads), fleet.NewService(pool, e.rdb, orders, e.roads))
	return e
}

func (e *env) exec(t *testing.T, q string, args ...any) {
	t.Helper()
	if _, err := e.pool.Exec(t.Context(), q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

// scan reads one row of q into dst.
func (e *env) scan(t *testing.T, q string, dst ...any) {
	t.Helper()
	if err := e.pool.QueryRow(t.Context(), q).Scan(dst...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

func (e *env) text(t *testing.T, q string, args ...any) *string {
	t.Helper()
	var s *string
	if err := e.pool.QueryRow(t.Context(), q, args...).Scan(&s); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return s
}

// geo is the first polygon of a SQL geometry expression as a body geometry (old test helper `geo`).
func (e *env) geo(t *testing.T, expr string) Geometry {
	t.Helper()
	var raw []byte
	e.scan(t, `SELECT ST_AsGeoJSON(ST_GeometryN(ST_Multi(`+expr+`), 1), 7)::jsonb`, &raw)
	var g struct {
		Type        string            `json:"type"`
		Coordinates [][][2]jsjson.Num `json:"coordinates"`
	}
	if err := json.Unmarshal(raw, &g); err != nil {
		t.Fatal(err)
	}
	return Geometry{Type: g.Type, Coordinates: [][][][2]jsjson.Num{g.Coordinates}}
}

// boxAtEdge is a box `half` m around the first point of the edge of area id, moved dx degrees of longitude.
func boxAtEdge(id string, half, dx float64) string {
	return `ST_Envelope(ST_Buffer(ST_Translate(ST_PointN(ST_ExteriorRing(ST_GeometryN((SELECT geom FROM geofence WHERE id = '` +
		id + `'), 1)), 1), ` + fmtNum(dx) + `, 0)::geography, ` + fmtNum(half) + `)::geometry)`
}

const (
	farW       = `ST_Buffer(ST_SetSRID(ST_MakePoint(116.81, -0.649), 4326)::geography, 30)::geometry`
	aroundLP05 = `(SELECT ST_Buffer(geom::geography, 60)::geometry FROM road_node WHERE id = 'LP05')`
)

func front(g Geometry) CreateInput {
	return CreateInput{Name: "Area front uji", Type: typeLoading, IsActive: true, Geometry: g, Shape: Shape{Kind: shapePoly}}
}

// appErr fails t unless err is an apperr with code; it returns a copy (a value, not an error to check).
func appErr(t *testing.T, err error, code apperr.Code) apperr.Error {
	t.Helper()
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != code {
		t.Fatalf("err = %v, want %s", err, code)
	}
	return *ae
}

func mustOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func strp(s string) *string { return &s }
