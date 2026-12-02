package breakdown

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
)

const (
	unitA      = "DT-101"
	unitB      = "DT-102"
	categoryOK = "ENGINE"
)

// t0 has microseconds on purpose: JS Date holds milliseconds.
var t0 = time.Date(2026, 12, 1, 6, 0, 0, 123456000, time.UTC)

func ptr[T any](v T) *T { return &v }

// newPool is a migrated throwaway database with two units, an operator and a category.
func newPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := migratetest.Migrated(t)
	for _, q := range []string{
		`INSERT INTO equipment_model (id, class, brand, model, icon) VALUES ('M1', 'dump_truck', 'B', 'M', 'i')`,
		`INSERT INTO unit (id, model_id, class) VALUES ('` + unitA + `', 'M1', 'dump_truck')`,
		`INSERT INTO unit (id, model_id, class) VALUES ('` + unitB + `', 'M1', 'dump_truck')`,
		`INSERT INTO operator (id, full_name, crew, role) VALUES ('OPR-1', 'N', 'A', 'operator')`,
		`INSERT INTO breakdown_category (code, name) VALUES ('` + categoryOK + `', 'Mesin') ON CONFLICT DO NOTHING`,
	} {
		if _, err := pool.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	return pool
}

func newBreakdown(unit string, at time.Time) New {
	return New{UnitID: unit, CategoryCode: categoryOK, Source: "tablet", ReportedAt: at}
}

func mustInsert(t *testing.T, pool *pgxpool.Pool, b New) int64 {
	t.Helper()
	id, err := Insert(t.Context(), pool, b)
	if err != nil || id == nil {
		t.Fatalf("Insert = %v, %v; want an id", id, err)
	}
	return *id
}

func TestInsertStoresColumns(t *testing.T) {
	pool := newPool(t)
	b := newBreakdown(unitA, t0)
	b.OperatorID, b.Description, b.LocationLabel = ptr("OPR-1"), ptr("bocor"), ptr("HR-01 KM 3,2")
	b.Lon, b.Lat, b.HM = ptr(117.5), ptr(-1.25), ptr(1234.56)
	id := mustInsert(t, pool, b)

	var lon, lat, hm float64
	var reported time.Time
	err := pool.QueryRow(t.Context(), `SELECT ST_X(geom), ST_Y(geom), hm_at_report, reported_at FROM breakdown WHERE id = $1`, id).
		Scan(&lon, &lat, &hm, &reported)
	if err != nil {
		t.Fatal(err)
	}
	if lon != 117.5 || lat != -1.25 || hm != 1234.6 || !reported.Equal(t0.Truncate(time.Millisecond)) {
		t.Errorf("row = lon %v lat %v hm %v reported %v", lon, lat, hm, reported)
	}
}

func TestBreakdownOpenUnique(t *testing.T) {
	pool := newPool(t)
	ctx := t.Context()
	first := mustInsert(t, pool, newBreakdown(unitA, t0))

	// The same unit while one is open: nil. Another unit is fine.
	if again, err := Insert(ctx, pool, newBreakdown(unitA, t0.Add(time.Minute))); err != nil || again != nil {
		t.Fatalf("second Insert = %v, %v; want nil", again, err)
	}
	mustInsert(t, pool, newBreakdown(unitB, t0))
	if id, err := LatestOpenID(ctx, pool, unitA); err != nil || id == nil || *id != first {
		t.Fatalf("LatestOpenID = %v, %v; want %d", id, err, first)
	}

	if err := Resolve(ctx, pool, first, t0.Add(time.Hour), Engine{}); err != nil {
		t.Fatal(err)
	}
	if id, err := LatestOpenID(ctx, pool, unitA); err != nil || id != nil {
		t.Fatalf("LatestOpenID after Resolve = %v, %v; want nil", id, err)
	}
	if next := mustInsert(t, pool, newBreakdown(unitA, t0.Add(2*time.Hour))); next == first {
		t.Errorf("Insert after Resolve returned the old id %d", next)
	}
}

type resolved struct {
	status                 string
	resolved, ack, arrived time.Time
	hmResolve              *float64
	engineSeconds          *int32
}

func readResolved(t *testing.T, pool *pgxpool.Pool, id int64) resolved {
	t.Helper()
	var c resolved
	err := pool.QueryRow(t.Context(), `SELECT status, resolved_at, acknowledged_at, mechanic_arrived_at, hm_at_resolve, engine_seconds FROM breakdown WHERE id = $1`, id).
		Scan(&c.status, &c.resolved, &c.ack, &c.arrived, &c.hmResolve, &c.engineSeconds)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestResolveWithoutEngineData(t *testing.T) {
	pool := newPool(t)
	ctx := t.Context()
	at := t0.Add(time.Hour)
	id := mustInsert(t, pool, newBreakdown(unitA, t0))

	// hm_at_resolve and engine_seconds stay NULL; ack and arrival fall back to the resolve time.
	if err := Resolve(ctx, pool, id, at, Engine{}); err != nil {
		t.Fatal(err)
	}
	c := readResolved(t, pool, id)
	if c.status != "resolved" || !c.resolved.Equal(at.Truncate(time.Millisecond)) || !c.ack.Equal(c.resolved) ||
		!c.arrived.Equal(c.resolved) || c.hmResolve != nil || c.engineSeconds != nil {
		t.Errorf("after Resolve = %+v", c)
	}
	// A second Resolve does nothing (WHERE status <> 'resolved').
	if err := Resolve(ctx, pool, id, at.Add(time.Hour), Engine{HM: ptr(5.0), EngineSeconds: ptr(int32(5))}); err != nil {
		t.Fatal(err)
	}
	if again := readResolved(t, pool, id); !again.resolved.Equal(c.resolved) || again.hmResolve != nil || again.engineSeconds != nil {
		t.Errorf("second Resolve changed the row: %+v", again)
	}
}

func TestResolveKeepsAckAndArrival(t *testing.T) {
	pool := newPool(t)
	id := mustInsert(t, pool, newBreakdown(unitB, t0))
	early := t0.Add(time.Minute)
	if _, err := pool.Exec(t.Context(), `UPDATE breakdown SET acknowledged_at = $2, mechanic_arrived_at = $2 WHERE id = $1`, id, early); err != nil {
		t.Fatal(err)
	}
	if err := Resolve(t.Context(), pool, id, t0.Add(time.Hour), Engine{HM: ptr(10.04), EngineSeconds: ptr(int32(60))}); err != nil {
		t.Fatal(err)
	}
	c := readResolved(t, pool, id)
	if !c.ack.Equal(early) || !c.arrived.Equal(early) {
		t.Errorf("ack/arrival not kept: %+v", c)
	}
	if c.hmResolve == nil || *c.hmResolve != 10 || c.engineSeconds == nil || *c.engineSeconds != 60 {
		t.Errorf("engine data = %+v", c)
	}
}

func TestLatestOpenIDNone(t *testing.T) {
	pool := newPool(t)
	if id, err := LatestOpenID(t.Context(), pool, unitA); err != nil || id != nil {
		t.Errorf("LatestOpenID = %v, %v; want nil", id, err)
	}
}
