package worker

// Runtime tests (Task 18): the stream loop, timers, manual clock and advisory lock with real Postgres (a fresh
// database with the bka fixture per test) and Redis. They use Redis DB 14, not the shared DB 15, because they read
// and write the real stream and key names; pub/sub is global, so published events also reach other subscribers.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/dbwriter"
	"github.com/perspective-team/fms-be/internal/detect"
	"github.com/perspective-team/fms-be/internal/geo"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/realtime"
)

const runtimeRedisDB = 14

// runtimeRedis is a client on Redis DB 14, emptied before and after the test, with a recorder that records PUBLISH
// and still sends it.
func runtimeRedis(t *testing.T) (*redis.Client, *passRecorder) {
	t.Helper()
	testenv.Redis(t) // skips without TEST_REDIS_URL
	opts, err := redis.ParseURL(os.Getenv("TEST_REDIS_URL"))
	if err != nil {
		t.Fatal(err)
	}
	opts.DB = runtimeRedisDB
	rdb := redis.NewClient(opts)
	rec := &passRecorder{}
	rdb.AddHook(rec)
	if err := rdb.FlushDB(t.Context()).Err(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = rdb.FlushDB(context.Background()).Err()
		_ = rdb.Close()
	})
	return rdb, rec
}

// passRecorder records single PUBLISH commands (not the ones in pipelines) and sends them on.
type passRecorder struct {
	mu   sync.Mutex
	pubs []pub
}

func (r *passRecorder) DialHook(next redis.DialHook) redis.DialHook { return next }

func (r *passRecorder) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}

func (r *passRecorder) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		if args := cmd.Args(); len(args) == 3 && strings.EqualFold(toStr(args[0]), "publish") {
			r.mu.Lock()
			r.pubs = append(r.pubs, pub{toStr(args[1]), toStr(args[2])})
			r.mu.Unlock()
		}
		return next(ctx, cmd)
	}
}

func toStr(v any) string {
	if b, ok := v.([]byte); ok {
		return string(b)
	}
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func (r *passRecorder) all() []pub {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]pub{}, r.pubs...)
}

// syncBuffer is a log sink safe for the worker goroutines.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type runEnv struct {
	pool *pgxpool.Pool
	url  string
	rdb  *redis.Client
	rec  *passRecorder
	// crashAfter is RunConfig.CrashAfterFlush of the next start
	crashAfter int
}

func newRunEnv(t *testing.T) *runEnv {
	t.Helper()
	rdb, rec := runtimeRedis(t)
	pool := loadBka(t)
	return &runEnv{pool: pool, url: pool.Config().ConnString(), rdb: rdb, rec: rec}
}

type running struct {
	cancel context.CancelFunc
	done   chan error
	logs   *syncBuffer
}

// start runs the worker on a manual clock at tLate (timers only fire on `advance`, none is sent here).
func (e *runEnv) start(t *testing.T, h testHooks) *running {
	t.Helper()
	return e.startWith(t, func(*running) testHooks { return h })
}

// startWith builds the hooks once the run exists, so a hook can cancel its own run.
func (e *runEnv) startWith(t *testing.T, hooks func(r *running) testHooks) *running {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	logs := &syncBuffer{}
	r := &running{cancel: cancel, done: make(chan error, 1), logs: logs}
	h := hooks(r)
	cfg := RunConfig{
		DatabaseURL: e.url, Pool: e.pool, Redis: e.rdb, Clock: NewManualClock(tLate, strings.NewReader(""), io.Discard),
		Log: slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})), Consumer: "worker-1",
		LockRetry: 200 * time.Millisecond, RetentionDays: 3, SaveIntervalS: 5, Site: migratetest.Site,
		CrashAfterFlush: e.crashAfter, hooks: h,
	}
	go func() { r.done <- Run(ctx, cfg) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-r.done:
			_ = err // the test already checked the error it cares about
		case <-time.After(30 * time.Second):
			t.Error("worker did not stop")
		}
	})
	return r
}

// stop cancels the worker and returns Run's error.
func (r *running) stop(t *testing.T) error {
	t.Helper()
	r.cancel()
	return r.wait(t, 30*time.Second)
}

func (r *running) wait(t *testing.T, d time.Duration) error {
	t.Helper()
	select {
	case err := <-r.done:
		r.done <- err // the cleanup reads it again
		return err
	case <-time.After(d):
		t.Fatalf("worker did not return within %v; log:\n%s", d, r.logs.String())
		return nil
	}
}

func eventually(t *testing.T, what string, logs *syncBuffer, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for !fn() {
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting for %s; log:\n%s", what, logs.String())
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (e *runEnv) pending(t *testing.T, stream string) int64 {
	t.Helper()
	p, err := e.rdb.XPending(t.Context(), stream, realtime.GroupWorker).Result()
	if err != nil {
		t.Fatal(err)
	}
	return p.Count
}

func (e *runEnv) hasState(t *testing.T) bool {
	t.Helper()
	n, err := e.rdb.Exists(t.Context(), realtime.KeyWorkerState).Result()
	if err != nil {
		t.Fatal(err)
	}
	return n == 1
}

func (e *runEnv) count(t *testing.T, q string, args ...any) int {
	t.Helper()
	var n int
	if err := e.pool.QueryRow(t.Context(), q, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return n
}

func (e *runEnv) groups(t *testing.T) {
	t.Helper()
	for _, s := range []string{realtime.StreamTelemetryRaw, realtime.StreamOps} {
		if err := e.rdb.XGroupCreateMkStream(t.Context(), s, realtime.GroupWorker, "$").Err(); err != nil {
			t.Fatal(err)
		}
	}
}

func (e *runEnv) xadd(t *testing.T, stream, body string) string {
	t.Helper()
	id, err := e.rdb.XAdd(t.Context(), &redis.XAddArgs{Stream: stream, Values: []any{realtime.StreamDataField, body}}).Result()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (e *runEnv) simClock(t *testing.T, ms int64) {
	t.Helper()
	if err := e.rdb.HSet(t.Context(), realtime.KeySimClock, "simTime", isoMs(ms)).Err(); err != nil {
		t.Fatal(err)
	}
}

func tlmJSON(t *testing.T, unitID string, ms int64, mod func(x *realtime.Telemetry)) string {
	t.Helper()
	return mustJSON(t, tlm(unitID, ms, func(x *realtime.Telemetry) {
		x.Lon, x.Lat = geo.SiteOrigin[0], geo.SiteOrigin[1]
		if mod != nil {
			mod(x)
		}
	}))
}

// TestManualClockOrder: due callbacks run in due order, ties in registration order, each at its own due instant; the
// continuations run after all steps at the target, in step order; then the clock replies ok <target>.
func TestManualClockOrder(t *testing.T) {
	var reply bytes.Buffer
	c := NewManualClock(1_000_000, strings.NewReader("advance 10000\nnope\n"), &reply)
	var got []string
	rec := func(name string) func(context.Context) {
		return func(ctx context.Context) {
			got = append(got, name+"@"+strconv.FormatInt(c.NowMs()-1_000_000, 10))
			if name == "10s" {
				later(ctx, func(context.Context) {
					got = append(got, "10s-cont@"+strconv.FormatInt(c.NowMs()-1_000_000, 10))
				})
			}
		}
	}
	c.Every(time.Second, "1s", rec("1s"))
	c.Every(5*time.Second, "5s", rec("5s"))
	c.Every(10*time.Second, "10s", rec("10s"))
	mc, ok := c.(*manualClock)
	if !ok {
		t.Fatal("NewManualClock is not a *manualClock")
	}
	flushed := 0
	mc.beforeReply = func(context.Context) { flushed++ }
	c.start(t.Context())
	for range 2 {
		select {
		case task := <-c.tasks():
			task(t.Context())
		case <-time.After(5 * time.Second):
			t.Fatal("no clock task")
		}
	}
	want := []string{
		"1s@1000", "1s@2000", "1s@3000", "1s@4000", "1s@5000", "5s@5000", "1s@6000", "1s@7000", "1s@8000",
		"1s@9000", "1s@10000", "5s@10000", "10s@10000", "10s-cont@10000",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("order\n got %v\nwant %v", got, want)
	}
	if reply.String() != "ok 1010000\nerror perintah tidak dikenal: nope\n" || flushed != 1 {
		t.Errorf("reply %q, flushed %d", reply.String(), flushed)
	}
}

// TestSimNowFallback: the sim clock when valid, else the wall clock; proc.Now wins when it is ahead.
func TestSimNowFallback(t *testing.T) {
	rdb, _ := runtimeRedis(t)
	ctx := t.Context()
	r := &runtime{rdb: rdb, clk: NewManualClock(tLate, strings.NewReader(""), io.Discard), proc: &Processor{}}
	check := func(name string, want int64) {
		t.Helper()
		got, err := r.simNow(ctx)
		if err != nil || got != want {
			t.Errorf("%s: simNow = %d, %v; want %d", name, got, err, want)
		}
	}
	check("no sim:clock", tLate)
	rdb.HSet(ctx, realtime.KeySimClock, "simTime", "garbage")
	check("garbage", tLate)
	site, err := r.siteClock(ctx)
	if err != nil || site != tLate {
		t.Errorf("siteClock garbage = %d, %v", site, err)
	}
	rdb.HSet(ctx, realtime.KeySimClock, "simTime", isoMs(tLate-60_000))
	check("sim behind wall", tLate-60_000)
	rdb.HSet(ctx, realtime.KeySimClock, "simTime", "2027-06-02T00:10:00.123456Z")
	check("sim 6 digits", tLate+600_123)
	r.proc.Now = tLate + 3_600_000
	check("proc.Now ahead", tLate+3_600_000)
	rdb.HSet(ctx, realtime.KeySimClock, "simTime", isoMs(tLate-60_000))
	if site, err := r.siteClock(ctx); err != nil || site != tLate {
		t.Errorf("siteClock = %d, %v; want wall %d (proc.Now ignored)", site, err, tLate)
	}
}

// TestBadEntriesAcked: broken entries are ACKed with the good ones and never block the stream.
func TestBadEntriesAcked(t *testing.T) {
	e := newRunEnv(t)
	ctx := t.Context()
	e.simClock(t, tLate)
	e.groups(t)
	// a pending entry whose body was trimmed away comes back as null
	gone := e.xadd(t, realtime.StreamTelemetryRaw, tlmJSON(t, "DT-103", tLate, nil))
	if err := e.rdb.XReadGroup(ctx, &redis.XReadGroupArgs{
		Group: realtime.GroupWorker, Consumer: "worker-1", Streams: []string{realtime.StreamTelemetryRaw, ">"}, Count: 1,
	}).Err(); err != nil {
		t.Fatal(err)
	}
	ms, seq, _ := strings.Cut(gone, "-")
	n, _ := strconv.Atoi(seq)
	if err := e.rdb.XTrimMinID(ctx, realtime.StreamTelemetryRaw, ms+"-"+strconv.Itoa(n+1)).Err(); err != nil {
		t.Fatal(err)
	}
	e.xadd(t, realtime.StreamTelemetryRaw, "{oops")
	e.xadd(t, realtime.StreamTelemetryRaw, `{"v":1,"unitId":"DT-104"}`)
	good := strings.Replace(tlmJSON(t, "DT-104", tLate+1000, nil), isoMs(tLate+1000), "2027-06-02T00:00:01.123456Z", 1)
	e.xadd(t, realtime.StreamTelemetryRaw, good)
	e.xadd(t, realtime.StreamTelemetryRaw, tlmJSON(t, "DT-105", tLate+16*60_000, nil))
	e.xadd(t, realtime.StreamOps, `{"type":"nope","ts":"`+isoMs(tLate)+`","actor":"a"}`)
	r := e.start(t, testHooks{})
	eventually(t, "all entries ACKed", r.logs, func() bool {
		return e.pending(t, realtime.StreamTelemetryRaw) == 0 && e.pending(t, realtime.StreamOps) == 0 && e.hasState(t) &&
			e.count(t, `SELECT count(*) FROM telemetry WHERE unit_id = 'DT-104'`) == 1
	})
	var ts time.Time
	if err := e.pool.QueryRow(ctx, `SELECT ts FROM telemetry WHERE unit_id = 'DT-104'`).Scan(&ts); err != nil {
		t.Fatal(err)
	}
	if ts.UnixMilli() != tLate+1123 {
		t.Errorf("telemetry ts %v, want truncated to .123", ts)
	}
	if n := e.count(t, `SELECT count(*) FROM telemetry WHERE unit_id IN ('DT-103', 'DT-105')`); n != 0 {
		t.Errorf("trimmed or future entries written: %d rows", n)
	}
	info, err := e.rdb.XInfoGroups(ctx, realtime.StreamTelemetryRaw).Result()
	if err != nil || len(info) != 1 || info[0].Lag != 0 {
		t.Errorf("group info %+v, %v", info, err)
	}
	if err := r.stop(t); err != nil {
		t.Errorf("Run = %v", err)
	}
	if !strings.Contains(r.logs.String(), "pesan tidak valid dilewati") {
		t.Errorf("no bad-entry warning in log:\n%s", r.logs.String())
	}
}

// crashScenario adds one DT-106 sample whose interpretation books a cycle and starts an idle period.
func crashScenario(t *testing.T, e *runEnv) testHooks {
	t.Helper()
	end := tLate + 600_000
	e.simClock(t, end)
	e.groups(t)
	out := interpretation(end, geo.XY{})
	out.Cycle = &cycleRecord{
		Status: cycleValid, LoadGeofenceID: ptr("GF-LZ-01"), DumpGeofenceID: ptr("GF-DZ-T1"),
		MaterialCode: ptr("OB"), LoadEndAt: end - 300_000, DumpEndAt: end, MeasuredPayload: ptr(91.256),
	}
	out.Idle = &detect.IdleSignal{Kind: detect.IdleStart, Since: end - 660_000}
	e.xadd(t, realtime.StreamTelemetryRaw, tlmJSON(t, "DT-106", end, nil))
	return testHooks{processor: func(p *Processor) {
		p.it = &stubInterp{out: out}
		u := p.units["DT-106"]
		u.OpStatus, u.OpSince, u.LastTs = mining.StatusOperating, 0, 0
	}}
}

func decodedState(t *testing.T, e *runEnv) map[string]any {
	t.Helper()
	raw, err := e.rdb.Get(t.Context(), realtime.KeyWorkerState).Result()
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func cycleEvents(pubs []pub) int { return len(events(pubs, "cycle")) }

// idleSinceQ counts the scenario's idle alerts (the fixture has older ones of DT-106).
const idleSinceQ = `SELECT count(*) FROM alert WHERE type = 'idle' AND unit_id = 'DT-106' AND created_at >= $1`

// runToState runs the scenario once without a crash and returns the checkpointed state.
func runToState(t *testing.T) map[string]any {
	t.Helper()
	ref := newRunEnv(t)
	rr := ref.start(t, crashScenario(t, ref))
	eventually(t, "reference batch", rr.logs, func() bool {
		return ref.pending(t, realtime.StreamTelemetryRaw) == 0 && ref.hasState(t)
	})
	if err := rr.stop(t); err != nil {
		t.Fatal(err)
	}
	if n := ref.count(t, idleSinceQ, time.UnixMilli(tLate)); n != 1 {
		t.Errorf("reference idle alerts = %d", n)
	}
	return decodedState(t, ref)
}

// withoutReplayDrift drops DT-106 rit and lastCycleId. Old behaviour (task 16 report): a replayed cycle counts rit
// twice and leaves lastCycleId unset.
func withoutReplayDrift(m map[string]any) {
	for _, u := range m["units"].([]any) {
		if um := u.(map[string]any); um["id"] == "DT-106" {
			delete(um, "rit")
			delete(um, "lastCycleId")
		}
	}
}

// TestPendingReplayAfterCrash: a crash after the DB flush and before the MULTI replays the batch from id 0 on restart.
func TestPendingReplayAfterCrash(t *testing.T) {
	want := runToState(t)

	e := newRunEnv(t)
	h := crashScenario(t, e)
	crashed := e.startWith(t, func(r *running) testHooks {
		crash := h
		crash.afterFlush = func(n int) {
			if n > 0 {
				r.cancel()
			}
		}
		return crash
	})
	if err := crashed.wait(t, 30*time.Second); err != nil {
		t.Fatalf("crashed run = %v", err)
	}
	if e.pending(t, realtime.StreamTelemetryRaw) != 1 || e.hasState(t) {
		t.Fatalf("after crash: pending %d, state %v; want 1 pending entry and no state", e.pending(t, realtime.StreamTelemetryRaw), e.hasState(t))
	}
	if n := cycleEvents(e.rec.all()); n != 1 {
		t.Fatalf("cycle events before restart = %d", n)
	}
	again := e.start(t, h)
	eventually(t, "replayed batch", again.logs, func() bool {
		return e.pending(t, realtime.StreamTelemetryRaw) == 0 && e.hasState(t)
	})
	if err := again.stop(t); err != nil {
		t.Fatal(err)
	}
	// the fixture has older cycles and alerts of DT-106: only the ones of this scenario (after tLate) count
	after := time.UnixMilli(tLate)
	if c, tl := e.count(t, `SELECT count(*) FROM cycle WHERE unit_id = 'DT-106' AND dump_end_at >= $1`, after),
		e.count(t, `SELECT count(*) FROM telemetry WHERE unit_id = 'DT-106'`); c != 1 || tl != 1 {
		t.Errorf("cycle rows %d, telemetry rows %d; want 1 and 1", c, tl)
	}
	if n := cycleEvents(e.rec.all()); n != 1 {
		t.Errorf("cycle events = %d, want 1 (none for the replayed row)", n)
	}
	// Q-P3-4 (fixed, the old worker wrote it twice): the replayed idle alert hits the dedupe key, no row, no publish
	if n := e.count(t, idleSinceQ, after); n != 1 {
		t.Errorf("idle alerts = %d, want 1 (no duplicate after replay)", n)
	}
	if n := len(events(e.rec.all(), "alert")); n != 1 {
		t.Errorf("alert events = %d, want 1 (none for the replayed alert)", n)
	}
	got := decodedState(t, e)
	withoutReplayDrift(got)
	withoutReplayDrift(want)
	if !reflect.DeepEqual(got, want) {
		gb, _ := json.Marshal(got)
		wb, _ := json.Marshal(want)
		t.Errorf("state after replay differs from a run without crash:\n%s\n%s", gb, wb)
	}
}

// TestCrashAfterFlush: CrashAfterFlush 2 stops Run right after the DB flush of the second non-empty batch (empty reads
// do not count), before its MULTI: no ACK, no new worker:state. A restart without it replays the batch from id 0.
func TestCrashAfterFlush(t *testing.T) {
	e := newRunEnv(t)
	e.simClock(t, tLate)
	e.groups(t)
	e.crashAfter = 2
	e.xadd(t, realtime.StreamTelemetryRaw, tlmJSON(t, "DT-104", tLate, nil))
	r := e.start(t, testHooks{})
	eventually(t, "first batch checkpointed", r.logs, func() bool {
		return e.pending(t, realtime.StreamTelemetryRaw) == 0 && e.hasState(t) &&
			e.count(t, `SELECT count(*) FROM telemetry WHERE unit_id = 'DT-104'`) == 1
	})
	time.Sleep(1500 * time.Millisecond) // at least one empty read (BLOCK 1000) is committed and must not count
	before, err := e.rdb.Get(t.Context(), realtime.KeyWorkerState).Result()
	if err != nil {
		t.Fatal(err)
	}
	e.xadd(t, realtime.StreamTelemetryRaw, tlmJSON(t, "DT-105", tLate+1000, nil))
	if err := r.wait(t, 30*time.Second); !errors.Is(err, ErrCrashAfterFlush) {
		t.Fatalf("Run = %v, want ErrCrashAfterFlush; log:\n%s", err, r.logs.String())
	}
	if n := e.count(t, `SELECT count(*) FROM telemetry WHERE unit_id = 'DT-105'`); n != 1 {
		t.Errorf("DT-105 telemetry rows = %d, want 1 (flushed before the crash)", n)
	}
	if p := e.pending(t, realtime.StreamTelemetryRaw); p != 1 {
		t.Errorf("pending = %d, want 1 (no XACK)", p)
	}
	if after, _ := e.rdb.Get(t.Context(), realtime.KeyWorkerState).Result(); after != before {
		t.Error("worker:state changed by the crashed batch")
	}
	e.crashAfter = 0
	again := e.start(t, testHooks{})
	eventually(t, "replayed batch", again.logs, func() bool {
		s, _ := e.rdb.Get(t.Context(), realtime.KeyWorkerState).Result()
		return e.pending(t, realtime.StreamTelemetryRaw) == 0 && s != before
	})
	if err := again.stop(t); err != nil {
		t.Fatal(err)
	}
}

// TestFlushRetryNoAck: a flush that loses its connection is retried; nothing is ACKed before it succeeds.
func TestFlushRetryNoAck(t *testing.T) {
	e := newRunEnv(t)
	e.simClock(t, tLate)
	e.groups(t)
	admin := migratetest.Admin(t, e.pool)
	var proc *Processor
	killed := 0
	var pendingOnRetry int64 = -1
	h := testHooks{
		processor: func(p *Processor) { proc = p },
		beforeFlush: func(attempt int) {
			if attempt == 1 {
				pendingOnRetry = e.pending(t, realtime.StreamTelemetryRaw)
			}
			if attempt != 0 || proc.w.Backlog() == 0 {
				return
			}
			// a job queued behind the batch's jobs kills its own connection: the worker pool loses a backend mid-flush,
			// before the telemetry batch is written
			proc.w.Enqueue("kill", func(ctx context.Context, db dbwriter.DB) error {
				if killed > 0 {
					return nil
				}
				killed++
				var pid int
				if err := db.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
					return err
				}
				if _, err := admin.Exec(ctx, `SELECT pg_terminate_backend($1)`, pid); err != nil {
					return err
				}
				return db.QueryRow(ctx, `SELECT 1`).Scan(&pid) // the connection is gone
			})
		},
	}
	e.xadd(t, realtime.StreamTelemetryRaw, tlmJSON(t, "DT-104", tLate, nil))
	r := e.start(t, h)
	eventually(t, "flush retried and ACKed", r.logs, func() bool {
		return e.pending(t, realtime.StreamTelemetryRaw) == 0 && e.count(t, `SELECT count(*) FROM telemetry WHERE unit_id = 'DT-104'`) == 1
	})
	if err := r.stop(t); err != nil {
		t.Fatal(err)
	}
	if killed != 1 || pendingOnRetry != 1 {
		t.Errorf("killed %d, pending at retry %d; want 1 and 1 (no XACK before the flush succeeds)", killed, pendingOnRetry)
	}
	if !strings.Contains(r.logs.String(), "DB tidak bisa ditulis, dicoba lagi") ||
		!strings.Contains(r.logs.String(), "DB tersambung lagi") {
		t.Errorf("retry not logged:\n%s", r.logs.String())
	}
}

// TestStandbyTakeover: a second worker on the same database waits; when the first stops before its ACK, the second
// takes the lock and replays the pending entries under the same consumer name.
func TestStandbyTakeover(t *testing.T) {
	e := newRunEnv(t)
	e.simClock(t, tLate)
	first := e.startWith(t, func(r *running) testHooks {
		return testHooks{afterFlush: func(n int) {
			if n > 0 {
				r.cancel()
			}
		}}
	})
	eventually(t, "first worker ready", first.logs, func() bool { return e.hasState(t) })
	second := e.start(t, testHooks{})
	eventually(t, "second worker standby", second.logs, func() bool { return strings.Contains(second.logs.String(), "standby") })
	e.xadd(t, realtime.StreamTelemetryRaw, tlmJSON(t, "DT-104", tLate, nil))
	if err := first.wait(t, 30*time.Second); err != nil {
		t.Fatalf("first = %v", err)
	}
	eventually(t, "second worker replays", second.logs, func() bool {
		return e.pending(t, realtime.StreamTelemetryRaw) == 0 && strings.Contains(second.logs.String(), "worker siap")
	})
	if n := e.count(t, `SELECT count(*) FROM telemetry WHERE unit_id = 'DT-104'`); n != 1 {
		t.Errorf("telemetry rows = %d", n)
	}
	cons, err := e.rdb.XInfoConsumers(t.Context(), realtime.StreamTelemetryRaw, realtime.GroupWorker).Result()
	if err != nil || len(cons) != 1 || cons[0].Name != "worker-1" {
		t.Errorf("consumers %+v, %v", cons, err)
	}
	if strings.Count(second.logs.String(), "standby") != 1 {
		t.Errorf("standby logged more than once:\n%s", second.logs.String())
	}
	if err := second.stop(t); err != nil {
		t.Error(err)
	}
}

// TestLockLostStops: when the lock connection dies, Run stops with an error.
func TestLockLostStops(t *testing.T) {
	e := newRunEnv(t)
	r := e.start(t, testHooks{})
	eventually(t, "worker ready", r.logs, func() bool { return e.hasState(t) })
	e.killLock(t)
	err := r.wait(t, 10*time.Second)
	if !errors.Is(err, ErrLockLost) {
		t.Errorf("Run = %v, want ErrLockLost", err)
	}
}

func (e *runEnv) killLock(t *testing.T) {
	t.Helper()
	var n int
	if err := migratetest.Admin(t, e.pool).QueryRow(t.Context(), `SELECT count(pg_terminate_backend(pid)) FROM pg_stat_activity
		WHERE datname = current_database() AND application_name = $1`, lockAppName).Scan(&n); err != nil || n != 1 {
		t.Errorf("terminated %d lock connections, %v", n, err)
	}
}

// TestLockLostNoWrites: a lock lost while a batch waits for its flush writes nothing more: no DB row (neither the
// batch flush nor the shutdown flush), no XACK and no new worker:state, so a standby replays the batch alone.
func TestLockLostNoWrites(t *testing.T) {
	e := newRunEnv(t)
	e.simClock(t, tLate)
	e.groups(t)
	var proc *Processor
	h := testHooks{
		processor: func(p *Processor) { proc = p },
		beforeFlush: func(attempt int) {
			if attempt != 0 || proc.w.Backlog() == 0 {
				return
			}
			e.killLock(t)
			time.Sleep(3 * lockPingEvery) // the pinger notices the dead connection
		},
	}
	e.xadd(t, realtime.StreamTelemetryRaw, tlmJSON(t, "DT-104", tLate, nil))
	r := e.start(t, h)
	if err := r.wait(t, 30*time.Second); !errors.Is(err, ErrLockLost) {
		t.Fatalf("Run = %v, want ErrLockLost", err)
	}
	if n := e.count(t, `SELECT count(*) FROM telemetry WHERE unit_id = 'DT-104'`); n != 0 {
		t.Errorf("telemetry rows = %d, want 0 (nothing flushed after the lock was lost)", n)
	}
	if p := e.pending(t, realtime.StreamTelemetryRaw); p != 1 {
		t.Errorf("pending = %d, want 1 (no XACK after the lock was lost)", p)
	}
	if e.hasState(t) {
		t.Error("worker:state written after the lock was lost")
	}
}
