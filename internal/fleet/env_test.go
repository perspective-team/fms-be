package fleet

// Shared test fixtures: the bka seed (db/fixtures/bka.sql.gz, the same data the old tests ran on) in a fresh migrated
// database, a pinned sim clock, a live snapshot of every unit, and a recorder of the Redis writes.

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/dispatch"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/road"
	"github.com/perspective-team/fms-be/internal/seed"
	"github.com/perspective-team/fms-be/internal/seed/seedtest"
	"github.com/perspective-team/fms-be/internal/unitops/redisrec"
)

const (
	simNow     = "2026-12-07T02:00:00.000Z"
	dispatcher = "dispatcher"
)

type env struct {
	pool   *pgxpool.Pool
	rdb    *redis.Client
	rec    *redisrec.Recorder
	roads  *road.GraphCache
	orders *dispatch.APIService
	svc    *Service
}

func loadBka(t *testing.T) *pgxpool.Pool {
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
	return pool
}

func (e *env) exec(t *testing.T, q string, args ...any) {
	t.Helper()
	if _, err := e.pool.Exec(t.Context(), q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

func (e *env) count(t *testing.T, q string, args ...any) int {
	t.Helper()
	var n int
	if err := e.pool.QueryRow(t.Context(), q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func (e *env) text(t *testing.T, q string, args ...any) string {
	t.Helper()
	var s string
	if err := e.pool.QueryRow(t.Context(), q, args...).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

// newEnv is the seeded database, the sim clock at simNow and every unit live (the two spare trucks standby).
func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{pool: loadBka(t), rdb: testenv.Redis(t)}
	ctx := context.WithoutCancel(t.Context())
	clear := func() { e.rdb.Del(ctx, "evt:ops", "sim:clock", "live:snapshot") }
	clear()
	t.Cleanup(clear)
	e.rdb.HSet(ctx, "sim:clock", "simTime", simNow)
	rows, err := e.pool.Query(ctx, `SELECT id FROM unit ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	live := []map[string]string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		st := "operating"
		if id == "DT-305" || id == "DT-306" {
			st = "standby"
		}
		live = append(live, map[string]string{"id": id, "st": st})
	}
	rows.Close()
	raw, err := json.Marshal(live)
	if err != nil {
		t.Fatal(err)
	}
	e.rdb.Set(ctx, "live:snapshot", raw, 0)
	e.rec = redisrec.Attach(e.rdb)
	e.roads = road.NewGraphCache(e.pool)
	e.orders = dispatch.NewAPIService(e.pool, e.rdb, func(context.Context, string) (*int64, error) { return nil, nil }).WithRoads(e.roads)
	e.svc = NewService(e.pool, e.rdb, e.orders, e.roads)
	return e
}

// newDraft is the draft of the old test: GF-LZ-05 / COAL / ROM with DT-305 and DT-306.
func newDraft() DraftInput {
	return DraftInput{
		Name: "Fleet Uji", LoadGeofenceID: "GF-LZ-05", MaterialCode: "COAL", DumpGeofenceID: "GF-DZ-ROM",
		TruckIDs: []string{"DT-305", "DT-306"}, IsActive: true,
	}
}

// ensure fails the test (and goes on) when ok is false; it keeps the branching out of the long tests.
func ensure(t *testing.T, ok bool, format string, args ...any) {
	t.Helper()
	if !ok {
		t.Errorf(format, args...)
	}
}

// mustOK fails the test now when err is not nil.
func mustOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func appErr(t *testing.T, err error, code apperr.Code) *apperr.Error {
	t.Helper()
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != code {
		t.Fatalf("err = %v, want %s", err, code)
	}
	return ae
}

// assigned simulates a move order that was accepted: the open assignment of the truck is replaced.
func (e *env) assigned(t *testing.T, unit string, fleet *string) {
	t.Helper()
	at := time.Date(2026, 12, 7, 2, 0, 0, 0, time.UTC)
	e.exec(t, `UPDATE fleet_assignment SET ended_at = $2 WHERE unit_id = $1 AND ended_at IS NULL`, unit, at)
	e.exec(t, `INSERT INTO fleet_assignment (unit_id, fleet_id, started_at, reason) VALUES ($1, $2, $3, 'uji')`, unit, fleet, at)
}

type sentOrder struct {
	Unit, Kind string
	Fleet      *string
	Target     map[string]any
}

// sentOrders are the orders in status sent for the units, by unit.
func (e *env) sentOrders(t *testing.T, units ...string) []sentOrder {
	t.Helper()
	rows, err := e.pool.Query(t.Context(), `SELECT unit_id, kind, fleet_id, target FROM dispatch_order
		WHERE unit_id = ANY($1) AND status = 'sent' ORDER BY unit_id`, units)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []sentOrder
	for rows.Next() {
		var o sentOrder
		var raw []byte
		if err := rows.Scan(&o.Unit, &o.Kind, &o.Fleet, &raw); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &o.Target); err != nil {
			t.Fatal(err)
		}
		out = append(out, o)
	}
	return out
}

// failSim makes the Redis client fail every PUBLISH to cmd:sim whose payload contains substr (a hook, like a Redis that
// drops one command).
type failSim struct{ substr string }

func (failSim) DialHook(next redis.DialHook) redis.DialHook { return next }

func (f failSim) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		args := cmd.Args()
		if len(args) == 3 && args[0] == "publish" && args[1] == "cmd:sim" && strings.Contains(asText(args[2]), f.substr) {
			return errors.New("redis putus")
		}
		return next(ctx, cmd)
	}
}

func (failSim) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}

func asText(v any) string {
	if b, ok := v.([]byte); ok {
		return string(b)
	}
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func (e *env) lines(t *testing.T, want ...string) {
	t.Helper()
	if got := e.rec.Lines(); !slices.Equal(got, want) {
		t.Errorf("published\n got  %q\n want %q", got, want)
	}
}

// begin runs fn in a transaction that is committed.
func (e *env) begin(t *testing.T, fn func(tx pgx.Tx) error) error {
	t.Helper()
	return pgx.BeginFunc(t.Context(), e.pool, fn)
}
