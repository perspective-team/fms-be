package migrate_test

import (
	"io/fs"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/db"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/database"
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

const timescaleMigration = "migrations/20261203000001_fmsbe_timescaledb.sql"

// migrationSection returns the SQL of one section ("up" or "down") of a dbmate migration file.
func migrationSection(t *testing.T, file, section string) string {
	t.Helper()
	raw, err := db.FS.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(string(raw), "-- migrate:up")
	if !ok {
		t.Fatalf("%s has no migrate:up", file)
	}
	up, down, _ := strings.Cut(rest, "-- migrate:down")
	if section == "up" {
		return up
	}
	return down
}

func seedCompressedChunk(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := t.Context()
	for _, sql := range []string{
		"INSERT INTO equipment_model (id, class, brand, model, icon) VALUES ('M1', 'dump_truck', 'b', 'm', 'i')",
		"INSERT INTO unit (id, model_id, class) VALUES ('DT-101', 'M1', 'dump_truck')",
		`INSERT INTO telemetry (unit_id, ts, geom, speed_kmh)
		 VALUES ('DT-101', now() - interval '10 days', ST_SetSRID(ST_MakePoint(117.1, -1.1), 4326), 10)`,
	} {
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	var chunk string
	if err := pool.QueryRow(ctx, `
		SELECT format('%I.%I', chunk_schema, chunk_name) FROM timescaledb_information.chunks
		WHERE hypertable_name = 'telemetry'`).Scan(&chunk); err != nil {
		t.Fatalf("find chunk: %v", err)
	}
	if _, err := pool.Exec(ctx, "CALL convert_to_columnstore($1::regclass)", chunk); err != nil {
		t.Fatalf("convert_to_columnstore: %v", err)
	}
}

func policyJobs(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(t.Context(), `
		SELECT count(*) FROM timescaledb_information.jobs
		WHERE hypertable_name = 'telemetry' AND proc_name = 'policy_compression'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Down must work in the normal state, when old chunks are already compressed, and keep the rows.
func TestTelemetryDownWithCompressedChunk(t *testing.T) {
	pool := migratetest.Migrated(t)
	seedCompressedChunk(t, pool)

	if _, err := pool.Exec(t.Context(), migrationSection(t, timescaleMigration, "down")); err != nil {
		t.Fatalf("down with a compressed chunk: %v", err)
	}
	var n int
	if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM telemetry").Scan(&n); err != nil || n != 1 {
		t.Fatalf("rows after down = %d, err %v, want 1", n, err)
	}
	if got := policyJobs(t, pool); got != 0 {
		t.Fatalf("policy jobs after down = %d, want 0", got)
	}
}

func TestTelemetryUpDownUp(t *testing.T) {
	pool := migratetest.Migrated(t)
	seedCompressedChunk(t, pool)

	for _, section := range []string{"down", "up"} {
		if _, err := pool.Exec(t.Context(), migrationSection(t, timescaleMigration, section)); err != nil {
			t.Fatalf("%s: %v", section, err)
		}
	}
	if got := policyJobs(t, pool); got != 1 {
		t.Fatalf("policy jobs after up, down, up = %d, want 1", got)
	}
}

// Cutover: a database restored from the old backend already holds telemetry rows when this migration runs.
func TestTelemetryMigrationKeepsExistingRows(t *testing.T) {
	ctx := t.Context()
	pool, err := database.Open(ctx, migratetest.FreshDB(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	files, err := fs.Glob(db.FS, "migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if f == timescaleMigration {
			continue
		}
		if _, err := pool.Exec(ctx, migrationSection(t, f, "up")); err != nil {
			t.Fatalf("apply %s: %v", f, err)
		}
	}
	for _, sql := range []string{
		"INSERT INTO equipment_model (id, class, brand, model, icon) VALUES ('M1', 'dump_truck', 'b', 'm', 'i')",
		"INSERT INTO unit (id, model_id, class) VALUES ('DT-101', 'M1', 'dump_truck')",
		`INSERT INTO telemetry (unit_id, ts, geom, speed_kmh)
		 SELECT 'DT-101', now() - make_interval(days => d), ST_SetSRID(ST_MakePoint(117.1, -1.1), 4326), 10
		 FROM generate_series(0, 9) d`,
	} {
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}

	if _, err := pool.Exec(ctx, migrationSection(t, timescaleMigration, "up")); err != nil {
		t.Fatalf("telemetry migration on populated table: %v", err)
	}
	var rows, chunks int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM telemetry").Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM timescaledb_information.chunks WHERE hypertable_name = 'telemetry'").Scan(&chunks); err != nil {
		t.Fatal(err)
	}
	if rows != 10 || chunks < 10 {
		t.Fatalf("rows = %d (want 10), chunks = %d (want at least 10 one-day chunks)", rows, chunks)
	}
}
