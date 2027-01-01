// Command replay runs a worker (old TypeScript or new Go) on a recorded shift under a controlled clock,
// snapshots what it wrote, and diffs two snapshots. See internal/replay.
package main

import (
	"cmp"
	"compress/gzip"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/platform/database"
	"github.com/perspective-team/fms-be/internal/replay"
	"github.com/perspective-team/fms-be/internal/seed"
)

const (
	exitFail     = 1
	exitUsage    = 2
	minArgs      = 2
	dirArgs      = 2
	sideOld      = replay.SideOld
	sideNew      = replay.SideNew
	defaultPG    = "postgres://fms:fms_dev_pw@127.0.0.1:5442/postgres?sslmode=disable" //nolint:gosec // local compose dev password, same as .env.example
	usage        = "usage:\n  replay run --side old|new --recording <stream file> --out <dir> [--chunk 500] [--until <ISO>] [--keep] [--crash-after-flush <n>]\n  replay diff <oldDir> <newDir> [--allow parity/worker-allow.yaml] [--report <md>]\n  replay live-fixture --golden <dir> --now <ISO> --out <json>\n"
	scratchBase  = "fms_replay_"
	defaultChunk = 500
	goRun        = "run" // `go run`
	// siteRedisDB is core.site.redis_db of the only site of a scratch database: the first free number
	siteRedisDB = 1
	devPassword = "fms_dev_pw" //nolint:gosec // local compose dev password, same as .env.example
	// live:unit:* keys use EX 300 in real seconds and are rewritten once per 60 sim seconds; a slower step
	// could let them expire before the snapshot
	maxStep = 250 * time.Second
)

var errUsage = errors.New("argumen tidak valid")

func main() {
	if len(os.Args) < minArgs {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(exitUsage)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	var err error
	switch os.Args[1] {
	case "run":
		err = run(ctx, os.Args[2:])
	case "diff":
		err = diff(os.Args[2:])
	case "live-fixture":
		err = liveFixture(os.Args[2:])
	default:
		stop()
		fmt.Fprint(os.Stderr, usage)
		os.Exit(exitUsage)
	}
	stop()
	if errors.Is(err, errUsage) {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(exitUsage)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "replay:", err)
		os.Exit(exitFail)
	}
}

type runOpts struct {
	side, recording, out, until, old, ref, pg, redis, fixtures string
	chunk, crashAfter                                          int
	keep                                                       bool
}

func parseRun(args []string) (runOpts, error) {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	var o runOpts
	fs.StringVar(&o.side, "side", "", "old (TypeScript worker) or new (Go worker)")
	fs.StringVar(&o.recording, "recording", "", "stream file (format v1, .ndjson or .ndjson.gz)")
	fs.StringVar(&o.out, "out", "", "snapshot folder")
	fs.IntVar(&o.chunk, "chunk", defaultChunk, "max stream entries per XADD batch")
	fs.StringVar(&o.until, "until", "", "stop after the last tick at or before this recorded time (RFC 3339, before the day shift)")
	fs.StringVar(&o.old, "old", "../perspective-fms", "path of the old repo (side old)")
	fs.StringVar(&o.ref, "ref", "dev", "git ref of the old repo (side old)")
	fs.StringVar(&o.pg, "pg", defaultPG, "admin URL of the compose Postgres (the scratch database is created next to it)")
	fs.StringVar(&o.redis, "redis", "", "replay Redis URL (default redis://127.0.0.1:6391/0 old, :6392 new, or REPLAY_OLD/NEW_REDIS_PORT)")
	fs.StringVar(&o.fixtures, "fixtures", "db/fixtures", "fixture folder")
	fs.BoolVar(&o.keep, "keep", false, "keep the old worker's extract dir in $TMPDIR (side old)")
	fs.IntVar(&o.crashAfter, "crash-after-flush", 0, "side new: the worker dies once after the DB flush of its n-th "+
		"non-empty batch (before XACK), then restarts on the same DB and Redis and replays that batch from id 0")
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	if o.recording == "" || o.out == "" || fs.NArg() > 0 {
		return o, errUsage
	}
	if o.crashAfter < 0 || (o.crashAfter > 0 && o.side != sideNew) {
		return o, errors.New("--crash-after-flush butuh angka positif dan hanya untuk --side new")
	}
	if o.redis == "" {
		o.redis = replay.DefaultRedisURL(o.side, os.Getenv)
	}
	// DROP DATABASE ... WITH (FORCE) and FLUSHALL follow: only local scratch targets pass
	return o, replay.CheckRun(o.side, o.pg, o.redis, o.chunk, os.Getenv)
}

// harness holds what one run needs.
type harness struct {
	o       runOpts
	site    string // the profile of the recording is the site
	days    int
	db      string
	conn    *pgx.Conn
	rdb     *redis.Client
	feeder  *replay.Feeder
	worker  *replay.Worker
	entries int
	chunks  int
	ticks   int
	// restarted is set once the --crash-after-flush worker died and was started again
	restarted bool
	// workerCmd builds the worker command (tests swap it); crash is --crash-after-flush for this start
	workerCmd func(ctx context.Context, crash int) *exec.Cmd
}

func run(ctx context.Context, args []string) error {
	o, err := parseRun(args)
	if err != nil {
		return err
	}
	began := time.Now()
	rd, closeRec, err := openRecording(o.recording)
	if err != nil {
		return err
	}
	defer closeRec()
	if o.until != "" {
		if rd.Until, err = time.Parse(time.RFC3339Nano, o.until); err != nil {
			return fmt.Errorf("--until: %w", err)
		}
	}
	first, err := rd.Next()
	if err != nil {
		return fmt.Errorf("tick pertama: %w", err)
	}
	h := &harness{o: o, site: rd.Meta().Profile, db: scratchBase + o.side}
	h.workerCmd = h.defaultWorkerCmd
	start, err := h.prepare(ctx, first.Clock)
	if err != nil {
		return err
	}
	defer func() { _ = h.conn.Close(context.WithoutCancel(ctx)) }()
	defer func() { _ = h.rdb.Close() }()
	capture, err := h.startWorker(ctx, start)
	if err != nil {
		return err
	}
	defer func() { h.worker.Stop() }() // the worker started last
	if err := h.feedAll(ctx, rd, first); err != nil {
		return err
	}
	if o.crashAfter > 0 && !h.restarted {
		return fmt.Errorf("--crash-after-flush %d tidak terjadi: rekaman habis sebelum batch ke-%d", o.crashAfter, o.crashAfter)
	}
	if err := capture.Sync(ctx, h.chunks); err != nil {
		return err
	}
	if err := capture.Close(); err != nil {
		return err
	}
	rows, err := replay.Snapshot(ctx, h.conn, h.rdb, o.out)
	if err != nil {
		return err
	}
	h.worker.Stop()
	fmt.Printf("%s: %d tick, %d chunk, %d entri, geser %d hari, %d event, %.1f dtk\n",
		o.side, h.ticks, h.chunks, h.entries, h.days, capture.Count, time.Since(began).Seconds())
	for _, t := range replay.Compared {
		fmt.Printf("  %-20s %d\n", t.Table, rows[t.Table])
	}
	fmt.Printf("  %-20s %d unit\n", "telemetry", rows["telemetry"])
	return nil
}

func openRecording(path string) (*replay.Reader, func(), error) {
	f, err := os.Open(path) //nolint:gosec // flag given by the developer
	if err != nil {
		return nil, nil, err
	}
	var r io.Reader = f
	if strings.HasSuffix(path, ".gz") {
		gz, err := gzip.NewReader(f)
		if err != nil {
			_ = f.Close()
			return nil, nil, err
		}
		r = gz
	}
	rd, err := replay.NewReader(r)
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	return rd, func() { _ = f.Close() }, nil
}

// prepare computes the day shift, recreates the scratch database with the site and its seed, and resets the replay Redis.
// It returns the first shifted clock (the worker's wall start).
func (h *harness) prepare(ctx context.Context, first replay.Clock) (time.Time, error) {
	firstAt, err := first.Time()
	if err != nil {
		return time.Time{}, err
	}
	anchor, err := fixtureAnchor(filepath.Join(h.o.fixtures, h.site+".sql.gz"))
	if err != nil {
		return time.Time{}, err
	}
	h.days = replay.ShiftDays(anchor, firstAt)
	start := firstAt.Add(time.Duration(h.days) * 24 * time.Hour)
	scratch, err := h.recreateDB(ctx)
	if err != nil {
		return start, err
	}
	if err := fmsctl(ctx, scratch, h.site, "site", "add", h.site, "--now", start.Format(time.RFC3339Nano)); err != nil {
		return start, err
	}
	siteURL, err := database.SchemaURL(scratch, h.site)
	if err != nil {
		return start, err
	}
	cfg, err := pgx.ParseConfig(siteURL)
	if err != nil {
		return start, err
	}
	cfg.RuntimeParams["TimeZone"] = "UTC"
	cfg.RuntimeParams["application_name"] = "fms-replay"
	if h.conn, err = pgx.ConnectConfig(ctx, cfg); err != nil {
		return start, err
	}
	ropt, err := redis.ParseURL(h.o.redis)
	if err != nil {
		return start, err
	}
	ropt.DB = siteRedisDB
	h.rdb = redis.NewClient(ropt)
	h.feeder = replay.NewFeeder(h.rdb)
	if err := h.rdb.FlushAll(ctx).Err(); err != nil {
		return start, fmt.Errorf("FLUSHALL %s: %w", h.o.redis, err)
	}
	return start, h.feeder.SetClock(ctx, first.Shift(h.days))
}

func fixtureAnchor(path string) (time.Time, error) {
	f, err := os.Open(path) //nolint:gosec // fixture folder + profile from the recording
	if err != nil {
		return time.Time{}, err
	}
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return time.Time{}, err
	}
	hdr, err := seed.ReadHeader(gz)
	return hdr.Anchor, err
}

// recreateDB drops and creates fms_replay_<side> next to the admin database; it returns its URL.
func (h *harness) recreateDB(ctx context.Context) (string, error) {
	admin, err := pgx.Connect(ctx, h.o.pg)
	if err != nil {
		return "", err
	}
	defer func() { _ = admin.Close(context.WithoutCancel(ctx)) }()
	ident := pgx.Identifier{h.db}.Sanitize()
	for _, q := range []string{"DROP DATABASE IF EXISTS " + ident + " WITH (FORCE)", "CREATE DATABASE " + ident} {
		if _, err := admin.Exec(ctx, q); err != nil {
			return "", fmt.Errorf("%s: %w", q, err)
		}
	}
	u, err := url.Parse(h.o.pg)
	if err != nil {
		return "", err
	}
	u.Path = "/" + h.db
	return u.String(), nil
}

// fmsctl runs `go run ./cmd/fmsctl` on the scratch database (no developer account: audit_log stays empty).
func fmsctl(ctx context.Context, dbURL, siteID string, args ...string) error {
	cmd := exec.CommandContext(ctx, "go", append([]string{goRun, "./cmd/fmsctl"}, args...)...) //nolint:gosec // args are this tool's own, profile comes from the recording and fmsctl checks it
	cmd.Env = fmsctlEnv(dbURL, siteID)
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("fmsctl %s: %w", strings.Join(args, " "), err)
	}
	return nil
}

// fmsctlEnv: an empty REDIS_URL skips the seed's Redis clear (`make replay` exports .env, whose REDIS_URL is the
// dev Redis, not the replay one).
func fmsctlEnv(dbURL, siteID string) []string {
	return append(append(os.Environ(), "DATABASE_URL="+dbURL, "DEVELOPER_PASSWORD=", "REDIS_URL="), passwordEnv(siteID)...)
}

// passwordEnv is the passwords of the accounts core and the site: those of the developer's .env when set, because the
// accounts belong to the whole Postgres server and `site add` writes them, else the compose dev password.
func passwordEnv(siteID string) []string {
	var out []string
	for _, account := range []string{database.CoreAccount, database.SiteAccount(siteID)} {
		key := database.PasswordEnv(account)
		out = append(out, key+"="+cmp.Or(os.Getenv(key), devPassword))
	}
	return out
}

// workerDefaults pins the worker settings of config.go to their defaults (empty = default), so a developer .env
// cannot make the new side differ from the old one, which starts with a clean env.
var workerDefaults = []string{
	"TELEMETRY_RETENTION_DAYS=", "TELEMETRY_SAVE_INTERVAL_S=", "WORKER_CONSUMER=", "WORKER_LOCK_RETRY=",
}

// startWorker subscribes the capture first, then starts the worker and waits until it is ready.
func (h *harness) startWorker(ctx context.Context, start time.Time) (*replay.Capture, error) {
	if err := os.MkdirAll(h.o.out, 0o750); err != nil { //nolint:mnd // rwxr-x---
		return nil, err
	}
	capture, err := replay.StartCapture(ctx, h.rdb, filepath.Join(h.o.out, replay.EventsFile))
	if err != nil {
		return nil, err
	}
	if err := h.launch(ctx, start.UnixMilli(), h.o.crashAfter); err != nil {
		return nil, err
	}
	return capture, h.quiesce(ctx)
}

func (h *harness) defaultWorkerCmd(ctx context.Context, crash int) *exec.Cmd {
	c := h.conn.Config()
	// both workers open the database as the account of the site and take the Redis number from FMS_REDIS_DB; the old one
	// refuses a number in REDIS_URL
	env := append(passwordEnv(h.site), "FMS_SITE="+h.site, "FMS_REDIS_DB="+strconv.Itoa(siteRedisDB),
		"REDIS_URL=redis://"+h.rdb.Options().Addr)
	if h.o.side == sideOld {
		args := []string{h.o.old, h.o.ref}
		if h.o.keep {
			args = append(args, "--keep")
		}
		cmd := exec.CommandContext(ctx, "tools/replay/oldworker.sh", args...) //nolint:gosec // flags of the developer running the tool, no shell
		env = append(env, "FMS_DB_HOST="+c.Host, "FMS_DB_PORT="+strconv.Itoa(int(c.Port)), "FMS_DB_NAME="+c.Database)
		cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "TMPDIR=" + os.TempDir()}, env...)
		return cmd
	}
	args := []string{goRun, "./cmd/worker", "--clock", "manual"}
	if crash > 0 {
		args = append(args, "--crash-after-flush", strconv.Itoa(crash))
	}
	cmd := exec.CommandContext(ctx, "go", args...) //nolint:gosec // fixed program, crash is a number
	cmd.Env = append(append(append(os.Environ(), workerDefaults...), env...), "DATABASE_URL="+c.ConnString())
	return cmd
}

// launch starts the worker with its wall clock at wall and waits until it is ready. On a restart worker:state is
// already there; drained then waits for the pending batch, which only a started worker ACKs.
func (h *harness) launch(ctx context.Context, wall int64, crash int) error {
	var err error
	if h.worker, err = replay.StartWorker(h.workerCmd(ctx, crash), wall); err != nil {
		return err
	}
	return replay.WaitReady(ctx, h.rdb, h.worker.Alive)
}

// drained waits until the worker ACKed everything fed. With --crash-after-flush, a worker that died announcing the
// crash is started once more on the same DB and Redis, its clock where the dead one stopped (the harness only
// advances after a drained chunk, so no advance was lost), and the wait repeats while it replays the pending batch
// from id 0.
func (h *harness) drained(ctx context.Context) error {
	err := h.feeder.Drained(ctx, h.worker.Alive)
	if err == nil || h.o.crashAfter == 0 || h.restarted || h.worker.Alive() == nil || !h.worker.Crashed() {
		return err
	}
	h.restarted = true
	wall := h.worker.Wall
	h.worker.Stop() // closes its command pipe
	fmt.Fprintf(os.Stderr, "replay: worker mati setelah flush batch ke-%d (--crash-after-flush), start ulang di jam %d\n",
		h.o.crashAfter, wall)
	if err := h.launch(ctx, wall, 0); err != nil {
		return err
	}
	return h.feeder.Drained(ctx, h.worker.Alive)
}

func (h *harness) quiesce(ctx context.Context) error {
	if h.o.side != sideOld {
		return nil // the Go worker answers `ok` only after its timer work is done
	}
	return replay.Quiesce(ctx, h.rdb, h.conn, h.db, h.worker.Alive)
}

// feedAll feeds every tick chunk by chunk: clock, XADD, drained, quiet, advance, quiet.
func (h *harness) feedAll(ctx context.Context, rd *replay.Reader, tick replay.Tick) error {
	for {
		h.ticks++
		for i := range tick.Entries {
			tick.Entries[i].Data = replay.ShiftJSON(tick.Entries[i].Data, h.days)
		}
		tick.Clock = tick.Clock.Shift(h.days)
		at, err := tick.Clock.Time()
		if err != nil {
			return err
		}
		began := time.Now()
		for _, c := range replay.Chunks(tick, h.o.chunk) {
			if err := h.feedChunk(ctx, c, at.UnixMilli()); err != nil {
				return fmt.Errorf("tick %s: %w", c.Clock.SimTime, err)
			}
		}
		// progress for long runs (wbn: about an hour per side)
		fmt.Fprintf(os.Stderr, "%s tick %d %s: %.1f dtk\n", h.o.side, h.ticks, tick.Clock.SimTime, time.Since(began).Seconds())
		tick, err = rd.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func (h *harness) feedChunk(ctx context.Context, c replay.Chunk, clockMs int64) error {
	began := time.Now()
	h.chunks++
	h.entries += len(c.Entries)
	if err := h.feeder.SetClock(ctx, c.Clock); err != nil {
		return err
	}
	if err := h.feeder.Add(ctx, c); err != nil {
		return err
	}
	if err := h.drained(ctx); err != nil {
		return err
	}
	if err := h.quiesce(ctx); err != nil {
		return err
	}
	if err := h.worker.Advance(clockMs - h.worker.Wall); err != nil {
		return err
	}
	if h.o.side == sideOld {
		// the timer callbacks only queued writer jobs; the next full loop iteration flushes them
		calls, err := replay.ReadGroupCalls(ctx, h.rdb)
		if err != nil {
			return err
		}
		if err := replay.LoopPassed(ctx, h.rdb, calls, h.worker.Alive); err != nil {
			return err
		}
	}
	if err := h.quiesce(ctx); err != nil {
		return err
	}
	if took := time.Since(began); took > maxStep {
		return fmt.Errorf("satu langkah butuh %s (> %s): live:unit:* pakai EX 300 detik jam asli, bisa kedaluwarsa dan snapshot tidak bisa dipercaya. Kurangi beban mesin lalu ulangi", took.Round(time.Second), maxStep)
	}
	return nil
}

func diff(args []string) error {
	fs := flag.NewFlagSet("diff", flag.ContinueOnError)
	allowPath := fs.String("allow", "parity/worker-allow.yaml", "allow list")
	report := fs.String("report", "", "markdown report to write")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() < dirArgs {
		return errUsage
	}
	dirs := fs.Args()[:dirArgs]
	if err := fs.Parse(fs.Args()[dirArgs:]); err != nil || fs.NArg() > 0 {
		return errUsage
	}
	b, err := os.ReadFile(*allowPath)
	if err != nil {
		return err
	}
	allow, err := replay.ParseAllow(b)
	if err != nil {
		return fmt.Errorf("%s: %w", *allowPath, err)
	}
	d := replay.NewDiffer(allow)
	sum, err := replay.DiffDirs(dirs[0], dirs[1], d)
	if err != nil {
		return err
	}
	for _, l := range d.Diffs {
		fmt.Println(l)
	}
	for _, u := range d.Unmatched() {
		fmt.Fprintf(os.Stderr, "warning: allow entry %s excused no difference in this run\n", u)
	}
	if *report != "" {
		if err := writeReport(*report, dirs, sum, d); err != nil {
			return err
		}
	}
	fmt.Printf("%d tabel, %d jenis event, %d diff\n", len(sum.Tables), len(sum.Events), d.Total)
	if d.Total > 0 {
		return fmt.Errorf("%d diff", d.Total)
	}
	return nil
}

func writeReport(path string, dirs []string, sum replay.Summary, d *replay.Differ) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil { //nolint:mnd // rwxr-x---
		return err
	}
	f, err := os.Create(path) //nolint:gosec // flag given by the developer
	if err != nil {
		return err
	}
	return errors.Join(replay.WriteReport(f, dirs[0], dirs[1], sum, d), f.Close())
}
