// Command api serves the REST API (and later the SSE streams) of Perspective FMS.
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
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/platform/config"
	"github.com/perspective-team/fms-be/internal/platform/database"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/platform/redisx"
	"github.com/perspective-team/fms-be/internal/shiftplan"
	"github.com/perspective-team/fms-be/internal/site"
	"github.com/perspective-team/fms-be/internal/version"
)

const (
	// Upper bound for opening and pinging Postgres and Redis at start; past it the api exits instead of serving blind.
	startupTimeout = 10 * time.Second
	// Slowloris guard. No read or write timeout on purpose: SSE responses stay open for hours.
	readHeaderTimeout = 10 * time.Second
	// Closes keep-alive connections that sit idle between requests; it never cuts an open SSE response.
	idleTimeout = 120 * time.Second
)

func main() { os.Exit(execute()) }

func execute() int {
	if len(os.Args) > 1 && os.Args[1] == "openapi" { // `api openapi`: print the spec, no config, DB or Redis
		if err := writeOpenAPI(os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	}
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
	// Restore default signal handling after the first signal, so a second Ctrl-C kills the process during the drain.
	go func() { <-ctx.Done(); stop() }()
	ready := func(addr net.Addr) { logger.Info("api listening", "addr", addr.String(), "version", version.String()) }
	if err := run(ctx, cfg, ready); err != nil {
		logger.Error("api stopped", "err", err)
		return 1
	}
	logger.Info("api stopped cleanly")
	return 0
}

// run opens the dependencies, serves until ctx ends, then drains in-flight requests for cfg.ShutdownTimeout.
// ready, when not nil, is called once with the address the server listens on.
func run(ctx context.Context, cfg config.Config, ready func(net.Addr)) error {
	pool, rdb, err := connect(ctx, cfg)
	if err != nil {
		return err
	}
	defer pool.Close()
	defer rdb.Close()

	h, sets, err := newHandler(cfg, pool, rdb, func(siteID string) (string, error) { //nolint:contextcheck // middleware uses the request context
		password, err := database.Password(os.Getenv, database.SiteAccount(siteID))
		if err != nil {
			return "", err
		}
		return database.SiteURL(cfg.DatabaseURL, siteID, password)
	})
	if err != nil {
		return err
	}
	defer sets.close() // also when Serve fails; safe after the shutdown hook ran

	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", cfg.HTTPAddr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.HTTPAddr, err)
	}
	srv := &http.Server{Handler: h, ReadHeaderTimeout: readHeaderTimeout, IdleTimeout: idleTimeout}
	// Shutdown does not wait for hijacked or streaming responses to end on their own: closing the hubs ends
	// every stream bound with hub.Bind, so the drain finishes promptly.
	srv.RegisterOnShutdown(sets.closeHubs)
	if ready != nil {
		ready(ln.Addr())
	}

	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()
	select {
	case err := <-served:
		return fmt.Errorf("serve: %w", err) // Serve only returns early on failure
	case <-ctx.Done():
	}

	slog.Info("shutting down", "timeout", cfg.ShutdownTimeout.String())
	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cfg.ShutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		_ = srv.Close() // drop whatever is still open once the grace period is over
		return fmt.Errorf("shutdown: %w", err)
	}
	if err := <-served; !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serve: %w", err)
	}
	return nil
}

// newHandler builds the whole API. pool is the core account, rdb is Redis number 0, siteDB gives the database address of the
// account of a site.
func newHandler(cfg config.Config, pool *pgxpool.Pool, rdb *redis.Client, siteDB func(string) (string, error)) (http.Handler, *siteSets, error) {
	list := site.NewList(pool)
	core := auth.NewCore(pool, rdb, list, cfg)
	ui := shiftplan.NewUIContext(core, cfg.LegacyTabletSite)

	mux := http.NewServeMux()
	api := httpx.NewAPI(mux)
	api.UseMiddleware(brandOnly(cfg.Brand))
	sets := &siteSets{cfg: cfg, core: core, list: list, ui: ui, siteDB: siteDB, open: map[string]*siteSet{}}
	registerCoreRoutes(api, coreDeps{cfg: cfg, core: core, rdb: rdb, open: sets.conns})
	shiftplan.RegisterGlobalUIContext(api, ui)

	spec, _, err := specMux()
	if err != nil {
		return nil, nil, err
	}
	return httpx.Wrap(&front{
		core: core, sites: sets, global: httpx.JSONFallback(mux), spec: httpx.JSONFallback(spec), legacySite: cfg.LegacyTabletSite,
	}), sets, nil
}

// connect opens Postgres (the core account) and Redis number 0 and pings both within startupTimeout, so a wrong URL or a stopped
// container fails at start with a clear message. The pools dial lazily and would not complain until the first request.
func connect(ctx context.Context, cfg config.Config) (*pgxpool.Pool, *redis.Client, error) {
	ctx, cancel := context.WithTimeout(ctx, startupTimeout)
	defer cancel()

	password, err := database.Password(os.Getenv, database.CoreAccount)
	if err != nil {
		return nil, nil, err
	}
	dbURL, err := database.CoreURL(cfg.DatabaseURL, password)
	if err != nil {
		return nil, nil, err
	}
	pool, err := database.Open(ctx, dbURL)
	if err != nil {
		return nil, nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, nil, fmt.Errorf("database is not reachable (is `make infra` running?): %w", err)
	}
	rdb, err := redisx.OpenDB(ctx, cfg.RedisURL, 0)
	if err != nil {
		pool.Close()
		return nil, nil, err
	}
	if err := rdb.Ping(ctx).Err(); err != nil {
		pool.Close()
		_ = rdb.Close()
		return nil, nil, fmt.Errorf("redis is not reachable (is `make infra` running?): %w", err)
	}
	return pool, rdb, nil
}
