package dbwriter_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"slices"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/puddle/v2"

	"github.com/perspective-team/fms-be/internal/dbgen"
	"github.com/perspective-team/fms-be/internal/dbwriter"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
)

const unitID = "DT-101"

var t0 = time.Date(2026, 11, 5, 0, 0, 0, 0, time.UTC)

func newLog() *slog.Logger { return slog.New(slog.NewTextHandler(os.Stderr, nil)) }

func newWriter(t *testing.T) (*dbwriter.Writer, *pgxpool.Pool) {
	t.Helper()
	pool := migratetest.Migrated(t)
	seedUnit(t, pool)
	return dbwriter.New(pool, newLog()), pool
}

func seedUnit(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	for _, q := range []string{
		`INSERT INTO equipment_model (id, class, brand, model, icon) VALUES ('M1', 'dump_truck', 'B', 'M', 'truck')`,
		`INSERT INTO unit (id, model_id, class) VALUES ('DT-101', 'M1', 'dump_truck')`,
	} {
		if _, err := pool.Exec(t.Context(), q); err != nil {
			t.Fatalf("seed %q: %v", q, err)
		}
	}
}

func count(t *testing.T, pool *pgxpool.Pool, table string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM "+table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func telemetryRows(n int) []dbwriter.TelemetryRow {
	rows := make([]dbwriter.TelemetryRow, n)
	for i := range rows {
		rows[i] = dbwriter.TelemetryRow{
			UnitID: unitID, TS: t0.Add(time.Duration(i) * time.Second),
			Lon: 116.5, Lat: -1.25, SpeedKmh: 12.5, HeadingDeg: 359.6, Ignition: true,
		}
	}
	return rows
}

func TestFlushRunsJobsInOrder(t *testing.T) {
	w, _ := newWriter(t)
	var got []int
	for i := 1; i <= 3; i++ {
		w.Enqueue(fmt.Sprintf("job%d", i), func(context.Context, dbgen.DBTX) error {
			got = append(got, i)
			return nil
		})
	}
	if err := w.Flush(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []int{1, 2, 3}) {
		t.Errorf("order = %v, want [1 2 3]", got)
	}
	if w.Backlog() != 0 {
		t.Errorf("Backlog = %d, want 0", w.Backlog())
	}
	if st := w.Stats()["job2"]; st.N != 1 {
		t.Errorf("Stats[job2].N = %d, want 1", st.N)
	}
}

func TestTelemetryBatchIdempotent(t *testing.T) {
	w, pool := newWriter(t)
	const n = 4500
	for range 2 {
		for _, r := range telemetryRows(n) {
			w.AddTelemetry(r)
		}
		if err := w.Flush(t.Context(), true); err != nil {
			t.Fatal(err)
		}
	}
	if got := count(t, pool, "telemetry"); got != n {
		t.Errorf("telemetry rows = %d, want %d", got, n)
	}
	var heading int
	var speed float64
	if err := pool.QueryRow(t.Context(), `SELECT heading_deg, speed_kmh FROM telemetry ORDER BY ts LIMIT 1`).Scan(&heading, &speed); err != nil {
		t.Fatal(err)
	}
	if heading != 360 || speed != 12.5 { // Math.round(359.6)
		t.Errorf("heading/speed = %d/%v, want 360/12.5", heading, speed)
	}
}

func TestTelemetryOptionalColumns(t *testing.T) {
	w, pool := newWriter(t)
	in, out, total, payload, hm := 40.5, 10.25, 1234.5, 88.0, 5678.94
	r := telemetryRows(1)[0]
	r.FuelInLph, r.FuelOutLph, r.FuelTotalL, r.Payload, r.Hm = &in, &out, &total, &payload, &hm
	w.AddTelemetry(r)
	if err := w.Flush(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	var gin, gout, gtotal, gpay, ghm *float64
	err := pool.QueryRow(t.Context(),
		`SELECT fuel_in_lph::float8, fuel_out_lph::float8, fuel_total_l, payload::float8, hm::float8 FROM telemetry`).
		Scan(&gin, &gout, &gtotal, &gpay, &ghm)
	if err != nil {
		t.Fatal(err)
	}
	if *gin != in || *gout != out || *gtotal != total || *gpay != payload || *ghm != 5678.9 { // hm is numeric(10,1)
		t.Errorf("got %v %v %v %v %v", *gin, *gout, *gtotal, *gpay, *ghm)
	}
}

func fuelOf(inL, outL, usedL, engineS, idleS, idleFuelL, workingS, distanceM float64) dbwriter.FuelAgg {
	return dbwriter.FuelAgg{
		InL: inL, OutL: outL, UsedL: usedL, EngineS: engineS, IdleS: idleS,
		IdleFuelL: idleFuelL, WorkingS: workingS, DistanceM: distanceM,
	}
}

func TestFuelAdditive(t *testing.T) {
	w, pool := newWriter(t)
	hour := t0.UnixMilli()
	// quarter values: exact in binary and in numeric(9,2), so Go and Postgres add the same bits
	a := fuelOf(10.25, 1.5, 8.75, 100, 20, 0.25, 80, 1500)
	b := fuelOf(5.5, 0.25, 5.25, 50, 10, 0.5, 40, 700)
	c := fuelOf(1.75, 0.75, 1, 25, 5, 0.75, 20, 300)

	w.AddFuel(unitID, hour, a)
	w.AddFuel(unitID, hour, b)
	if err := w.Flush(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	w.AddFuel(unitID, hour, c)
	if err := w.Flush(t.Context(), true); err != nil {
		t.Fatal(err)
	}

	var in, out, used, idleFuel float64
	var engine, idle, working, dist int
	err := pool.QueryRow(t.Context(), `SELECT fuel_in_l, fuel_out_l, fuel_used_l, idle_fuel_l, engine_s, idle_s, working_s, distance_m
		FROM fuel_hourly WHERE unit_id = $1 AND hour_start = $2`, unitID, t0).
		Scan(&in, &out, &used, &idleFuel, &engine, &idle, &working, &dist)
	if err != nil {
		t.Fatal(err)
	}
	if want := a.InL + b.InL + c.InL; in != want {
		t.Errorf("fuel_in_l = %v, want %v", in, want)
	}
	if want := a.OutL + b.OutL + c.OutL; out != want {
		t.Errorf("fuel_out_l = %v, want %v", out, want)
	}
	if want := a.UsedL + b.UsedL + c.UsedL; used != want {
		t.Errorf("fuel_used_l = %v, want %v", used, want)
	}
	if want := a.IdleFuelL + b.IdleFuelL + c.IdleFuelL; idleFuel != want {
		t.Errorf("idle_fuel_l = %v, want %v", idleFuel, want)
	}
	if engine != 175 || idle != 35 || working != 140 || dist != 2500 {
		t.Errorf("ints = %d %d %d %d, want 175 35 140 2500", engine, idle, working, dist)
	}
	if got := count(t, pool, "fuel_hourly"); got != 1 {
		t.Errorf("fuel_hourly rows = %d, want 1", got)
	}
}

func TestFuelRoundsIntegerColumns(t *testing.T) {
	w, pool := newWriter(t)
	w.AddFuel(unitID, t0.UnixMilli(), fuelOf(0, 0, 0, 10.5, 2.5, 0, -0.5, 1.4))
	if err := w.Flush(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	var engine, idle, working, dist int
	if err := pool.QueryRow(t.Context(), `SELECT engine_s, idle_s, working_s, distance_m FROM fuel_hourly`).
		Scan(&engine, &idle, &working, &dist); err != nil {
		t.Fatal(err)
	}
	// Math.round: 10.5 -> 11, 2.5 -> 3, -0.5 -> -0 (0), 1.4 -> 1
	if engine != 11 || idle != 3 || working != 0 || dist != 1 {
		t.Errorf("got %d %d %d %d, want 11 3 0 1", engine, idle, working, dist)
	}
}

func TestFuelWaitsUnlessForced(t *testing.T) {
	w, pool := newWriter(t)
	w.AddFuel(unitID, t0.UnixMilli(), fuelOf(1, 0, 1, 1, 0, 0, 1, 1))
	if err := w.Flush(t.Context(), true); err != nil { // sets the last flush time
		t.Fatal(err)
	}
	w.AddFuel(unitID, t0.UnixMilli(), fuelOf(1, 0, 1, 1, 0, 0, 1, 1))
	if err := w.Flush(t.Context(), false); err != nil { // less than 10 s since the last one: stays queued
		t.Fatal(err)
	}
	var in float64
	if err := pool.QueryRow(t.Context(), `SELECT fuel_in_l FROM fuel_hourly`).Scan(&in); err != nil {
		t.Fatal(err)
	}
	if in != 1 {
		t.Errorf("fuel_in_l = %v after unforced flush, want 1", in)
	}
	if err := w.Flush(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(t.Context(), `SELECT fuel_in_l FROM fuel_hourly`).Scan(&in); err != nil {
		t.Fatal(err)
	}
	if in != 2 {
		t.Errorf("fuel_in_l = %v after forced flush, want 2", in)
	}
}

var errTransient = &pgconn.PgError{Code: "57P01", Message: "terminating connection due to administrator command"}

func TestFailedJobKeepsQueue(t *testing.T) {
	w, _ := newWriter(t)
	var ran []int
	failed := false
	job := func(i int) dbwriter.Job {
		return func(context.Context, dbgen.DBTX) error {
			if i == 2 && !failed {
				failed = true
				return errTransient
			}
			ran = append(ran, i)
			return nil
		}
	}
	for i := 1; i <= 3; i++ {
		w.Enqueue(fmt.Sprintf("job%d", i), job(i))
	}
	err := w.Flush(t.Context(), true)
	if !errors.Is(err, errTransient) {
		t.Fatalf("Flush err = %v, want the transient error", err)
	}
	if !slices.Equal(ran, []int{1}) {
		t.Errorf("ran = %v after failure, want [1] (job 3 must not run)", ran)
	}
	if w.Backlog() != 2 {
		t.Errorf("Backlog = %d, want 2", w.Backlog())
	}
	if err := w.Flush(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ran, []int{1, 2, 3}) {
		t.Errorf("ran = %v, want [1 2 3] (each once)", ran)
	}
}

func TestDeferRunsAfterCommitInOrder(t *testing.T) {
	w, pool := newWriter(t)
	var got []string
	w.Enqueue("job", func(ctx context.Context, db dbgen.DBTX) error {
		if _, err := db.Exec(ctx, `INSERT INTO equipment_model (id, class, brand, model, icon) VALUES ('M2', 'dump_truck', 'B', 'M', 'i')`); err != nil {
			return err
		}
		dbwriter.Defer(ctx, func() { got = append(got, fmt.Sprintf("a:%d", count(t, pool, "equipment_model"))) }) //nolint:contextcheck // runs after the job, on the test context
		dbwriter.Defer(ctx, func() { got = append(got, "b") })
		if len(got) != 0 {
			t.Error("deferred fn ran inside the job")
		}
		return nil
	})
	if err := w.Flush(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	// "a:2": the deferred fn sees the committed row from another connection
	if !slices.Equal(got, []string{"a:2", "b"}) {
		t.Errorf("deferred = %v, want [a:2 b]", got)
	}
}

func TestDeferDroppedOnRollback(t *testing.T) {
	w, _ := newWriter(t)
	ran := false
	w.Enqueue("bad", func(ctx context.Context, _ dbgen.DBTX) error {
		dbwriter.Defer(ctx, func() { ran = true })
		return &pgconn.PgError{Code: "23505"}
	})
	if err := w.Flush(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if ran {
		t.Error("deferred fn of a rolled back job ran")
	}
}

func TestDeferRetryRunsOnce(t *testing.T) {
	w, _ := newWriter(t)
	runs, attempts := 0, 0
	w.Enqueue("flaky", func(ctx context.Context, _ dbgen.DBTX) error {
		attempts++
		dbwriter.Defer(ctx, func() { runs++ })
		if attempts == 1 {
			return errTransient
		}
		return nil
	})
	if err := w.Flush(t.Context(), true); !errors.Is(err, errTransient) {
		t.Fatalf("Flush err = %v, want the transient error", err)
	}
	if runs != 0 {
		t.Fatalf("deferred fn ran after the failed attempt (%d)", runs)
	}
	if err := w.Flush(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if attempts != 2 || runs != 1 {
		t.Errorf("attempts %d runs %d, want 2 and 1", attempts, runs)
	}
}

func TestDeferOutsideJobRunsAtOnce(t *testing.T) {
	ran := false
	dbwriter.Defer(t.Context(), func() { ran = true })
	if !ran {
		t.Error("Defer outside a job did not run fn")
	}
}

func TestNonTransientJobErrorIsSkipped(t *testing.T) {
	w, _ := newWriter(t)
	var ran []int
	w.Enqueue("bad", func(context.Context, dbgen.DBTX) error { return &pgconn.PgError{Code: "23505"} })
	w.Enqueue("next", func(context.Context, dbgen.DBTX) error { ran = append(ran, 2); return nil })
	if err := w.Flush(t.Context(), true); err != nil {
		t.Fatalf("Flush err = %v, want nil (data error is logged and skipped)", err)
	}
	if !slices.Equal(ran, []int{2}) || w.Backlog() != 0 {
		t.Errorf("ran = %v backlog = %d, want [2] and 0", ran, w.Backlog())
	}
}

// Review focus: Postgres is down during the batch. Nothing queued is lost and
// everything is written exactly once when the database comes back.
func TestDBDownThenBack(t *testing.T) {
	_, good := newWriter(t) // migrated database with the unit
	cfg := good.Config().Copy()
	var down atomic.Bool
	down.Store(true)
	cfg.BeforeConnect = func(_ context.Context, cc *pgx.ConnConfig) error {
		if down.Load() {
			cc.Host, cc.Port = "127.0.0.1", 1 // nothing listens there: connection refused
			cc.Fallbacks = nil
		}
		return nil
	}
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	w := dbwriter.New(pool, newLog())

	jobRan := 0
	w.Enqueue("note", func(ctx context.Context, db dbgen.DBTX) error {
		_, err := db.Exec(ctx, `INSERT INTO telemetry (unit_id, ts, geom, speed_kmh) VALUES ($1, $2, ST_SetSRID(ST_MakePoint(1, 1), 4326), 1)`,
			unitID, t0.Add(-time.Hour))
		if err == nil {
			jobRan++
		}
		return err
	})
	for _, r := range telemetryRows(10) {
		w.AddTelemetry(r)
	}
	w.AddFuel(unitID, t0.UnixMilli(), fuelOf(2, 0, 2, 5, 0, 0, 5, 10))

	for range 2 { // retried while down: the queue is kept
		if err := w.Flush(t.Context(), true); !dbwriter.IsTransient(err) {
			t.Fatalf("Flush err = %v, want a transient error", err)
		}
	}
	if got := count(t, good, "telemetry"); got != 0 {
		t.Fatalf("telemetry rows while down = %d, want 0", got)
	}
	if w.Backlog() != 11 {
		t.Errorf("Backlog = %d, want 11 (1 job + 10 rows)", w.Backlog())
	}

	down.Store(false)
	if err := w.Flush(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if got := count(t, good, "telemetry"); got != 11 || jobRan != 1 {
		t.Errorf("telemetry = %d, job runs = %d, want 11 and 1", got, jobRan)
	}
	var in float64
	if err := good.QueryRow(t.Context(), `SELECT fuel_in_l FROM fuel_hourly`).Scan(&in); err != nil || in != 2 {
		t.Errorf("fuel_in_l = %v (%v), want 2 written once", in, err)
	}
	if w.Backlog() != 0 {
		t.Errorf("Backlog = %d, want 0", w.Backlog())
	}
}

// A job slower than the statement timeout is aborted by the server, so nothing it did is committed
// and a retry cannot double it. The error is transient and the job stays queued.
func TestSlowJobAbortedServerSide(t *testing.T) {
	w, pool := newWriter(t)
	w.SetStatementTimeout(300 * time.Millisecond)
	w.Enqueue("slow", func(ctx context.Context, db dbgen.DBTX) error {
		if _, err := db.Exec(ctx, `INSERT INTO telemetry (unit_id, ts, geom, speed_kmh) VALUES ($1, $2, ST_SetSRID(ST_MakePoint(1, 1), 4326), 1)`,
			unitID, t0); err != nil {
			return err
		}
		_, err := db.Exec(ctx, `SELECT pg_sleep(5)`)
		return err
	})
	start := time.Now()
	err := w.Flush(t.Context(), true)
	if !dbwriter.IsTransient(err) {
		t.Fatalf("Flush err = %v, want a transient error (57014)", err)
	}
	if time.Since(start) > 4*time.Second {
		t.Errorf("Flush took %v, the server should have aborted after 300 ms", time.Since(start))
	}
	if got := count(t, pool, "telemetry"); got != 0 {
		t.Errorf("telemetry rows = %d, want 0 (the aborted job must not be committed)", got)
	}
	if w.Backlog() != 1 {
		t.Errorf("Backlog = %d, want 1", w.Backlog())
	}
}

// Same guarantee for the additive fuel upsert: blocked by a table lock, aborted by the server,
// totals kept; written once when the lock is gone.
func TestFuelUpsertAbortedServerSide(t *testing.T) {
	w, pool := newWriter(t)
	w.SetStatementTimeout(300 * time.Millisecond)
	w.AddFuel(unitID, t0.UnixMilli(), fuelOf(2, 0, 2, 5, 0, 0, 5, 10))

	lock, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lock.Rollback(context.WithoutCancel(t.Context())) })
	if _, err := lock.Exec(t.Context(), `LOCK TABLE fuel_hourly IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	if err := w.Flush(t.Context(), true); !dbwriter.IsTransient(err) {
		t.Fatalf("Flush err = %v, want a transient error (57014)", err)
	}
	if err := lock.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := w.Flush(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	var in float64
	if err := pool.QueryRow(t.Context(), `SELECT fuel_in_l FROM fuel_hourly`).Scan(&in); err != nil || in != 2 {
		t.Errorf("fuel_in_l = %v (%v), want 2 written once", in, err)
	}
}

// A closed pool must keep the queue (the caller retries), never drop the job as a data error.
func TestClosedPoolKeepsQueue(t *testing.T) {
	w, pool := newWriter(t)
	ran := 0
	w.Enqueue("job", func(context.Context, dbgen.DBTX) error { ran++; return nil })
	w.AddTelemetry(telemetryRows(1)[0])
	pool.Close()
	if err := w.Flush(t.Context(), true); !dbwriter.IsTransient(err) {
		t.Fatalf("Flush err = %v, want a transient error", err)
	}
	if w.Backlog() != 2 || ran != 0 {
		t.Errorf("Backlog = %d, ran = %d, want 2 and 0", w.Backlog(), ran)
	}
}

type retryableErr struct{}

func (retryableErr) Error() string     { return "not sent" }
func (retryableErr) SafeToRetry() bool { return true }

func TestIsTransient(t *testing.T) {
	dnsErr := &net.DNSError{Err: "no such host", IsTemporary: true}
	dial := func(errno syscall.Errno) error {
		return fmt.Errorf("failed to connect: %w", &net.OpError{Op: "dial", Err: os.NewSyscallError("connect", errno)})
	}
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"connection exception 08006", &pgconn.PgError{Code: "08006"}, true},
		{"serialization failure", &pgconn.PgError{Code: "40001"}, true},
		{"deadlock", &pgconn.PgError{Code: "40P01"}, true},
		{"too many connections", &pgconn.PgError{Code: "53300"}, true},
		{"admin shutdown", &pgconn.PgError{Code: "57P01"}, true},
		{"cannot connect now", &pgconn.PgError{Code: "57P03"}, true},
		{"connection refused", dial(syscall.ECONNREFUSED), true},
		{"connection reset", dial(syscall.ECONNRESET), true},
		{"timed out", dial(syscall.ETIMEDOUT), true},
		{"broken pipe", dial(syscall.EPIPE), true},
		{"dns failure", fmt.Errorf("lookup: %w", dnsErr), true},
		{"server closed connection", fmt.Errorf("read: %w", io.ErrUnexpectedEOF), true},
		{"eof", io.EOF, true},
		{"deadline exceeded", fmt.Errorf("query: %w", context.DeadlineExceeded), true},
		{"read only transaction (failover)", &pgconn.PgError{Code: "25006"}, true},
		{"statement timeout 57014", &pgconn.PgError{Code: "57014"}, true},
		{"safe to retry", fmt.Errorf("send: %w", retryableErr{}), true},
		{"conn closed", fmt.Errorf("exec: %w", pgconn.ErrConnClosed), true},
		{"pool closed", fmt.Errorf("acquire: %w", puddle.ErrClosedPool), true},
		{"unique violation", &pgconn.PgError{Code: "23505"}, false},
		{"numeric out of range", &pgconn.PgError{Code: "22003"}, false},
		{"syntax error", &pgconn.PgError{Code: "42601"}, false},
		{"canceled", context.Canceled, false},
		{"plain error", errors.New("boom"), false},
		{"nil", nil, false},
	}
	for _, c := range cases {
		if got := dbwriter.IsTransient(c.err); got != c.want {
			t.Errorf("%s: IsTransient = %v, want %v", c.name, got, c.want)
		}
	}
}
