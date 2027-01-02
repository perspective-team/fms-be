// Command ingest receives the GPS webhook of McEasy, one process for every site (port of apps/worker/src/ingest/main.ts).
// The points go to tlm:raw in the Redis number of the site that owns the unit; the worker of that site does the rest.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/ingest"
	"github.com/perspective-team/fms-be/internal/platform/config"
	"github.com/perspective-team/fms-be/internal/platform/database"
	"github.com/perspective-team/fms-be/internal/platform/redisx"
	"github.com/perspective-team/fms-be/internal/version"
)

const (
	appName     = "fms-ingest"
	reloadEvery = 15 * time.Second

	readHeaderTimeout = 10 * time.Second
	readTimeout       = 30 * time.Second
	idleTimeout       = 2 * time.Minute
)

func main() { os.Exit(execute()) }

func execute() int {
	var level slog.LevelVar
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: &level}))
	slog.SetDefault(logger)
	cfg, err := config.Load()
	if err != nil {
		logger.Error("invalid configuration", "err", err)
		return 1
	}
	_ = level.UnmarshalText([]byte(cfg.LogLevel)) // config.Load already validated the value
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() { <-ctx.Done(); stop() }() // a second signal kills the process
	if err := run(ctx, cfg, os.Getenv, logger, nil); err != nil {
		logger.Error("ingest gagal", "err", err)
		return 1
	}
	logger.Info("ingest berhenti")
	return 0
}

// run serves until ctx ends. ready, when set, gets the address once the port is open (tests).
func run(ctx context.Context, cfg config.Config, getenv func(string) string, logger *slog.Logger, ready func(net.Addr)) error {
	set, err := ingest.NewSettings(cfg)
	if err != nil {
		return err
	}
	core, err := openCore(ctx, cfg, getenv)
	if err != nil {
		return err
	}
	defer core.Close()
	units := ingest.NewUnits(core, func(ctx context.Context, siteID string) (*pgxpool.Pool, error) {
		return openSite(ctx, cfg, getenv, siteID)
	})
	defer units.Close()
	stream := ingest.NewStream(func(ctx context.Context, number int) (*redis.Client, error) {
		return redisx.OpenDB(ctx, cfg.RedisURL, number)
	})
	defer stream.Close()

	list, err := units.Load(ctx)
	if err != nil {
		return fmt.Errorf("daftar unit: %w", err)
	}
	var index atomic.Pointer[ingest.Index]
	index.Store(ingest.NewIndex(list))
	in := ingest.New(ingest.Deps{Secret: set.Secret, Enforce: set.Enforce, Index: index.Load, Write: stream.Write, Log: logger})

	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", ":"+strconv.Itoa(set.Port))
	if err != nil {
		return err
	}
	// the token never goes to the log
	path := ingest.WebhookPath
	if set.Token != "" {
		path += "/<MCEASY_WEBHOOK_TOKEN>"
	}
	logger.InfoContext(ctx, "ingest siap", "version", version.String(), "port", set.Port, "path", path, "units", len(list))
	if !set.Enforce {
		logger.WarnContext(ctx, "signature McEasy tidak diwajibkan (MCEASY_SIGNATURE_MODE=log)")
	}
	if ready != nil {
		ready(ln.Addr())
	}

	var bg sync.WaitGroup
	bgCtx, stopBg := context.WithCancel(ctx)
	bg.Go(func() { in.Run(bgCtx) })
	bg.Go(func() { reload(bgCtx, units, &index, logger) })
	err = serve(ctx, ln, ingest.NewHandler(in, set.Token), cfg.ShutdownTimeout)
	// closed from the outside in: no new requests, then the rest of the buffer, then the connections (the defers)
	stopBg()
	bg.Wait()
	in.Flush(context.WithoutCancel(ctx))
	if n := in.Pending(); n > 0 {
		logger.WarnContext(ctx, "titik GPS yang belum terkirim hilang", "points", n)
	}
	return err
}

// serve answers requests until ctx ends, then lets the running ones finish within timeout.
func serve(ctx context.Context, ln net.Listener, h http.Handler, timeout time.Duration) error {
	srv := &http.Server{Handler: h, ReadHeaderTimeout: readHeaderTimeout, ReadTimeout: readTimeout, IdleTimeout: idleTimeout}
	failed := make(chan error, 1)
	go func() { failed <- srv.Serve(ln) }()
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()
	if err := srv.Shutdown(stopCtx); err != nil {
		return errors.Join(fmt.Errorf("shutdown: %w", err), srv.Close())
	}
	return nil
}

// reload reads the units again every 15 s, so a GPS IMEI filled in on Master Data needs no restart.
func reload(ctx context.Context, units *ingest.Units, index *atomic.Pointer[ingest.Index], logger *slog.Logger) {
	t := time.NewTicker(reloadEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		list, err := units.Load(ctx)
		switch {
		case err == nil:
			index.Store(ingest.NewIndex(list))
		case ctx.Err() == nil:
			logger.WarnContext(ctx, "daftar unit gagal dimuat ulang, daftar lama tetap dipakai", "err", err)
		}
	}
}

func openCore(ctx context.Context, cfg config.Config, getenv func(string) string) (*pgxpool.Pool, error) {
	pw, err := database.Password(getenv, database.CoreAccount)
	if err != nil {
		return nil, err
	}
	u, err := database.CoreURL(cfg.DatabaseURL, pw)
	if err != nil {
		return nil, err
	}
	return openReadOnly(ctx, u)
}

func openSite(ctx context.Context, cfg config.Config, getenv func(string) string, siteID string) (*pgxpool.Pool, error) {
	pw, err := database.Password(getenv, database.SiteAccount(siteID))
	if err != nil {
		return nil, err
	}
	u, err := database.SiteURL(cfg.DatabaseURL, siteID, pw)
	if err != nil {
		return nil, err
	}
	return openReadOnly(ctx, u)
}

// openReadOnly opens one connection that cannot write: this process faces the internet and only reads the unit list.
func openReadOnly(ctx context.Context, dbURL string) (*pgxpool.Pool, error) {
	pc, err := pgxpool.ParseConfig(dbURL)
	if err != nil {
		return nil, errors.New("DATABASE_URL tidak valid") // the cause repeats the URL with its password
	}
	pc.MaxConns = 1
	pc.ConnConfig.RuntimeParams["application_name"] = appName
	pc.ConnConfig.RuntimeParams["default_transaction_read_only"] = "on"
	return pgxpool.NewWithConfig(ctx, pc)
}
