// Package settings is the Pengaturan service of the control room: GET and PUT /api/settings (service.go) and the part
// every report and read shares, which this file holds: the effective site config (site.json of the active profile with
// the Pengaturan overrides on top), port of effectiveConfig (M:settings/settings.service.ts:18).
package settings

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/siteconfig"
	"github.com/perspective-team/fms-be/internal/sitestate"
)

// cacheTTL is how long EffectiveConfig serves a loaded config (the old `Date.now() - cache.at < 10_000`).
const cacheTTL = 10 * time.Second

type cached struct {
	at      time.Time
	profile string
	cfg     siteconfig.Config
}

// Service reads and saves the Pengaturan. Safe for concurrent use.
type Service struct {
	pool *pgxpool.Pool
	rdb  redis.Cmdable // for the save, which publishes rules_changed and site_changed
	site *sitestate.Provider
	now  func() time.Time

	mu    sync.Mutex // held while loading: concurrent callers wait for one load
	cache *cached
}

// NewService returns a Service on the api's pool and Redis client. cmd/api builds one per process and shares it, like
// the old module `cache`. site is the provider of the request state: a save drops its display zone cache.
func NewService(pool *pgxpool.Pool, rdb redis.Cmdable, site *sitestate.Provider) *Service {
	return &Service{pool: pool, rdb: rdb, site: site, now: time.Now}
}

// EffectiveConfig is effectiveConfig(): site.json of the active profile with the site_setting overrides of `rules`
// and `targets` laid over it (siteconfig.MergeRules and MergeTargets; a value they refuse is ignored). The profile is
// the one in the request state (sitestate.Middleware), bka outside a request. Cached 10 s; the save calls Invalidate.
// The slices of the returned Config are shared with the cache: do not modify them.
func (s *Service) EffectiveConfig(ctx context.Context) (siteconfig.Config, error) {
	profile := sitestate.From(ctx).Profile
	if profile == "" {
		profile = sitestate.DefaultProfile
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.cache; c != nil && c.profile == profile && s.now().Sub(c.at) < cacheTTL {
		return c.cfg, nil
	}
	cfg, err := s.load(ctx, profile)
	if err != nil {
		return siteconfig.Config{}, err
	}
	s.cache = &cached{at: s.now(), profile: profile, cfg: cfg}
	return cfg, nil
}

// Invalidate drops the cached config (the old `cache = null` after a save).
func (s *Service) Invalidate() {
	s.mu.Lock()
	s.cache = nil
	s.mu.Unlock()
}

func (s *Service) load(ctx context.Context, profile string) (siteconfig.Config, error) {
	base, err := siteconfig.Load(profile)
	if err != nil {
		return siteconfig.Config{}, err
	}
	o, err := loadOverrides(ctx, s.pool)
	if err != nil {
		return siteconfig.Config{}, err
	}
	cfg := base
	if cfg.Rules, err = siteconfig.MergeRules(base.Rules, o.rules); err != nil && !errors.Is(err, siteconfig.ErrInvalidOverrides) {
		return siteconfig.Config{}, err
	}
	if cfg.Targets.PerShift, err = siteconfig.MergeTargets(base.Targets.PerShift, o.targets); err != nil && !errors.Is(err, siteconfig.ErrInvalidOverrides) {
		return siteconfig.Config{}, err
	}
	return cfg, nil
}
