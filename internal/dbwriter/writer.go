// Package dbwriter is the serial DB writer of the worker (port of W:writer.ts): one ordered job queue,
// plus batches for the telemetry trail and the hourly fuel totals. Flush runs before XACK, so a
// stream entry is only acknowledged once everything derived from it is in the database.
//
// A Writer is used from the worker goroutine only (no locks); Flush calls are never concurrent.
package dbwriter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"regexp"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/puddle/v2"

	"github.com/perspective-team/fms-be/internal/jsmath"
)

const (
	telemetryBatchSize = 2000
	fuelFlushEvery     = 10 * time.Second
	opTimeout          = 30 * time.Second // client side: one job or one batch (CLAUDE.md rule 8)
	// Server side, per statement inside a job or fuel transaction: the server aborts (and rolls back) before the
	// client gives up, so nothing commits after the client stopped waiting. A job of several statements can still
	// outlast opTimeout in total; then the client cancels and the connection is dropped, which also rolls back.
	statementTimeout = opTimeout - 5*time.Second
	isoMillis        = "2006-01-02T15:04:05.000Z"
)

// transientCode matches W:writer.ts isTransient: connection exceptions (08), serialization failure,
// deadlock, insufficient resources such as too many connections (53), operator intervention such as
// admin shutdown or "cannot connect now" (57P). Two additions, both intended deviations: 57014 (query
// cancelled, our own statement_timeout) and 25006 (read-only transaction, a failover in progress).
var transientCode = regexp.MustCompile(`^(08|40001|40P01|53|57P|57014|25006)`)

// IsTransient reports whether err is a temporary database problem (connection lost, restart, deadlock,
// server full, timeout). Such a job or batch stays queued and is retried; any other error is logged and skipped.
func IsTransient(err error) bool {
	if err == nil {
		return false
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return transientCode.MatchString(pgErr.Code)
	}
	var dnsErr *net.DNSError
	var netErr net.Error
	switch {
	case errors.Is(err, syscall.ECONNREFUSED), errors.Is(err, syscall.ECONNRESET),
		errors.Is(err, syscall.ETIMEDOUT), errors.Is(err, syscall.EPIPE),
		errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, net.ErrClosed),
		errors.Is(err, context.DeadlineExceeded), errors.As(err, &dnsErr),
		errors.Is(err, pgconn.ErrConnClosed), errors.Is(err, puddle.ErrClosedPool), pgconn.SafeToRetry(err):
		return true
	case errors.As(err, &netErr):
		return netErr.Timeout()
	}
	return false
}

// TelemetryRow is one GPS trail sample (the old addTelemetry row).
type TelemetryRow struct {
	UnitID                string
	TS                    time.Time
	Lon, Lat              float64
	SpeedKmh, HeadingDeg  float64
	Ignition              bool
	FuelInLph, FuelOutLph *float64
	FuelTotalL            *float64
	Payload, Hm           *float64
}

// FuelAgg is the fuel and engine time of one sample, summed per unit and hour.
type FuelAgg struct {
	InL, OutL, UsedL, EngineS, IdleS, IdleFuelL, WorkingS, DistanceM float64
}

// JobStat counts the runs of one job name and their total time.
type JobStat struct {
	N     int
	Total time.Duration
}

type namedJob struct {
	name string
	run  Job
}

type fuelKey struct {
	unitID string
	hour   int64
}

// fuelQueue keeps insertion order like a JS Map.
type fuelQueue struct {
	keys []fuelKey
	agg  map[fuelKey]FuelAgg
}

func newFuelQueue() fuelQueue { return fuelQueue{agg: map[fuelKey]FuelAgg{}} }

func (q *fuelQueue) add(k fuelKey, d FuelAgg) {
	cur, ok := q.agg[k]
	if !ok {
		q.keys = append(q.keys, k)
		q.agg[k] = d
		return
	}
	cur.InL += d.InL
	cur.OutL += d.OutL
	cur.UsedL += d.UsedL
	cur.EngineS += d.EngineS
	cur.IdleS += d.IdleS
	cur.IdleFuelL += d.IdleFuelL
	cur.WorkingS += d.WorkingS
	cur.DistanceM += d.DistanceM
	q.agg[k] = cur
}

// Writer is the serial DB writer.
type Writer struct {
	pool        *pgxpool.Pool
	log         *slog.Logger
	stmtTimeout time.Duration

	jobs          []namedJob
	telemetry     []TelemetryRow
	fuel          fuelQueue
	lastFuelFlush time.Time
	stats         map[string]JobStat
}

// New returns a Writer on pool.
func New(pool *pgxpool.Pool, log *slog.Logger) *Writer {
	return &Writer{pool: pool, log: log, stmtTimeout: statementTimeout, fuel: newFuelQueue(), stats: map[string]JobStat{}}
}

// Enqueue adds a job; jobs run in enqueue order.
func (w *Writer) Enqueue(name string, job Job) { w.jobs = append(w.jobs, namedJob{name, job}) }

// AddTelemetry queues one trail row.
func (w *Writer) AddTelemetry(r TelemetryRow) { w.telemetry = append(w.telemetry, r) }

// AddFuel sums d into the (unit, hour) total. hourStartMs is epoch milliseconds.
func (w *Writer) AddFuel(unitID string, hourStartMs int64, d FuelAgg) {
	w.fuel.add(fuelKey{unitID, hourStartMs}, d)
}

// Backlog is the number of queued jobs and telemetry rows (fuel totals are not counted, like the old writer).
// Memory is unbounded while the database is down (like the old writer): the caller must stop reading the
// stream while Flush keeps failing and Backlog stays high.
func (w *Writer) Backlog() int { return len(w.jobs) + len(w.telemetry) }

// Stats returns the live per-job counters for the progress log. The caller resets them (clear) after logging.
func (w *Writer) Stats() map[string]JobStat { return w.stats }

// Flush runs the queued jobs in order, then the telemetry batches, then the fuel totals (only when force
// is set or the last fuel flush is over 10 s old). A transient error is returned with the failed job or
// batch still queued (nothing after a failed job runs); the caller retries the whole Flush. Other errors
// are logged and the job or batch is dropped. A cancelled ctx returns its error and keeps everything.
func (w *Writer) Flush(ctx context.Context, force bool) error {
	if err := w.flushJobs(ctx); err != nil {
		return err
	}
	if err := w.flushTelemetry(ctx); err != nil {
		return err
	}
	// wall time where TS used Date.now() (the harness clock): no replay effect, since every batch flush and the flush
	// before each `ok` are force=true on both sides, so the DB the harness compares holds the same fuel rows
	if len(w.fuel.keys) > 0 && (force || time.Since(w.lastFuelFlush) > fuelFlushEvery) {
		return w.flushFuel(ctx)
	}
	return nil
}

type deferKey struct{}

type deferred struct{ fns []func() }

// Defer runs fn after the transaction of the running job commits; when the job fails (rolled back, retried or
// dropped) fn is discarded. Fns run in the order deferred. Outside a job (ctx from no job) fn runs at once.
// Jobs use it for their publishes, so events always follow committed data like the old autocommit writer.
func Defer(ctx context.Context, fn func()) {
	if d, ok := ctx.Value(deferKey{}).(*deferred); ok {
		d.fns = append(d.fns, fn)
		return
	}
	fn()
}

// stop reports whether a failed write must stay queued: the error is transient or the caller gave up.
func stop(ctx context.Context, err error) bool {
	return err != nil && (IsTransient(err) || ctx.Err() != nil)
}

func (w *Writer) flushJobs(ctx context.Context) error {
	for len(w.jobs) > 0 {
		j := w.jobs[0]
		start := time.Now()
		opCtx, cancel := context.WithTimeout(ctx, opTimeout)
		d := &deferred{} // per attempt: a failed attempt's fns are dropped, a retry collects its own
		jobCtx := context.WithValue(opCtx, deferKey{}, d)
		err := inTx(opCtx, w.pool, w.stmtTimeout, func(tx DB) error { return j.run(jobCtx, tx) })
		cancel()
		if err == nil {
			for _, fn := range d.fns {
				fn()
			}
		}
		if err != nil {
			if stop(ctx, err) { // per unit order is kept: the failed job stays at the head
				return fmt.Errorf("job %s: %w", j.name, err)
			}
			w.log.Error("gagal menulis DB", "err", err, "job", j.name)
		} else {
			st := w.stats[j.name]
			st.N++
			st.Total += time.Since(start)
			w.stats[j.name] = st
		}
		w.jobs[0] = namedJob{} // let the job closure be collected
		w.jobs = w.jobs[1:]
	}
	return nil
}

type telemetryJSON struct {
	UnitID     string   `json:"unit_id"`
	TS         string   `json:"ts"`
	Lon        float64  `json:"lon"`
	Lat        float64  `json:"lat"`
	SpeedKmh   float64  `json:"speed_kmh"`
	HeadingDeg float64  `json:"heading_deg"`
	Ignition   bool     `json:"ignition"`
	FuelInLph  *float64 `json:"fuel_in_lph"`
	FuelOutLph *float64 `json:"fuel_out_lph"`
	FuelTotalL *float64 `json:"fuel_total_l"`
	Payload    *float64 `json:"payload"`
	Hm         *float64 `json:"hm"`
}

func (w *Writer) flushTelemetry(ctx context.Context) error {
	for len(w.telemetry) > 0 {
		part := w.telemetry[:min(telemetryBatchSize, len(w.telemetry))]
		rows := make([]telemetryJSON, len(part))
		for i, r := range part {
			rows[i] = telemetryJSON{
				UnitID: r.UnitID, TS: r.TS.UTC().Format(isoMillis), Lon: r.Lon, Lat: r.Lat, SpeedKmh: r.SpeedKmh,
				HeadingDeg: jsmath.Round(r.HeadingDeg), Ignition: r.Ignition, FuelInLph: r.FuelInLph,
				FuelOutLph: r.FuelOutLph, FuelTotalL: r.FuelTotalL, Payload: r.Payload, Hm: r.Hm,
			}
		}
		err := w.writeBatch(ctx, rows, func(c context.Context, body json.RawMessage) error {
			return insertTelemetry(c, w.pool, body) // DO NOTHING on conflict: safe to repeat, no transaction needed
		})
		if err != nil {
			if stop(ctx, err) {
				return fmt.Errorf("telemetry batch: %w", err)
			}
			w.log.Error("gagal menyimpan telemetri", "err", err, "rows", len(part))
		}
		w.telemetry = w.telemetry[len(part):]
	}
	return nil
}

type fuelJSON struct {
	UnitID    string  `json:"unit_id"`
	HourStart string  `json:"hour_start"`
	FuelInL   float64 `json:"fuel_in_l"`
	FuelOutL  float64 `json:"fuel_out_l"`
	FuelUsedL float64 `json:"fuel_used_l"`
	EngineS   float64 `json:"engine_s"`
	IdleS     float64 `json:"idle_s"`
	IdleFuelL float64 `json:"idle_fuel_l"`
	WorkingS  float64 `json:"working_s"`
	DistanceM float64 `json:"distance_m"`
}

func (w *Writer) flushFuel(ctx context.Context) error {
	rows := make([]fuelJSON, len(w.fuel.keys))
	for i, k := range w.fuel.keys {
		d := w.fuel.agg[k]
		rows[i] = fuelJSON{
			UnitID: k.unitID, HourStart: time.UnixMilli(k.hour).UTC().Format(isoMillis),
			FuelInL: d.InL, FuelOutL: d.OutL, FuelUsedL: d.UsedL, EngineS: jsmath.Round(d.EngineS),
			IdleS: jsmath.Round(d.IdleS), IdleFuelL: d.IdleFuelL, WorkingS: jsmath.Round(d.WorkingS),
			DistanceM: jsmath.Round(d.DistanceM),
		}
	}
	// The upsert adds, so it must never commit after the client gave up: run it in a transaction
	// the server aborts (statement_timeout) before the client timeout.
	err := w.writeBatch(ctx, rows, func(c context.Context, body json.RawMessage) error {
		return inTx(c, w.pool, w.stmtTimeout, func(tx DB) error { return upsertFuelHourly(c, tx, body) })
	})
	if stop(ctx, err) {
		return fmt.Errorf("fuel batch: %w", err) // not stored: the totals stay queued
	}
	w.fuel = newFuelQueue()
	if err != nil {
		w.log.Error("gagal menyimpan BBM per jam", "err", err)
		return nil
	}
	w.lastFuelFlush = time.Now()
	return nil
}

func (w *Writer) writeBatch(ctx context.Context, rows any, write func(context.Context, json.RawMessage) error) error {
	// Rows hold no NaN or Inf (the stream parser rejects them), so Marshal cannot fail on them.
	body, err := json.Marshal(rows)
	if err != nil {
		return fmt.Errorf("encode batch: %w", err)
	}
	opCtx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	return write(opCtx, body)
}
