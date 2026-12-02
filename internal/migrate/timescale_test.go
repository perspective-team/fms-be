package migrate_test

import (
	"testing"
	"time"

	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
)

func TestTelemetryIsHypertable(t *testing.T) {
	pool := migratetest.Migrated(t)

	var n int
	if err := pool.QueryRow(t.Context(),
		"SELECT count(*) FROM timescaledb_information.hypertables WHERE hypertable_name = 'telemetry'").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("telemetry hypertables = %d, want 1", n)
	}

	var col, interval string
	if err := pool.QueryRow(t.Context(), `
		SELECT column_name::text, time_interval::text
		FROM timescaledb_information.dimensions WHERE hypertable_name = 'telemetry'`).Scan(&col, &interval); err != nil {
		t.Fatalf("telemetry dimension: %v", err)
	}
	if col != "ts" || interval != "1 day" {
		t.Fatalf("dimension = %s every %s, want ts every 1 day", col, interval)
	}
}

func TestTelemetryColumnstoreSettings(t *testing.T) {
	pool := migratetest.Migrated(t)

	var segmentby, orderby string
	if err := pool.QueryRow(t.Context(), `
		SELECT coalesce(segmentby, ''), coalesce(orderby, '')
		FROM timescaledb_information.hypertable_columnstore_settings WHERE hypertable::text = 'telemetry'`).Scan(&segmentby, &orderby); err != nil {
		t.Fatalf("columnstore settings: %v", err)
	}
	if segmentby != "unit_id" || orderby != "ts DESC" {
		t.Fatalf("segmentby = %q, orderby = %q, want unit_id and ts DESC", segmentby, orderby)
	}

	rows, err := pool.Query(t.Context(), `
		SELECT config ->> 'compress_after'
		FROM timescaledb_information.jobs
		WHERE hypertable_name = 'telemetry' AND proc_name = 'policy_compression'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var after []string
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			t.Fatal(err)
		}
		after = append(after, a)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(after) != 1 || after[0] != "7 days" {
		t.Fatalf("columnstore policy compress_after = %v, want exactly [7 days]", after)
	}
}

// The worker upsert, the last-position view and the retention delete must behave the same on the
// hypertable, including against a chunk that is already in the columnstore.
func TestTelemetryOldQueriesStillWork(t *testing.T) {
	pool := migratetest.Migrated(t)
	ctx := t.Context()

	mustExec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	count := func() int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, "SELECT count(*) FROM telemetry").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	now := time.Now().UTC().Truncate(time.Second)
	old := now.Add(-10 * 24 * time.Hour)
	const upsert = `
		INSERT INTO telemetry (unit_id, ts, geom, speed_kmh)
		VALUES ('DT-101', $1, ST_SetSRID(ST_MakePoint(117.1, -1.1), 4326), 10),
		       ('DT-101', $2, ST_SetSRID(ST_MakePoint(117.2, -1.2), 4326), 20)
		ON CONFLICT (unit_id, ts) DO NOTHING`

	mustExec("INSERT INTO equipment_model (id, class, brand, model, icon) VALUES ('M1', 'dump_truck', 'b', 'm', 'i')")
	mustExec("INSERT INTO unit (id, model_id, class) VALUES ('DT-101', 'M1', 'dump_truck')")
	mustExec(upsert, old, now)
	if got := count(); got != 2 {
		t.Fatalf("rows after first insert = %d, want 2", got)
	}

	var chunk string
	if err := pool.QueryRow(ctx, `
		SELECT format('%I.%I', chunk_schema, chunk_name) FROM timescaledb_information.chunks
		WHERE hypertable_name = 'telemetry' AND range_end < now() - interval '5 days'`).Scan(&chunk); err != nil {
		t.Fatalf("find old chunk: %v", err)
	}
	mustExec("CALL convert_to_columnstore($1::regclass)", chunk)

	mustExec(upsert, old, now)
	if got := count(); got != 2 {
		t.Fatalf("rows after repeated insert = %d, want 2 (DO NOTHING on conflict)", got)
	}

	var ts time.Time
	var speed float32
	if err := pool.QueryRow(ctx, "SELECT ts, speed_kmh FROM v_unit_last_position WHERE unit_id = 'DT-101'").Scan(&ts, &speed); err != nil {
		t.Fatalf("v_unit_last_position: %v", err)
	}
	if !ts.Equal(now) || speed != 20 {
		t.Fatalf("last position = %v at %v km/h, want %v at 20", ts, speed, now)
	}

	mustExec("DELETE FROM telemetry WHERE ts < now() - interval '3 days'")
	if got := count(); got != 1 {
		t.Fatalf("rows after retention delete = %d, want 1", got)
	}
}
