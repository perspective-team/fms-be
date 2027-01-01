// Package sitestate keeps the per-request site state of the api: shift calendar and site profile. It ports the process
// cache of A:server/shift-schedule.ts (syncShiftSchedule) that the old handle() ran before every handler; Middleware
// stores the result in the request context, so handlers never read a global.
package sitestate

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"golang.org/x/sync/singleflight"

	"github.com/perspective-team/fms-be/internal/platform/redisx"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/shift"
	"github.com/perspective-team/fms-be/internal/siteconfig"
	"github.com/perspective-team/fms-be/internal/sitectx"
)

const (
	// scheduleFallback: with Redis unavailable the schedule reloads from the DB at most every 30 s (SHIFT_FALLBACK_MS).
	scheduleFallback = 30 * time.Second
	// versionTimeout bounds the version read (VERSION_TIMEOUT_MS).
	versionTimeout = 300 * time.Millisecond
)

// DefaultProfile is DEFAULT_SITE_PROFILE, the profile before any load succeeded.
const DefaultProfile = "bka"

// State is the site state of one request.
type State struct {
	// Calendar is the shift schedule in the site zone of Profile (old setShiftSchedule plus setSiteTimeZone).
	Calendar shift.Calendar
	// Profile is the active site profile id (bka, wbn, mbma).
	Profile string
	// Brand is FMS_BRAND of this server, "" when not set (internal/brand picks the brand from it).
	Brand string
}

// defaultZone is the old DEFAULT_SITE_TZ, the site zone when nothing else is known.
const defaultZone = "Asia/Makassar"

// DisplayLocation is the old siteTimeZone() as a *time.Location, for formatting dates and times: the site zone of the
// state in ctx, else fallback, else Asia/Makassar. There is no other display zone (one time for the whole site).
func DisplayLocation(ctx context.Context, fallback *time.Location) *time.Location {
	if loc := From(ctx).Calendar.Loc; loc != nil {
		return loc
	}
	if fallback != nil {
		return fallback
	}
	loc, err := time.LoadLocation(defaultZone)
	if err != nil {
		return time.UTC // no zone database at all; config.go embeds time/tzdata, so the binaries never get here
	}
	return loc
}

type stateKey struct{}

// WithState returns ctx carrying s.
func WithState(ctx context.Context, s State) context.Context {
	return context.WithValue(ctx, stateKey{}, s)
}

// From returns the State stored by Middleware, the zero State outside such a request.
func From(ctx context.Context) State {
	s, _ := ctx.Value(stateKey{}).(State)
	return s
}

// base is the schedule part: calendar and profile load together, a seed (also a profile switch) bumps the version.
type base struct {
	cal     shift.Calendar
	profile string
}

// version is the shift:schedule:version value; known false = loaded while Redis was unavailable (old `undefined`).
type version struct {
	known bool
	null  bool
	value string
}

type scheduleCache struct {
	base
	version  version
	loadedAt time.Time
}

// Provider holds the cache. Safe for concurrent use.
type Provider struct {
	pool  *pgxpool.Pool
	rdb   redis.Cmdable
	site  string           // the site, which is also its profile; "" reads the profile from site_setting
	brand string           // State.Brand of every request
	now   func() time.Time // wall clock of the cache rules (Date.now()); tests replace it

	flight singleflight.Group

	mu       sync.Mutex
	schedule *scheduleCache
}

// NewProvider builds a Provider on the api's pool and Redis client.
func NewProvider(pool *pgxpool.Pool, rdb redis.Cmdable) *Provider {
	return &Provider{pool: pool, rdb: rdb, now: time.Now}
}

// WithSite makes the site id the profile (id site = id profil, A:server/site-context.ts). Call it before the first request.
func (p *Provider) WithSite(id string) *Provider {
	p.site = id
	return p
}

// WithBrand sets FMS_BRAND of this server. Call it before the first request.
func (p *Provider) WithBrand(id string) *Provider {
	p.brand = id
	return p
}

// InvalidateSchedule is the old invalidateShiftSchedule(): the next request reloads the schedule even when Redis does
// not answer (the shift editor calls it after a save or cancel; the version bump alone would wait up to 30 s then).
func (p *Provider) InvalidateSchedule() {
	p.mu.Lock()
	p.schedule = nil
	p.mu.Unlock()
}

// Current is the old syncShiftSchedule(). Like the old function it does not fail on a DB or Redis error: the last copy
// (or the defaults) is served. The error is only for a broken embedded site config.
func (p *Provider) Current(ctx context.Context) (State, error) {
	b, err := p.syncSchedule(ctx)
	if err != nil {
		return State{}, err
	}
	return State{Calendar: b.cal, Profile: b.profile, Brand: p.brand}, nil
}

// readVersion is the version in Redis; ok false when Redis errors or does not answer within versionTimeout.
func (p *Provider) readVersion(ctx context.Context) (version, bool) {
	v, err := redisx.Race(ctx, versionTimeout, func(ctx context.Context) (string, error) {
		return p.rdb.Get(ctx, realtime.KeyShiftScheduleVersion).Result()
	})
	switch {
	case errors.Is(err, redis.Nil):
		return version{known: true, null: true}, true
	case err != nil:
		return version{}, false
	}
	return version{known: true, value: v}, true
}

func (p *Provider) needsReload(c *scheduleCache, v version, available bool) bool {
	if c == nil {
		return true
	}
	if !available {
		return p.now().Sub(c.loadedAt) >= scheduleFallback
	}
	return !c.version.known || c.version != v
}

// syncSchedule is syncShiftSchedule: the DB is read only when the version changed (or every 30 s without Redis);
// concurrent reloads share one load.
func (p *Provider) syncSchedule(ctx context.Context) (base, error) {
	v, available := p.readVersion(ctx)
	p.mu.Lock()
	c := p.schedule
	p.mu.Unlock()
	if !p.needsReload(c, v, available) {
		return c.base, nil
	}
	res, err, _ := p.flight.Do("schedule", func() (any, error) {
		// a caller leaving must not cancel the load the others wait for; the queries have their own timeouts
		return p.loadSchedule(context.WithoutCancel(ctx), v, available, c)
	})
	if err != nil {
		return base{}, err
	}
	return res.(base), nil
}

func (p *Provider) loadSchedule(ctx context.Context, v version, available bool, prev *scheduleCache) (base, error) {
	b, err := p.fetchBase(ctx)
	if err != nil {
		slog.WarnContext(ctx, "jadwal shift gagal dimuat ulang, pakai jadwal lama", "err", err)
		if prev != nil {
			return prev.base, nil
		}
		// old currentShiftSchedule() before any load: the initial schedule in the default profile's zone
		return makeBase(shift.InitialSchedule, cmp.Or(p.site, DefaultProfile))
	}
	if !available {
		v = version{}
	}
	p.mu.Lock()
	p.schedule = &scheduleCache{base: b, version: v, loadedAt: p.now()}
	p.mu.Unlock()
	return b, nil
}

// fetchBase is loadShiftSchedule plus loadSiteProfileId and applySiteProfile.
func (p *Provider) fetchBase(ctx context.Context) (base, error) {
	sched, err := sitectx.ShiftSchedule(ctx, p.pool)
	if err != nil {
		return base{}, err
	}
	profile, err := sitectx.ActiveProfile(ctx, p.pool, p.site)
	if err != nil {
		return base{}, err
	}
	return makeBase(sched, profile)
}

func makeBase(s shift.Schedule, profile string) (base, error) {
	cfg, err := siteconfig.Load(profile)
	if err != nil {
		return base{}, err
	}
	loc, err := time.LoadLocation(cfg.Site.Timezone)
	if err != nil {
		return base{}, err
	}
	cal, err := shift.NewCalendar(s, loc)
	if err != nil {
		return base{}, err
	}
	return base{cal: cal, profile: profile}, nil
}
