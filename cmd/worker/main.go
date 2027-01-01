// Command worker consumes tlm:raw and evt:ops, derives status, zones, cycles and alerts, writes the database,
// keeps the live state in Redis and publishes UI events (port of apps/worker). `--clock manual` runs it under the
// replay harness (cmd/replay): commands on fd 3, replies on fd 4, wall clock start from REPLAY_WALL_START_MS.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/platform/config"
	"github.com/perspective-team/fms-be/internal/platform/database"
	"github.com/perspective-team/fms-be/internal/platform/redisx"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/site"
	"github.com/perspective-team/fms-be/internal/version"
	"github.com/perspective-team/fms-be/internal/worker"
)

const (
	startupTimeout = 10 * time.Second
	// poolSize and appName as the old getDb({ max: 6, applicationName: 'fms-worker' }); the harness looks for the name
	// (replay.WorkerApp), and wallStartEnv is replay.WallStartEnv.
	poolSize     = 6
	appName      = "fms-worker"
	wallStartEnv = "REPLAY_WALL_START_MS"
	cmdFd        = 3
	replyFd      = 4
	clockWall    = "wall"
	clockManual  = "manual"
	// exitCrash and crashLine (replay.CrashLine on fd 4) mark the --crash-after-flush exit; `go run` turns every
	// non-zero exit status into 1, so the harness relies on the line
	exitCrash = 3
	crashLine = "crash"
)

func main() { os.Exit(execute()) }

func execute() int {
	var level slog.LevelVar
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: &level}))
	slog.SetDefault(logger)
	clk, crashAfter, err := newClock(os.Args[1:], os.Getenv)
	if err != nil {
		logger.Error("argumen worker salah", "err", err)
		return 1
	}
	cfg, err := config.Load()
	if err != nil {
		logger.Error("invalid configuration", "err", err)
		return 1
	}
	_ = level.UnmarshalText([]byte(cfg.LogLevel)) // config.Load already validated the value

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() { <-ctx.Done(); stop() }() // a second signal kills the process
	siteURL, err := siteDatabase(cfg, os.Getenv)
	if err != nil {
		logger.Error("invalid configuration", "err", err)
		return 1
	}
	pool, rdb, err := connect(ctx, cfg, siteURL)
	if err != nil {
		logger.Error("worker gagal start", "err", err)
		return 1
	}
	defer pool.Close()
	defer func() { _ = rdb.Close() }()
	logger.Info("worker mulai", "site", cfg.Site, "version", version.String(), "consumer", cfg.WorkerConsumer)
	err = worker.Run(ctx, worker.RunConfig{
		DatabaseURL: siteURL, Pool: pool, Redis: rdb, Clock: clk, Log: logger, Consumer: cfg.WorkerConsumer,
		LockRetry: cfg.WorkerLockRetry, RetentionDays: cfg.TelemetryRetentionDays,
		SaveIntervalS: float64(cfg.TelemetrySaveIntervalS), CrashAfterFlush: crashAfter, Site: cfg.Site,
	})
	if errors.Is(err, worker.ErrCrashAfterFlush) {
		logger.Warn("worker mati sengaja setelah flush (--crash-after-flush)", "batch", crashAfter)
		_, _ = fmt.Fprintln(os.NewFile(replyFd, "clock-reply"), crashLine)
		return exitCrash
	}
	if err != nil {
		logger.Error("worker berhenti", "err", err)
		return 1
	}
	logger.Info("worker berhenti")
	return 0
}

// newClock reads --clock wall|manual and the replay-only --crash-after-flush n. The manual clock needs
// REPLAY_WALL_START_MS and the pipes cmd/replay passes as fd 3 (commands) and fd 4 (replies).
func newClock(args []string, getenv func(string) string) (worker.Clock, int, error) {
	fs := flag.NewFlagSet("worker", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	mode := fs.String("clock", clockWall, "wall (real time) or manual (cmd/replay)")
	crash := fs.Int("crash-after-flush", 0, "replay only, needs --clock manual: die (exit 3, line crash on fd 4) after the DB "+
		"flush of the n-th non-empty batch, before its XACK; 0 = off")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 {
		return nil, 0, errors.New("pemakaian: worker [--clock wall|manual] [--crash-after-flush n]")
	}
	if *crash < 0 || (*crash > 0 && *mode != clockManual) {
		return nil, 0, errors.New("--crash-after-flush butuh angka positif dan --clock manual (hanya untuk cmd/replay)")
	}
	switch *mode {
	case clockWall:
		return worker.NewWallClock(), 0, nil
	case clockManual:
	default:
		return nil, 0, fmt.Errorf("--clock %q tidak dikenal, pakai wall atau manual", *mode)
	}
	start, err := strconv.ParseInt(getenv(wallStartEnv), 10, 64)
	if err != nil {
		return nil, 0, fmt.Errorf("--clock manual butuh %s (epoch ms) dari cmd/replay", wallStartEnv)
	}
	errFds := errors.New("--clock manual butuh fd 3 (perintah) dan fd 4 (balasan) dari cmd/replay; jalankan lewat cmd/replay")
	cmd, reply := os.NewFile(cmdFd, "clock-cmd"), os.NewFile(replyFd, "clock-reply")
	if cmd == nil || reply == nil {
		return nil, 0, errFds
	}
	if _, err := cmd.Stat(); err != nil {
		return nil, 0, errFds
	}
	if _, err := reply.Stat(); err != nil {
		return nil, 0, errFds
	}
	return worker.NewManualClock(start, cmd, reply), *crash, nil
}

// siteDatabase is DATABASE_URL opened as the account of FMS_SITE (processSite, S:config.ts). There is no default site.
func siteDatabase(cfg config.Config, getenv func(string) string) (string, error) {
	if !site.ValidID(cfg.Site) {
		return "", fmt.Errorf("FMS_SITE %q tidak sah. Isi id site yang dikerjakan proses ini, misalnya mbma", cfg.Site)
	}
	pw, err := database.Password(getenv, database.SiteAccount(cfg.Site))
	if err != nil {
		return "", err
	}
	return database.SiteURL(cfg.DatabaseURL, cfg.Site, pw)
}

// connect opens the worker pool (6 connections named fms-worker) and the Redis number of the site, and checks both
// within startupTimeout. The number is checked against the database before the first Redis call.
func connect(ctx context.Context, cfg config.Config, siteURL string) (*pgxpool.Pool, *redis.Client, error) {
	ctx, cancel := context.WithTimeout(ctx, startupTimeout)
	defer cancel()
	pc, err := pgxpool.ParseConfig(siteURL)
	if err != nil {
		return nil, nil, errors.New("DATABASE_URL tidak valid") // the cause repeats the URL with its password
	}
	pc.MaxConns = poolSize
	pc.ConnConfig.RuntimeParams["application_name"] = appName
	pool, err := pgxpool.NewWithConfig(ctx, pc)
	if err != nil {
		return nil, nil, fmt.Errorf("open database pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, nil, fmt.Errorf("database is not reachable (is `make infra` running?): %w", err)
	}
	if err := site.CheckSelf(ctx, pool, cfg.Site, cfg.RedisDB); err != nil {
		pool.Close()
		return nil, nil, err
	}
	rdb, err := redisx.OpenDB(ctx, cfg.RedisURL, cfg.RedisDB)
	if err != nil {
		pool.Close()
		return nil, nil, err
	}
	rdb = realtime.ForSite(rdb, cfg.Site)
	if err := rdb.Ping(ctx).Err(); err != nil {
		pool.Close()
		_ = rdb.Close()
		return nil, nil, fmt.Errorf("redis is not reachable (is `make infra` running?): %w", err)
	}
	return pool, rdb, nil
}
