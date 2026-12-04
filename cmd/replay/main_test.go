package main

// The restart test drives the harness with fake workers (this test binary re-executed) on Redis DB 13, so it needs
// neither the replay Redis ports nor a database.

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/replay"
)

const (
	fakeEnv     = "REPLAY_FAKE_WORKER" // crash, die or ok
	fakeRedisDB = 13
)

func TestMain(m *testing.M) {
	if mode := os.Getenv(fakeEnv); mode != "" {
		os.Exit(fakeWorker(mode))
	}
	os.Exit(m.Run())
}

// fakeWorker gets ready like the worker (cmd:worker subscription, worker:state), then reads tlm:raw: "crash" and "die"
// read one new entry and exit, "crash" after writing the crash line on fd 4; "ok" reads the pending entries from id 0,
// ACKs them and waits for SIGTERM.
func fakeWorker(mode string) int {
	ctx := context.Background()
	opt, err := redis.ParseURL(os.Getenv("REDIS_URL"))
	if err != nil {
		return 1
	}
	rdb := redis.NewClient(opt)
	sub := rdb.Subscribe(ctx, realtime.ChannelWorkerCommand)
	if _, err := sub.Receive(ctx); err != nil {
		return 1
	}
	if err := rdb.Set(ctx, realtime.KeyWorkerState, "{}", 0).Err(); err != nil {
		return 1
	}
	id := ">"
	if mode == "ok" {
		id = "0"
	}
	res, err := rdb.XReadGroup(ctx, &redis.XReadGroupArgs{
		Group: realtime.GroupWorker, Consumer: "worker-1", Streams: []string{realtime.StreamTelemetryRaw, id}, Block: 10 * time.Second,
	}).Result()
	if err != nil {
		return 1
	}
	switch mode {
	case "crash":
		_, _ = fmt.Fprintln(os.NewFile(4, "reply"), replay.CrashLine)
		return 3
	case "die":
		return 1
	}
	for _, m := range res[0].Messages {
		rdb.XAck(ctx, realtime.StreamTelemetryRaw, realtime.GroupWorker, m.ID)
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM)
	<-sig
	return 0
}

type start struct {
	mode  string
	crash int
	cmd   *exec.Cmd
}

// fakeHarness is a harness on Redis DB 13 whose first worker runs first and every later one runs "ok".
func fakeHarness(t *testing.T, first string, crashAfter int) (*harness, *[]start) {
	t.Helper()
	testenv.Redis(t) // skips without TEST_REDIS_URL
	opts, err := redis.ParseURL(os.Getenv("TEST_REDIS_URL"))
	if err != nil {
		t.Fatal(err)
	}
	opts.DB = fakeRedisDB
	rdb := redis.NewClient(opts)
	if err := rdb.FlushDB(t.Context()).Err(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = rdb.FlushDB(context.Background()).Err()
		_ = rdb.Close()
	})
	for _, s := range []string{realtime.StreamTelemetryRaw, realtime.StreamOps} {
		if err := rdb.XGroupCreateMkStream(t.Context(), s, realtime.GroupWorker, "$").Err(); err != nil {
			t.Fatal(err)
		}
	}
	url := fmt.Sprintf("redis://%s/%d", opts.Addr, fakeRedisDB)
	h := &harness{o: runOpts{side: sideNew, redis: url, crashAfter: crashAfter}, rdb: rdb, feeder: replay.NewFeeder(rdb)}
	var starts []start
	h.workerCmd = func(ctx context.Context, crash int) *exec.Cmd {
		mode := "ok"
		if len(starts) == 0 {
			mode = first
		}
		cmd := exec.CommandContext(ctx, os.Args[0]) //nolint:gosec // the test binary itself
		cmd.Env = append(os.Environ(), fakeEnv+"="+mode, "REDIS_URL="+url)
		starts = append(starts, start{mode: mode, crash: crash, cmd: cmd})
		return cmd
	}
	t.Cleanup(func() {
		if h.worker != nil {
			h.worker.Stop()
		}
	})
	return h, &starts
}

func feedOne(t *testing.T, h *harness) {
	t.Helper()
	if err := h.feeder.Add(t.Context(), replay.Chunk{Entries: []replay.Entry{{Kind: replay.KindTlm, Data: `{"v":1}`}}}); err != nil {
		t.Fatal(err)
	}
}

// TestCrashRestart: the --crash-after-flush worker dies with the crash line; drained starts it once more without
// the flag, its clock where the dead one stopped, and waits until the restart ACKed the pending batch.
func TestCrashRestart(t *testing.T) {
	h, starts := fakeHarness(t, "crash", 2)
	if err := h.launch(t.Context(), 1000, h.o.crashAfter); err != nil {
		t.Fatal(err)
	}
	h.worker.Wall = 61_000 // as after advances
	feedOne(t, h)
	if err := h.drained(t.Context()); err != nil {
		t.Fatalf("drained = %v", err)
	}
	if !h.restarted || len(*starts) != 2 || (*starts)[0].crash != 2 || (*starts)[1].crash != 0 {
		t.Fatalf("restarted %v, starts %+v; want one restart without the crash flag", h.restarted, *starts)
	}
	if h.worker.Alive() != nil || h.worker.Wall != 61_000 {
		t.Errorf("restarted worker alive %v, wall %d; want running at 61000", h.worker.Alive(), h.worker.Wall)
	}
	if !slices.Contains((*starts)[1].cmd.Env, replay.WallStartEnv+"="+strconv.Itoa(61_000)) {
		t.Errorf("restart env has no %s=61000", replay.WallStartEnv)
	}
}

// TestDeathWithoutCrashLine: a worker that dies without the crash line is a failure, never restarted.
func TestDeathWithoutCrashLine(t *testing.T) {
	h, starts := fakeHarness(t, "die", 1)
	if err := h.launch(t.Context(), 1000, h.o.crashAfter); err != nil {
		t.Fatal(err)
	}
	feedOne(t, h)
	err := h.drained(t.Context())
	if err == nil || !strings.Contains(err.Error(), "worker berhenti") || h.restarted || len(*starts) != 1 {
		t.Errorf("drained = %v, restarted %v, starts %d; want the exit error and no restart", err, h.restarted, len(*starts))
	}
}

// TestFmsctlEnvNoRedis: the seed never gets the developer's REDIS_URL (its ClearRedis would wipe the dev Redis).
func TestFmsctlEnvNoRedis(t *testing.T) {
	t.Setenv("REDIS_URL", "redis://127.0.0.1:6390/0")
	cmd := exec.CommandContext(t.Context(), "true")
	cmd.Env = fmsctlEnv("postgres://x/db")
	if got := cmd.Environ(); !slices.Contains(got, "REDIS_URL=") || slices.Contains(got, "REDIS_URL=redis://127.0.0.1:6390/0") {
		t.Errorf("fmsctl env has REDIS_URL %v, want it empty", slices.DeleteFunc(got, func(s string) bool { return !strings.HasPrefix(s, "REDIS_URL=") }))
	}
}

func TestCrashFlagSideNewOnly(t *testing.T) {
	for _, args := range [][]string{
		{"--side", "old", "--recording", "x", "--out", "o", "--crash-after-flush", "1"},
		{"--side", "new", "--recording", "x", "--out", "o", "--crash-after-flush", "-1"},
	} {
		if _, err := parseRun(args); err == nil || !strings.Contains(err.Error(), "crash-after-flush") {
			t.Errorf("parseRun(%v) = %v, want a --crash-after-flush error", args, err)
		}
	}
}
