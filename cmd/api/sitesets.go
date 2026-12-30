package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"path/filepath"
	"sync"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/platform/config"
	"github.com/perspective-team/fms-be/internal/platform/database"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/platform/redisx"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/road"
	"github.com/perspective-team/fms-be/internal/shiftplan"
	"github.com/perspective-team/fms-be/internal/site"
	"github.com/perspective-team/fms-be/internal/sitestate"
	"github.com/perspective-team/fms-be/internal/sse"
)

// siteSet is everything of one site: its database account, its Redis number, its stream hub and its routes with their
// caches. Nothing in it is shared with another site.
type siteSet struct {
	pool    *pgxpool.Pool
	rdb     *redis.Client
	hub     *sse.Hub
	handler http.Handler
}

// siteSets opens each site at its first request, so a site added later needs no restart and a site that cannot be opened
// leaves the others alone. Opening does not dial.
type siteSets struct {
	cfg    config.Config
	core   *auth.Core
	list   *site.List
	ui     *shiftplan.UIContext
	siteDB func(siteID string) (string, error) // the database address of the account of a site

	mu     sync.Mutex
	open   map[string]*siteSet
	closed bool
}

var errClosing = errors.New("api is shutting down")

func (s *siteSets) get(ctx context.Context, row site.Row) (*siteSet, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if set := s.open[row.ID]; set != nil {
		return set, nil
	}
	if s.closed {
		return nil, errClosing
	}
	set, err := s.build(context.WithoutCancel(ctx), row)
	if err != nil {
		return nil, fmt.Errorf("site %s: %w", row.ID, err)
	}
	s.open[row.ID] = set
	return set, nil
}

// conns is sites.Open: what the site cards read of one site.
func (s *siteSets) conns(ctx context.Context, row site.Row) (*pgxpool.Pool, *redis.Client, error) {
	set, err := s.get(ctx, row)
	if err != nil {
		return nil, nil, err
	}
	return set.pool, set.rdb, nil
}

func (s *siteSets) build(ctx context.Context, row site.Row) (*siteSet, error) {
	dbURL, err := s.siteDB(row.ID)
	if err != nil {
		return nil, err
	}
	rdb, err := redisx.OpenDB(ctx, s.cfg.RedisURL, int(row.RedisDB))
	if err != nil {
		return nil, err
	}
	rdb = realtime.ForSite(rdb, row.ID)
	pool, err := database.Open(ctx, dbURL)
	if err != nil {
		_ = rdb.Close()
		return nil, err
	}
	set := &siteSet{pool: pool, rdb: rdb, hub: sse.NewHub(rdb, row.ID, slog.Default())}
	mux := http.NewServeMux()
	registerSiteRoutes(httpx.NewAPI(mux), mux, deps{ //nolint:contextcheck // middleware uses the request context
		pool: pool, rdb: rdb, cfg: s.cfg, maps: filepath.Join(s.cfg.SiteMapsDir, row.ID), hub: set.hub, ui: s.ui,
		site:  sitestate.NewProvider(pool, rdb).WithSite(row.ID).WithBrand(s.cfg.Brand),
		store: auth.NewStore(s.core, row.ID, pool, rdb), roads: road.NewGraphCache(pool),
	})
	set.handler = httpx.JSONFallback(mux)
	return set, nil
}

// closeHubs ends every open stream; no site is opened after it.
func (s *siteSets) closeHubs() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	for _, set := range s.open {
		set.hub.Close()
	}
}

func (s *siteSets) close() {
	s.closeHubs()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, set := range s.open {
		set.pool.Close()
		_ = set.rdb.Close()
	}
}
