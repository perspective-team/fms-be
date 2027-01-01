package urgent

// Port of packages/db/src/repo/urgent.test.ts over a migrated database of its own.

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/mining"
)

func exec(t *testing.T, pool *pgxpool.Pool, stmts ...string) {
	t.Helper()
	for _, q := range stmts {
		if _, err := pool.Exec(t.Context(), q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

func seed(t *testing.T, target string) *pgxpool.Pool {
	t.Helper()
	pool := migratetest.Migrated(t)
	exec(t, pool,
		`INSERT INTO equipment_model (id, class, brand, model, icon) VALUES ('HD785-7', 'dump_truck', 'Komatsu', 'HD785-7', 'dt')`,
		`INSERT INTO unit (id, model_id, class) VALUES ('DT-101', 'HD785-7', 'dump_truck')`,
		`INSERT INTO material (code, name, unit, kind, density_t_per_bcm, color, sort, is_active) VALUES
		   ('OB', 'Overburden', 'BCM', 'waste', 2.35, 'chart-1', 1, true)`,
		`INSERT INTO geofence (id, name, type, material_code, is_active, props, geom) VALUES
		   ('GF-DZ-T1', 'Dump 1', 'dumping', 'OB', true,
		    jsonb_build_object('urgent', true, 'urgentSince', '2026-11-08T01:00:00Z', 'target', '`+target+`'::jsonb),
		    ST_Multi(ST_GeomFromText('POLYGON((0 0,0 1,1 1,0 0))', 4326))),
		   ('GF-DZ-T2', 'Dump 2', 'dumping', 'OB', true, '{}',
		    ST_Multi(ST_GeomFromText('POLYGON((0 0,0 1,1 1,0 0))', 4326)))`,
	)
	return pool
}

func rit(t *testing.T, pool *pgxpool.Pool, at string, payload float64, status string) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `INSERT INTO cycle (unit_id, material_code, dump_geofence_id, shift_date, shift_code,
	    load_end_at, dump_end_at, payload, status) VALUES ('DT-101', 'OB', 'GF-DZ-T1', '2026-11-08', 'DS', $1, $1, $2, $3)`,
		at, payload, status); err != nil {
		t.Fatal(err)
	}
}

func TestProgressSinceUrgentNotSuspect(t *testing.T) {
	pool := seed(t, `{"unit":"rit","value":3}`)
	rit(t, pool, "2026-11-08T00:30:00Z", 30, "valid") // before it was switched on
	rit(t, pool, "2026-11-08T01:10:00Z", 30, "valid")
	rit(t, pool, "2026-11-08T01:20:00Z", 30, "suspect")
	rit(t, pool, "2026-11-08T01:30:00Z", 20, "manual") // corrected or added by the control room: counts
	got, err := Progress(t.Context(), pool, []string{"GF-DZ-T1"})
	if err != nil {
		t.Fatal(err)
	}
	if got["GF-DZ-T1"] != (mining.UrgentProgress{Rit: 2, Volume: 50}) {
		t.Errorf("progress %+v", got["GF-DZ-T1"])
	}
}

func TestCloseIfTargetMet(t *testing.T) {
	pool := seed(t, `{"unit":"rit","value":2}`)
	at := func(s string) time.Time { v, _ := time.Parse(time.RFC3339, s); return v }
	rit(t, pool, "2026-11-08T01:10:00Z", 30, "valid")
	if c, err := CloseIfTargetMet(t.Context(), pool, "GF-DZ-T1", at("2026-11-08T01:11:00Z")); err != nil || c != nil {
		t.Fatalf("closed early: %+v %v", c, err)
	}
	rit(t, pool, "2026-11-08T01:20:00Z", 30, "valid")
	c, err := CloseIfTargetMet(t.Context(), pool, "GF-DZ-T1", at("2026-11-08T01:21:00Z"))
	if err != nil {
		t.Fatal(err)
	}
	if c == nil || c.ID != "GF-DZ-T1" || c.Progress != (mining.UrgentProgress{Rit: 2, Volume: 60}) {
		t.Fatalf("closed %+v", c)
	}
	wantClosed(t, pool)
	if c, err := CloseIfTargetMet(t.Context(), pool, "GF-DZ-T1", at("2026-11-08T01:22:00Z")); err != nil || c != nil {
		t.Errorf("closed twice: %+v %v", c, err)
	}
}

// wantClosed: GF-DZ-T1 is off, closed by its target at 01:21, and the worker wrote the audit row.
func wantClosed(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	var active bool
	var raw []byte
	if err := pool.QueryRow(t.Context(), `SELECT is_active, props FROM geofence WHERE id = 'GF-DZ-T1'`).Scan(&active, &raw); err != nil {
		t.Fatal(err)
	}
	var props map[string]any
	if err := json.Unmarshal(raw, &props); err != nil {
		t.Fatal(err)
	}
	if active || props["closedBy"] != "target" || props["closedAt"] != "2026-11-08T01:21:00.000Z" {
		t.Errorf("active %v props %v", active, props)
	}
	var actor string
	if err := pool.QueryRow(t.Context(), `SELECT actor FROM audit_log WHERE entity_id = 'GF-DZ-T1' ORDER BY id DESC LIMIT 1`).Scan(&actor); err != nil {
		t.Fatal(err)
	}
	if actor != "worker" {
		t.Errorf("audit actor %q", actor)
	}
}

func TestNeverClosedWithoutTarget(t *testing.T) {
	pool := seed(t, `null`)
	rit(t, pool, "2026-11-08T01:10:00Z", 30, "valid")
	for _, id := range []string{"GF-DZ-T1", "GF-DZ-T2"} {
		if c, err := CloseIfTargetMet(t.Context(), pool, id, time.Now()); err != nil || c != nil {
			t.Errorf("%s closed: %+v %v", id, c, err)
		}
	}
}
