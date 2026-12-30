package auth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"golang.org/x/sync/singleflight"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/platform/redisx"
	"github.com/perspective-team/fms-be/internal/realtime"
)

const (
	// accessFallback: with Redis unavailable the access map reloads from the DB at most every 30 s (ACCESS_FALLBACK_MS).
	accessFallback = 30 * time.Second
	// accessVersionTimeout bounds the version read (ACCESS_VERSION_TIMEOUT_MS).
	accessVersionTimeout = 300 * time.Millisecond
)

// accessVersion is the access:version value; known false = loaded while Redis was unavailable (old `undefined`).
type accessVersion struct {
	known bool
	null  bool
	value string
}

type accessEntry struct {
	m        access.Map
	roles    []Role
	version  accessVersion
	loadedAt time.Time
}

// AccessCache is the per-process role access cache of A:server/auth/access.ts: every Get reads access:version
// (bumped on each save) and reads the DB only when it changed; without Redis it reloads every 30 s. Concurrent reloads
// share one load, and a failed reload serves the old copy. Safe for concurrent use.
type AccessCache struct {
	rdb  redis.Cmdable
	load func(context.Context) (access.Map, []Role, error)
	now  func() time.Time // Date.now() of the cache rules; tests replace it

	flight singleflight.Group
	mu     sync.Mutex
	cache  *accessEntry
	gen    int // raised by Invalidate
}

// NewAccessCache builds the cache over LoadRoles on the pool of the core account; rdb is Redis number 0.
func NewAccessCache(pool *pgxpool.Pool, rdb redis.Cmdable) *AccessCache {
	return &AccessCache{
		rdb:  rdb,
		load: func(ctx context.Context) (access.Map, []Role, error) { return LoadRoles(ctx, pool) },
		now:  time.Now,
	}
}

// readVersion is the version in Redis; ok false when Redis errors or does not answer within 300 ms.
func (c *AccessCache) readVersion(ctx context.Context) (accessVersion, bool) {
	rdb := c.rdb
	v, err := redisx.Race(ctx, accessVersionTimeout, func(ctx context.Context) (string, error) {
		return rdb.Get(ctx, realtime.KeyAccessVersion).Result()
	})
	switch {
	case errors.Is(err, redis.Nil):
		return accessVersion{known: true, null: true}, true
	case err != nil:
		return accessVersion{}, false
	}
	return accessVersion{known: true, value: v}, true
}

func (c *AccessCache) needsReload(e *accessEntry, v accessVersion, available bool) bool {
	if e == nil {
		return true
	}
	if !available {
		return c.now().Sub(e.loadedAt) >= accessFallback
	}
	return !e.version.known || e.version != v
}

// Get is old getRoleAccess: what every role may open. A role that is not in it has no access. It errors only when the DB
// fails and there is no earlier copy.
func (c *AccessCache) Get(ctx context.Context) (access.Map, error) {
	e, err := c.entry(ctx)
	if err != nil {
		return nil, err
	}
	return e.m, nil
}

// Roles is old getRoles: every role in `sort` order, from the same copy as Get.
func (c *AccessCache) Roles(ctx context.Context) ([]Role, error) {
	e, err := c.entry(ctx)
	if err != nil {
		return nil, err
	}
	return e.roles, nil
}

func (c *AccessCache) entry(ctx context.Context) (*accessEntry, error) {
	v, available := c.readVersion(ctx)
	c.mu.Lock()
	e, gen := c.cache, c.gen
	c.mu.Unlock()
	if !c.needsReload(e, v, available) {
		return e, nil
	}
	// the version and gen are part of the key: a load that started before the last save must not answer for it
	key := fmt.Sprintf("%d %t %t %s", gen, available, v.null, v.value)
	res, err, _ := c.flight.Do(key, func() (any, error) {
		// a caller leaving must not cancel the load the others wait for; the queries have their own timeouts
		m, roles, err := c.load(context.WithoutCancel(ctx))
		if err != nil {
			if e == nil {
				return nil, err
			}
			slog.WarnContext(ctx, "hak akses gagal dimuat ulang, pakai cache lama", "err", err)
			return e, nil
		}
		if !available {
			v = accessVersion{}
		}
		fresh := &accessEntry{m: m, roles: roles, version: v, loadedAt: c.now()}
		c.mu.Lock()
		if c.gen == gen {
			c.cache = fresh
		}
		c.mu.Unlock()
		return fresh, nil
	})
	if err != nil {
		return nil, err
	}
	return res.(*accessEntry), nil
}

// Invalidate drops this process's copy and any load that started before it (old invalidateRoleAccess, after a save).
func (c *AccessCache) Invalidate() {
	c.mu.Lock()
	c.cache = nil
	c.gen++
	c.mu.Unlock()
}
