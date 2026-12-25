package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/dbwriter"
	"github.com/perspective-team/fms-be/internal/dispatch"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/kpi"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/shift"
	"github.com/perspective-team/fms-be/internal/sitectx"
)

const (
	progressEvery = 15 * time.Second
	loopRetry     = time.Second
	flushMaxWait  = 30 * time.Second
	redisTimeout  = 10 * time.Second
	shutdownFlush = 30 * time.Second
	maxBackoffExp = 5 // 2^5 s already passes flushMaxWait
)

// RunConfig is what Run needs; the caller owns (opens and closes) Pool and Redis.
type RunConfig struct {
	// DatabaseURL opens the advisory lock's own connection.
	DatabaseURL string
	Pool        *pgxpool.Pool
	Redis       *redis.Client
	Clock       Clock
	Log         *slog.Logger
	// Consumer is WORKER_CONSUMER; a standby worker taking over must use the same name to get the pending entries.
	Consumer      string
	LockRetry     time.Duration
	RetentionDays int
	SaveIntervalS float64
	// FixturesDir holds <profile>.sql.gz for the site profile switch; DeveloperPassword is the optional
	// DEVELOPER_PASSWORD the seed uses for the developer account.
	FixturesDir       string
	DeveloperPassword string
	// Site is FMS_SITE: a switch to another profile is refused when it is set.
	Site string
	// CrashAfterFlush is for the replay harness only (cmd/worker allows it with --clock manual); 0 is off. Run returns
	// ErrCrashAfterFlush right after the DB flush of the n-th non-empty batch, before its XACK and worker:state MULTI
	// and without the shutdown flush: a crash in that window.
	CrashAfterFlush int

	hooks testHooks
}

// ErrCrashAfterFlush is Run's result when RunConfig.CrashAfterFlush fired.
var ErrCrashAfterFlush = errors.New("crash buatan setelah flush (--crash-after-flush)")

// testHooks let tests see inside a run; nil fields do nothing.
type testHooks struct {
	processor   func(p *Processor)        // after startup, before the first read
	beforeFlush func(attempt int)         // before each flush of a batch
	afterFlush  func(entries int)         // a batch is in the DB, before its MULTI (entries counts broken ones too)
	rollup      func(ctx context.Context) // replaces the rollup DB work
}

// runtime is the old main.ts closure state. Everything runs on the worker goroutine.
type runtime struct {
	cfg     RunConfig
	pool    *pgxpool.Pool
	rdb     *redis.Client
	clk     Clock
	log     *slog.Logger
	lost    <-chan struct{}
	profile string
	sc      *sitectx.Ctx
	cal     *shift.Calendar
	w       *dbwriter.Writer
	proc    *Processor
	disp    *dispatch.Worker
	kpi     *kpi.Computer
	cmds    <-chan *redis.Message
	bg      chan func() // what offLoop runs back on the worker goroutine

	readID    string
	sentLite  map[string]UnitLite
	sentLive  map[string]string
	fullAt    int64
	rolling   bool
	processed int
	batches   int // non-empty batches flushed, for CrashAfterFlush
	lastLog   int64
	pt        map[string]time.Duration
}

// Run is the worker (W:main.ts): it takes the advisory lock (standby while another worker holds it), starts up,
// then consumes tlm:raw and evt:ops and runs the timers until ctx ends, the lock is lost or a site profile switch
// finished. Pending entries are read again from id 0 at the next start; no state is saved at shutdown.
func Run(ctx context.Context, c RunConfig) error {
	lost, release, err := AcquireLock(ctx, c.DatabaseURL, c.LockRetry, c.Log)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	defer release()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	r := &runtime{
		cfg: c, pool: c.Pool, rdb: c.Redis, clk: c.Clock, log: c.Log, lost: lost, readID: "0", bg: make(chan func()),
		sentLite: map[string]UnitLite{}, sentLive: map[string]string{}, pt: map[string]time.Duration{},
	}
	if err := r.startup(ctx); err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return fmt.Errorf("worker gagal start: %w", err)
	}
	err = r.loop(ctx)
	// after a lost lock the standby owns the DB: the queued jobs are dropped, not flushed; a crash flushes nothing
	if !errors.Is(err, ErrLockLost) && !errors.Is(err, ErrCrashAfterFlush) {
		r.shutdown(ctx)
	}
	return err
}

// isLost is a non-blocking check of the lock.
func (r *runtime) isLost() bool {
	select {
	case <-r.lost:
		return true
	default:
		return false
	}
}

// startup is W:main.ts:59-97 plus the timers and the cmd:worker subscription.
func (r *runtime) startup(ctx context.Context) error {
	r.w = dbwriter.New(r.pool, r.log)
	if err := ensureGroups(ctx, r.rdb); err != nil {
		return err
	}
	// site profile (master data, map, site time zone) before anything that uses shifts or site data
	profile, err := sitectx.ActiveProfile(ctx, r.pool, "")
	if err != nil {
		return err
	}
	r.profile = profile
	if r.sc, err = sitectx.Load(ctx, r.pool, profile); err != nil {
		return err
	}
	loc, err := time.LoadLocation(r.sc.Cfg.Site.Timezone)
	if err != nil {
		return err
	}
	r.log.Info("profil site dimuat", "profile", profile, "tz", r.sc.Cfg.Site.Timezone)
	// the schedule before the first shiftAt; a running simulator reloads it too
	sched, err := LoadScheduleIntoProcess(ctx, r.pool, r.rdb, true)
	if err != nil {
		return err
	}
	cal, err := shift.NewCalendar(sched, loc)
	if err != nil {
		return err
	}
	r.cal = &cal
	r.log.Info("jadwal shift dimuat", "versions", len(sched))
	r.kpi = &kpi.Computer{Log: r.log}
	r.proc = NewProcessor(r.sc, r.pool, r.rdb, r.w, r.cal, Options{
		SaveIntervalS: r.cfg.SaveIntervalS, Log: r.log, ResetTargetShift: r.kpi.ResetTargetShift,
		ReloadSchedule: func(ctx context.Context) error {
			s, err := LoadScheduleIntoProcess(ctx, r.pool, r.rdb, false)
			if err == nil {
				r.cal.Schedule = s
			}
			return err
		},
	})
	saved, err := r.savedState(ctx)
	if err != nil {
		return err
	}
	if err := r.proc.Init(ctx, saved); err != nil {
		return err
	}
	r.disp = dispatch.NewWorker(r.sc, r.pool, r.w, r.proc.Publish, r.statusOf, r.log)
	if err := r.disp.Init(ctx); err != nil {
		return err
	}
	r.proc.SetDispatcher(r.disp)
	s0 := r.cal.At(time.UnixMilli(cmp0(r.proc.Now, r.clk.NowMs())))
	if err := r.proc.LoadRitase(ctx, s0.ShiftDate, string(s0.Code)); err != nil {
		return err
	}
	r.log.Info("worker siap", "units", len(r.proc.UnitStatuses()), "restored", saved != nil)
	if r.cfg.hooks.processor != nil {
		r.cfg.hooks.processor(r.proc)
	}
	r.registerTimers(ctx)
	return r.subscribe(ctx)
}

// cmp0 is JS `a || b` for epoch ms.
func cmp0(a, b int64) int64 {
	if a != 0 {
		return a
	}
	return b
}

// savedState is the worker:state of the last checkpoint; a broken one is logged and ignored (start from the DB).
func (r *runtime) savedState(ctx context.Context) (*State, error) {
	raw, err := r.rdb.Get(ctx, realtime.KeyWorkerState).Result()
	if errors.Is(err, redis.Nil) || (err == nil && raw == "") {
		return nil, nil //nolint:nilnil // no saved state
	}
	if err != nil {
		return nil, err
	}
	var s State
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		r.log.Warn("state worker tersimpan rusak, mulai dari DB", "err", err)
		return nil, nil //nolint:nilnil // broken state: start from the DB
	}
	return &s, nil
}

// statusOf is the dispatch worker's `(id) => proc.units.get(id)?.status`.
func (r *runtime) statusOf(id string) mining.UnitStatus {
	for _, u := range r.proc.UnitStatuses() {
		if u.ID == id {
			return u.Status
		}
	}
	return ""
}

func (r *runtime) shutdown(ctx context.Context) {
	if r.isLost() { // the standby owns the DB now
		return
	}
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownFlush)
	defer cancel()
	if err := r.w.Flush(fctx, true); err != nil {
		r.log.Error("flush saat berhenti gagal", "err", err, "backlog", r.w.Backlog())
	}
}

type readResult struct {
	res []redis.XStream
	err error
}

// reader runs XREADGROUP on its own goroutine, one read per request, so timers keep running during the 1 s block.
func (r *runtime) reader(ctx context.Context, reqs <-chan string, out chan<- readResult) {
	for {
		select {
		case <-ctx.Done():
			return
		case id := <-reqs:
			res, err := readGroup(ctx, r.rdb, r.cfg.Consumer, id)
			select {
			case out <- readResult{res, err}:
			case <-ctx.Done():
				return
			}
		}
	}
}

// loop is the old consume loop with the timers and commands on the same goroutine. A batch is read only after the
// previous one is checkpointed, so a flush that keeps failing also stops the reading.
func (r *runtime) loop(ctx context.Context) error {
	reqs := make(chan string, 1)
	results := make(chan readResult)
	go r.reader(ctx, reqs, results)
	r.lastLog = r.clk.NowMs()
	reqs <- r.readID
	inflight := true
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-r.lost:
			return ErrLockLost
		case t := <-r.clk.tasks():
			if r.isLost() { // select picks at random: the lost lock wins over a due timer
				return ErrLockLost
			}
			t(ctx)
		case done := <-r.bg:
			done()
		case m, open := <-r.cmds:
			if !open { // the subscription closed on shutdown
				r.cmds = nil
				continue
			}
			if cmd, ok := r.parseCommand(m); ok {
				return r.command(ctx, cmd, inflight, results)
			}
		case b := <-results:
			inflight = false
			if err := r.handle(ctx, b); err != nil {
				return err
			}
			if ctx.Err() != nil {
				return nil
			}
			reqs <- r.readID
			inflight = true
		}
	}
}

// command is the old stop() then switchSiteProfile: the running loop iteration finishes before the seed. The wait
// for that read also ends on shutdown or a lost lock (the reader may stop without sending).
func (r *runtime) command(ctx context.Context, cmd realtime.WorkerCommand, inflight bool, results <-chan readResult) error {
	if inflight {
		select {
		case <-ctx.Done():
			return nil
		case <-r.lost:
			return ErrLockLost
		case b := <-results:
			if err := r.handle(ctx, b); err != nil {
				return err
			}
		}
	}
	r.switchSiteProfile(ctx, cmd)
	return nil
}

// handle is one loop iteration (W:main.ts:306-424). It returns only fatal errors (lock lost); the rest is logged
// and retried like the old loop.
func (r *runtime) handle(ctx context.Context, b readResult) error {
	if r.isLost() {
		return ErrLockLost
	}
	if b.err != nil {
		return r.loopError(ctx, b.err)
	}
	start := time.Now()
	n := total(b.res)
	if r.readID == "0" && n == 0 {
		r.readID = ">"
		return nil
	}
	entries, bad := parseEntries(b.res)
	site, err := r.siteClock(ctx)
	if err != nil {
		return r.loopError(ctx, err)
	}
	entries, bad = dropFuture(entries, bad, site+futureToleranceMs)
	r.pt["read"] += time.Since(start)
	if err := r.apply(ctx, entries, n); err != nil {
		return r.loopError(ctx, err)
	}
	return r.commit(ctx, b.res, entries, bad)
}

// dropFuture moves the telemetry stamped after limit (a gateway clock far ahead) to the bad list, ACKed unprocessed.
func dropFuture(entries []entry, bad []ref, limit int64) ([]entry, []ref) {
	kept := entries[:0]
	for _, e := range entries {
		if e.tlm != nil && e.ts > limit {
			bad = append(bad, ref{e.stream, e.id})
			continue
		}
		kept = append(kept, e)
	}
	return kept, bad
}

// apply switches to live mode when caught up and runs the batch through the processor.
func (r *runtime) apply(ctx context.Context, entries []entry, n int) error {
	start := time.Now()
	// per-event UI publishes only once caught up, not while replaying the warm-up buffer
	wasLive := r.proc.Live
	r.proc.Live = r.readID == ">" && n < batchSize/2
	switched := r.proc.Live && !wasLive
	if switched {
		r.log.Debug("worker sudah mengejar data, mode live")
		r.rollupTick(ctx) // its guard and `now` are sync in W:main.ts:348 (before the batch)
	}
	for _, e := range entries {
		if e.tlm != nil {
			r.proc.HandleTelemetry(*e.tlm) //nolint:contextcheck // Task 16 API: jobs carry their own context
		} else if err := r.proc.HandleOps(ctx, e.ops); err != nil {
			return err
		}
	}
	if switched {
		// W:main.ts:347 `void kpiTick()` first awaits simNow (:197), so the batch's sync telemetry (:353) is applied
		// before the KPI is computed, which then overlaps the flush (:360)
		r.kpiTick(ctx)
	}
	r.pt["proc"] += time.Since(start)
	return nil
}

// commit stores everything derived from the batch first (DB down = wait, not drop), then the checkpoint, then trims.
func (r *runtime) commit(ctx context.Context, res []redis.XStream, entries []entry, bad []ref) error {
	start := time.Now()
	if err := r.flushWithRetry(ctx); err != nil {
		if errors.Is(err, ErrLockLost) {
			return err
		}
		return nil // stopping
	}
	if r.cfg.hooks.afterFlush != nil {
		r.cfg.hooks.afterFlush(len(entries) + len(bad))
	}
	if r.crashNow(len(entries) + len(bad)) {
		return ErrCrashAfterFlush
	}
	if ctx.Err() != nil {
		return nil
	}
	r.pt["flush"] += time.Since(start)
	start = time.Now()
	// marshalled here, on the processing goroutine right after Snapshot (no shared maps escape)
	state, err := jsjson.Marshal(r.proc.Snapshot())
	if err != nil {
		return r.loopError(ctx, err)
	}
	// a standby may already replay these entries: no ACK and no state once the lock is gone
	if r.isLost() {
		return ErrLockLost
	}
	if err := checkpoint(ctx, r.rdb, state, entries, bad); err != nil {
		return r.loopError(ctx, err)
	}
	r.pt["ack"] += time.Since(start)
	start = time.Now()
	if err := trim(ctx, r.rdb, res); err != nil {
		return r.loopError(ctx, err)
	}
	r.pt["trim"] += time.Since(start)
	if len(bad) > 0 {
		r.log.Warn("pesan tidak valid dilewati", "count", len(bad))
	}
	r.processed += len(entries)
	return r.progress(ctx)
}

// crashNow counts a flushed batch of n entries; true at the CrashAfterFlush-th non-empty one (empty reads come every
// BLOCK second of real time, so they do not count).
func (r *runtime) crashNow(n int) bool {
	if r.cfg.CrashAfterFlush <= 0 || n == 0 {
		return false
	}
	r.batches++
	return r.batches == r.cfg.CrashAfterFlush
}

// loopError: NOGROUP (streams deleted by a seed) recreates the groups and reads new entries; anything else is
// logged and the loop waits 1 s.
func (r *runtime) loopError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return nil
	}
	if strings.Contains(err.Error(), "NOGROUP") {
		r.log.Debug("stream atau group hilang, group dibuat ulang", "err", err)
		_ = ensureGroups(ctx, r.rdb)
		r.readID = ">"
		return nil
	}
	r.log.Error("loop konsumsi gagal, coba lagi", "err", err)
	if !r.wait(ctx, loopRetry) {
		select {
		case <-r.lost:
			return ErrLockLost
		default:
		}
	}
	return nil
}

// flushWithRetry flushes with backoff 1, 2, 4 ... 30 s, forever while running. It returns ctx's error when stopping
// and ErrLockLost when the lock went away meanwhile.
func (r *runtime) flushWithRetry(ctx context.Context) error {
	for attempt := 0; ; attempt++ {
		if r.cfg.hooks.beforeFlush != nil {
			r.cfg.hooks.beforeFlush(attempt)
		}
		if r.isLost() {
			return ErrLockLost
		}
		err := r.w.Flush(ctx, true)
		if err == nil {
			if attempt > 0 {
				r.log.Info("DB tersambung lagi, tulis tertunda selesai", "attempt", attempt)
			}
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		d := min(flushMaxWait, time.Second<<min(attempt, maxBackoffExp))
		r.log.Error("DB tidak bisa ditulis, dicoba lagi", "err", err, "attempt", attempt, "retryMs", d.Milliseconds(),
			"backlog", r.w.Backlog())
		if !r.wait(ctx, d) && !r.isLost() {
			return ctx.Err()
		}
	}
}

// wait sleeps d while still running clock tasks (the old event loop kept the timers going). False when ctx ended
// or the lock was lost.
func (r *runtime) wait(ctx context.Context, d time.Duration) bool {
	tm := time.NewTimer(d)
	defer tm.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-r.lost:
			return false
		case <-tm.C:
			return true
		case t := <-r.clk.tasks():
			t(ctx)
		case done := <-r.bg:
			done()
		}
	}
}

// progress logs every 15 s (clock time): entries processed, the writer job stats and the time per loop stage, and
// warns when the telemetry stream backlog nears MAXLEN.
func (r *runtime) progress(ctx context.Context) error {
	now := r.clk.NowMs()
	if now-r.lastLog <= progressEvery.Milliseconds() {
		return nil
	}
	r.lastLog = now
	jobs := map[string]string{}
	for k, v := range r.w.Stats() {
		jobs[k] = fmt.Sprintf("%d/%dms", v.N, int64(math.Round(float64(v.Total)/float64(time.Millisecond))))
	}
	clear(r.w.Stats())
	lag, err := r.rdb.XLen(ctx, realtime.StreamTelemetryRaw).Result()
	if err != nil {
		return r.loopError(ctx, err)
	}
	if lag > realtime.StreamMaxLenTelemetryRaw/2 {
		r.log.Warn("worker ketinggalan jauh, telemetri lama bisa terbuang", "lag", lag,
			"maxlen", realtime.StreamMaxLenTelemetryRaw)
	}
	var simTime any
	if r.proc.Now != 0 {
		simTime = jsjson.ISO(time.UnixMilli(r.proc.Now))
	}
	pt := map[string]int64{}
	for k, v := range r.pt {
		pt[k] = v.Milliseconds()
	}
	r.log.Info("progres", "processed", r.processed, "simTime", simTime, "live", r.proc.Live, "jobs", jobs, "pt", pt)
	return nil
}
