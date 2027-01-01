package auth

import (
	"context"
	"crypto/sha256"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/apperr"
)

const (
	// mapSessionTTL is MAP_ACCESS_TTL_MS: a session that may load the map files is trusted this long without a database
	// read (hundreds of tiles per screen).
	mapSessionTTL = 30 * time.Second
	// mapSessionMax bounds the cache; past it the expired entries are dropped.
	mapSessionMax = 4096
)

// mapSessions remembers the sessions that may load the map files of one site.
type mapSessions struct {
	mu   sync.Mutex
	live map[[sha256.Size]byte]time.Time // cookie hash -> trusted until
}

func (m *mapSessions) hit(key [sha256.Size]byte, now time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return now.Before(m.live[key])
}

func (m *mapSessions) remember(key [sha256.Size]byte, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.live == nil {
		m.live = map[[sha256.Size]byte]time.Time{}
	}
	if len(m.live) >= mapSessionMax {
		for k, until := range m.live {
			if !now.Before(until) {
				delete(m.live, k)
			}
		}
	}
	m.live[key] = now.Add(mapSessionTTL)
}

// CheckMapSession is requireMapSession: the control room cookie of an account that may open this site, or a tablet cookie
// of the site, whatever the state of its operator_session. Cookies only: the map library sends no header. The refusal is
// the 404 of a site that does not exist, so nobody can find out the names of other sites.
func (s *Store) CheckMapSession(ctx context.Context, cookie func(name string) string) *apperr.Error {
	for _, kind := range []Kind{KindControl, KindTablet} {
		token := cookie(kind.CookieName())
		if token == "" {
			continue
		}
		key, now := sha256.Sum256([]byte(string(kind)+":"+token)), s.now()
		if s.maps.hit(key, now) {
			return nil
		}
		ok, err := s.mayOpenMap(ctx, kind, token)
		if err != nil {
			return apperr.Internal(ctx, err)
		}
		if ok {
			s.maps.remember(key, now)
			return nil
		}
	}
	return SiteNotFound(ctx)
}

func (s *Store) mayOpenMap(ctx context.Context, kind Kind, token string) (bool, error) {
	if kind == KindControl {
		sess, err := s.core.Session(ctx, token)
		return err == nil && sess != nil && sess.At(s.siteID) != nil, err
	}
	hash, ok := hashToken(token)
	if !ok {
		return false, nil
	}
	return liveTablet(ctx, s.pool, hash)
}

// RequireMapSession is CheckMapSession as Huma middleware.
func RequireMapSession(s *Store) func(huma.Context, func(huma.Context)) {
	return func(ctx huma.Context, next func(huma.Context)) {
		e := s.CheckMapSession(ctx.Context(), func(name string) string {
			c, err := huma.ReadCookie(ctx, name)
			if err != nil {
				return ""
			}
			return c.Value
		})
		if e != nil {
			WriteError(ctx, e)
			return
		}
		next(ctx)
	}
}
