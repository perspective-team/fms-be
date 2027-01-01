package rollup

import (
	"compress/gzip"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/seed"
	"github.com/perspective-team/fms-be/internal/shift"
)

const (
	bkaFixture = "../../db/fixtures/bka.sql.gz"
	siteZone   = "Asia/Makassar"
	haulerUnit = "DT-101"
)

// loadBka loads the bka fixture without moving its dates (now = anchor) and returns the anchor.
func loadBka(t *testing.T, pool *pgxpool.Pool) time.Time {
	t.Helper()
	f, err := os.Open(bkaFixture)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	head, err := seed.ReadHeader(gz)
	if err != nil {
		t.Fatal(err)
	}
	f2, err := os.Open(bkaFixture)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f2.Close() }()
	gz2, err := gzip.NewReader(f2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := seed.Load(t.Context(), migratetest.SiteAdmin(t, pool), gz2, head.Anchor); err != nil {
		t.Fatalf("load bka: %v", err)
	}
	return head.Anchor
}

func calendar(t *testing.T) shift.Calendar {
	t.Helper()
	loc, err := time.LoadLocation(siteZone)
	if err != nil {
		t.Fatal(err)
	}
	cal, err := shift.NewCalendar(shift.InitialSchedule, loc) // the fixture holds one schedule version: DS 06:00, NS 18:00
	if err != nil {
		t.Fatal(err)
	}
	return cal
}

// stateDaily is unit_state_daily as one exact value per natural key.
func stateDaily(t *testing.T, pool *pgxpool.Pool) map[string]float64 {
	t.Helper()
	rs, err := pool.Query(t.Context(), `SELECT day_start, unit_id, status, coalesce(reason_code, '-'), coalesce(operator_id, '-'), seconds FROM unit_state_daily`)
	if err != nil {
		t.Fatal(err)
	}
	defer rs.Close()
	out := map[string]float64{}
	for rs.Next() {
		var day time.Time
		var unit, status, reason, op string
		var sec float64
		if err := rs.Scan(&day, &unit, &status, &reason, &op, &sec); err != nil {
			t.Fatal(err)
		}
		out[fmt.Sprint(day.UTC().Format(time.RFC3339), unit, status, reason, op)] = sec
	}
	if err := rs.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

type statusTotal struct {
	n   int
	sum float64
}

func totals(t *testing.T, pool *pgxpool.Pool) map[string]statusTotal {
	t.Helper()
	rs, err := pool.Query(t.Context(), `SELECT status, count(*), sum(seconds) FROM unit_state_daily GROUP BY status`)
	if err != nil {
		t.Fatal(err)
	}
	defer rs.Close()
	out := map[string]statusTotal{}
	for rs.Next() {
		var status string
		var s statusTotal
		if err := rs.Scan(&status, &s.n, &s.sum); err != nil {
			t.Fatal(err)
		}
		out[status] = s
	}
	if err := rs.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestRefreshStateDailyBka(t *testing.T) {
	t.Parallel()
	pool := migratetest.Migrated(t)
	anchor := loadBka(t, pool)
	cal := calendar(t)
	before, beforeTotals := stateDaily(t, pool), totals(t, pool)
	if len(before) == 0 {
		t.Fatal("fixture has no unit_state_daily rows")
	}
	// the newest day is recomputed, so a wrong value there must be put right (proves the run wrote something)
	if _, err := pool.Exec(t.Context(), `UPDATE unit_state_daily SET seconds = seconds + 1 WHERE day_start = (SELECT max(day_start) FROM unit_state_daily)`); err != nil {
		t.Fatal(err)
	}
	// The fixture's unit_state_daily came from the old refreshStateDaily, so the same inputs must give the same rows.
	for run := range 2 { // the second run changes nothing
		days, err := RefreshStateDaily(t.Context(), pool, cal, anchor)
		if err != nil {
			t.Fatal(err)
		}
		if days != 2 { // the last closed day is recomputed with the one before it
			t.Errorf("run %d: days = %d, want 2", run, days)
		}
		after := stateDaily(t, pool)
		if len(after) != len(before) {
			t.Fatalf("run %d: rows = %d, want %d", run, len(after), len(before))
		}
		for k, v := range before {
			if got, ok := after[k]; !ok || got != v {
				t.Fatalf("run %d: %s = %v (present %v), want %v", run, k, got, ok, v)
			}
		}
		for status, want := range beforeTotals {
			if got := totals(t, pool)[status]; got.n != want.n || got.sum != want.sum {
				t.Errorf("run %d: %s = %+v, want %+v", run, status, got, want)
			}
		}
	}
}

func TestRefreshStateDailyEmptyLog(t *testing.T) {
	t.Parallel()
	pool := migratetest.Migrated(t)
	days, err := RefreshStateDaily(t.Context(), pool, calendar(t), time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC))
	if err != nil || days != 0 {
		t.Fatalf("days, err = %d, %v, want 0, nil", days, err)
	}
}

type trailRow struct {
	fleet          *string
	x1, y1, x2, y2 int32
	n              int32
}

func trailRows(t *testing.T, pool *pgxpool.Pool, hour time.Time) []trailRow {
	t.Helper()
	// one hauler in the test, so one row per segment
	rs, err := pool.Query(t.Context(), `SELECT fleet_id, x1, y1, x2, y2, n FROM trail_hourly WHERE hour_start = $1 AND unit_id = $2 ORDER BY x1, y1, x2, y2`, hour, haulerUnit)
	if err != nil {
		t.Fatal(err)
	}
	defer rs.Close()
	var out []trailRow
	for rs.Next() {
		var r trailRow
		if err := rs.Scan(&r.fleet, &r.x1, &r.y1, &r.x2, &r.y2, &r.n); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rs.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func mustExec(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

// addTelemetry inserts points for hauler DT-101 around `hour` and for a non-hauler. Grid cells (0,0001 degree):
// A is lon 117.0000, B 117.0010, C 117.0020.
func addTelemetry(t *testing.T, pool *pgxpool.Pool, hour time.Time) {
	t.Helper()
	const lat = -1.0
	points := []struct {
		unit string
		at   time.Duration
		lon  float64
	}{
		{haulerUnit, -10 * time.Second, 117.0020}, // C, before the hour: edge C-A counts in this hour
		{haulerUnit, 0, 117.0000},                 // A
		{haulerUnit, 10 * time.Second, 117.0010},  // B: edge A-B
		{haulerUnit, 20 * time.Second, 117.0010},  // B again: same cell, no edge
		{haulerUnit, 40 * time.Second, 117.0000},  // A: edge B-A, the same segment as A-B
		{haulerUnit, 100 * time.Second, 117.0020}, // C after 60 s: gap, no edge
		{"DZ-01", 0, 117.0000},                    // not a hauler: ignored (the fixture has no excavator since old 9834d03)
		{"DZ-01", 10 * time.Second, 117.0010},
	}
	for _, p := range points {
		mustExec(t, pool, `INSERT INTO telemetry (unit_id, ts, geom, speed_kmh) VALUES ($1, $2, ST_SetSRID(ST_MakePoint($3, $4), 4326), 10)`,
			p.unit, hour.Add(p.at), p.lon, lat)
	}
}

func TestRefreshTrailHourlyIdempotent(t *testing.T) {
	t.Parallel()
	pool := migratetest.Migrated(t)
	anchor := loadBka(t, pool)
	var fleet string
	var assignedAt time.Time
	err := pool.QueryRow(t.Context(), `SELECT fleet_id, started_at FROM fleet_assignment WHERE unit_id = $1 AND ended_at IS NULL AND fleet_id IS NOT NULL`, haulerUnit).
		Scan(&fleet, &assignedAt)
	if err != nil {
		t.Fatal(err)
	}
	now := anchor.Add(3 * time.Hour)
	hour := now.Add(-trailGrace).Truncate(time.Hour).Add(-time.Hour) // the last closed hour
	if assignedAt.After(hour) {
		t.Fatalf("assignment starts %v, after the test hour %v", assignedAt, hour)
	}
	addTelemetry(t, pool, hour)
	want := []trailRow{
		{&fleet, 1170000, -10000, 1170010, -10000, 2},
		{&fleet, 1170000, -10000, 1170020, -10000, 1},
	}
	hours := int(trailKeep / time.Hour)
	for run, wantHours := range []int{hours, hours - 1} { // an hour without data is checked again each run, one with rows is not
		n, err := RefreshTrailHourly(t.Context(), pool, now)
		if err != nil {
			t.Fatal(err)
		}
		if n != wantHours {
			t.Errorf("run %d: hours = %d, want %d", run, n, wantHours)
		}
		if got := trailRows(t, pool, hour); !slices.EqualFunc(got, want, trailRowEqual) {
			t.Fatalf("run %d: rows = %+v, want %+v", run, got, want)
		}
	}
	// hours older than the 170 kept are deleted
	old := now.Add(-trailGrace).Truncate(time.Hour).Add(-trailKeep - time.Hour)
	mustExec(t, pool, `INSERT INTO trail_hourly (hour_start, unit_id, fleet_id, x1, y1, x2, y2, n) VALUES ($1, $2, NULL, 1, 1, 2, 2, 1)`, old, haulerUnit)
	if _, err := RefreshTrailHourly(t.Context(), pool, now); err != nil {
		t.Fatal(err)
	}
	if got := trailRows(t, pool, old); len(got) != 0 {
		t.Errorf("hour %v still has %d rows", old, len(got))
	}
}

func trailRowEqual(a, b trailRow) bool {
	return *a.fleet == *b.fleet && a.x1 == b.x1 && a.y1 == b.y1 && a.x2 == b.x2 && a.y2 == b.y2 && a.n == b.n
}

func TestRetention(t *testing.T) {
	t.Parallel()
	pool := migratetest.Migrated(t)
	ctx := t.Context()
	simNow := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	mustExec(t, pool, `INSERT INTO equipment_model (id, class, brand, model, icon) VALUES ('M1', 'dump_truck', 'B', 'M', 'i')`)
	mustExec(t, pool, `INSERT INTO unit (id, model_id, class) VALUES ('DT-1', 'M1', 'dump_truck')`)
	// telemetry 4 and 2 days before simNow; audit rows by the wall clock: login 91 days, login_failed 89, other 200
	mustExec(t, pool, `INSERT INTO telemetry (unit_id, ts, geom, speed_kmh) SELECT 'DT-1', $1::timestamptz - make_interval(days => d), ST_SetSRID(ST_MakePoint(117, -1), 4326), 0 FROM unnest(ARRAY[4, 2]) AS d`, simNow)
	mustExec(t, pool, `INSERT INTO audit_log (ts, action) VALUES (now() - interval '91 days', 'login'), (now() - interval '89 days', 'login_failed'), (now() - interval '200 days', 'user_updated')`)
	mustExec(t, migratetest.Core(t, pool), `INSERT INTO core.audit_log (ts, action) VALUES (now() - interval '91 days', 'login'), (now() - interval '89 days', 'login'), (now() - interval '200 days', 'user_updated')`)
	got, err := Retention(ctx, pool, simNow, 3)
	if err != nil {
		t.Fatal(err)
	}
	if want := (Retained{Telemetry: 1, AuthLog: 1, CoreAuthLog: 1}); got != want {
		t.Fatalf("Retained = %+v, want %+v", got, want)
	}
	var tlm, auth, other int
	var kept time.Time
	err = pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM telemetry),
		(SELECT count(*) FROM audit_log WHERE action IN ('login', 'logout', 'login_failed')),
		(SELECT count(*) FROM audit_log WHERE action = 'user_updated'), (SELECT min(ts) FROM telemetry)`).Scan(&tlm, &auth, &other, &kept)
	if err != nil {
		t.Fatal(err)
	}
	if tlm != 1 || auth != 1 || other != 1 || !kept.Equal(simNow.Add(-48*time.Hour)) {
		t.Errorf("left: telemetry %d (%v), auth log %d, other audit %d, want 1 (the 2 day old one), 1, 1", tlm, kept, auth, other)
	}
	if AuthLogRetentionDays != 90 {
		t.Errorf("AuthLogRetentionDays = %d, want 90", AuthLogRetentionDays)
	}
}
