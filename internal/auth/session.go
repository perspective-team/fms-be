// Package auth holds the login sessions of the control room and the tablet (A:server/auth/session.ts, guard.ts,
// access.ts, A:server/sites.ts and requireTablet of A:server/modules/tablet/tablet.service.ts). Decision D-P4-1: a
// session is a random token stored as SHA-256; the same token works as cookie (web) or Authorization: Bearer (Android).
// Control room sessions belong to an account and live in core.auth_session (Core); tablet sessions belong to one site and
// live in the auth_session of its schema (Store), so the token of one site does not exist on another.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/siteclock"
)

// Cookie names (A:server/auth/session.ts:12-13).
const (
	CookieControl = "fms_session"
	CookieTablet  = "fms_tablet"
)

const (
	// sessionTTL is TTL_S (A:server/auth/session.ts:16): 12 hours plus a margin, one shift.
	sessionTTL = 13 * time.Hour
	// cookieMaxAge is iron-session's computeCookieMaxAge(ttl) = ttl - 60 s (iron-session 9.0.1 dist/index.js:33-36).
	cookieMaxAge = sessionTTL - 60*time.Second
	// tokenBytes is the random part of a token (D-P4-1).
	tokenBytes = 32
	// tabletSeenTTL is the EX of tablet:seen (old touchTablet, tablet.service.ts:93).
	tabletSeenTTL = 86400 * time.Second
)

// Kind is the session kind.
type Kind string

// Session kinds.
const (
	KindControl Kind = "control"
	KindTablet  Kind = "tablet"
)

// CookieName is the cookie that carries a session of this kind.
func (k Kind) CookieName() string {
	if k == KindTablet {
		return CookieTablet
	}
	return CookieControl
}

// ControlUser is a valid control room session on one site (old ControlSession). Role may be a custom role; BaseRole is
// always a built-in one and decides which alerts the user gets.
type ControlUser struct {
	UserID, Role, BaseRole, Name string
}

// TabletSession is a valid tablet session (old TabletSession). Token is the one the request used, so logout and
// shift end can revoke it (D-P4-4); it is never logged or serialised.
type TabletSession struct {
	UnitID, OperatorID string
	SessionID          int64
	Token              string `json:"-"`
}

// Store is the session side of one site: its tablet sessions, and the control room sessions of Core seen from this site.
// Safe for concurrent use; one per site.
type Store struct {
	cookies
	core   *Core
	siteID string
	pool   *pgxpool.Pool
	rdb    redis.Cmdable
	maps   mapSessions
}

// NewStore builds the Store of a site on the pool and the Redis number of that site.
func NewStore(core *Core, siteID string, pool *pgxpool.Pool, rdb redis.Cmdable) *Store {
	return &Store{cookies: core.cookies, core: core, siteID: siteID, pool: pool, rdb: rdb}
}

// Access is the process cache of role access (old getRoleAccess / invalidateRoleAccess), the same one for every site.
func (s *Store) Access() *AccessCache { return s.core.access }

// SiteID is the site of the Store.
func (s *Store) SiteID() string { return s.siteID }

// Core is the login side all sites share.
func (s *Store) Core() *Core { return s.core }

func newToken() (token string, hash []byte) {
	b := make([]byte, tokenBytes)
	_, _ = rand.Read(b) // never fails (crypto/rand doc)
	h := sha256.Sum256(b)
	return base64.RawURLEncoding.EncodeToString(b), h[:]
}

// hashToken is the stored form of a token; ok false when it cannot be one of ours (no DB read needed).
func hashToken(token string) (hash []byte, ok bool) {
	b, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(b) != tokenBytes {
		return nil, false
	}
	h := sha256.Sum256(b)
	return h[:], true
}

// IssueTablet starts a tablet session bound to one open operator_session and returns its token.
func (s *Store) IssueTablet(ctx context.Context, unitID, operatorID string, operatorSessionID int64) (string, error) {
	token, hash := newToken()
	if err := insertTabletSession(ctx, s.pool, hash, unitID, operatorID, operatorSessionID); err != nil {
		return "", err
	}
	return token, nil
}

// Revoke ends the tablet session of token. Unknown, malformed or already revoked tokens are not an error.
func (s *Store) Revoke(ctx context.Context, token string) error {
	hash, ok := hashToken(token)
	if !ok {
		return nil
	}
	return revokeSession(ctx, s.pool, hash)
}

// cookies writes the session cookies.
type cookies struct {
	secure bool
	now    func() time.Time // wall clock of the cookie Expires (Date.now()); tests replace it
}

// SetCookie appends the session cookie the way iron-session's session.save() did through Next's cookie store:
// same attributes, order and spelling (see TestCookieAttributesMatchIronSession for the sources).
func (c cookies) SetCookie(h http.Header, kind Kind, token string) {
	expires := c.now().Add(cookieMaxAge).UTC().Format(http.TimeFormat)
	h.Add("Set-Cookie", kind.CookieName()+"="+token+"; Path=/; Expires="+expires+
		"; Max-Age="+strconv.Itoa(int(cookieMaxAge.Seconds()))+c.flags())
}

// ClearCookie appends the delete cookie of iron-session's session.destroy(): empty value, Max-Age=0, no Expires.
func (c cookies) ClearCookie(h http.Header, kind Kind) {
	h.Add("Set-Cookie", kind.CookieName()+"=; Path=/; Max-Age=0"+c.flags())
}

func (c cookies) flags() string {
	if c.secure {
		return "; Secure; HttpOnly; SameSite=lax"
	}
	return "; HttpOnly; SameSite=lax"
}

// PickToken is the token of a request: the Bearer token when the Authorization header is Bearer (it wins over the
// cookie, D-P4-4, even when empty or invalid), else the cookie value.
func PickToken(authorization, cookie string) string {
	if token, ok := httpx.BearerToken(authorization); ok {
		return token
	}
	return cookie
}

// RequestToken is PickToken for a plain request and the cookie of kind.
func RequestToken(r *http.Request, kind Kind) string {
	value := ""
	if c, err := r.Cookie(kind.CookieName()); err == nil {
		value = c.Value
	}
	return PickToken(r.Header.Get("Authorization"), value)
}

// CurrentUser is requireUser for the raw SSE handler: the error is the one to send (401, 403 or 404).
func (s *Store) CurrentUser(ctx context.Context, r *http.Request) (*ControlUser, error) {
	_, u, err := s.core.Authorize(ctx, RequestToken(r, KindControl), s.siteID, r.Method)
	return u, err
}

// Recheck reads the access of token again for a stream that stays open (userForSite): nil when the account may no longer
// open the site.
func (s *Store) Recheck(ctx context.Context, token string) (*ControlUser, error) {
	sess, err := s.core.freshSession(ctx, token)
	if err != nil || sess == nil {
		return nil, err
	}
	return sess.At(s.siteID), nil
}

// CurrentTablet is old requireTablet for the raw SSE handlers: nil without a valid session; on success it records
// the tablet as seen (touchTablet), like requireTablet did.
func (s *Store) CurrentTablet(ctx context.Context, r *http.Request) (*TabletSession, error) {
	return s.tabletOf(ctx, RequestToken(r, KindTablet))
}

func (s *Store) tabletOf(ctx context.Context, token string) (*TabletSession, error) {
	t, err := s.PeekTablet(ctx, token)
	if err != nil || t == nil {
		return nil, err
	}
	if err := s.TouchTablet(ctx, t.SessionID); err != nil {
		return nil, err
	}
	return t, nil
}

// PeekTablet is the valid tablet session of token (operator_session still open) without recording the tablet as
// seen: old logout read the cookie and the open row but never called touchTablet. nil when there is none.
func (s *Store) PeekTablet(ctx context.Context, token string) (*TabletSession, error) {
	hash, ok := hashToken(token)
	if !ok {
		return nil, nil
	}
	t, err := tabletSession(ctx, s.pool, hash)
	if err != nil || t == nil {
		return nil, err
	}
	return &TabletSession{UnitID: t.UnitID, OperatorID: t.OperatorID, SessionID: t.OperatorSessionID, Token: token}, nil
}

// tabletSeen is the tablet:seen value, field order of touchTablet's object literal (tablet.service.ts:92).
type tabletSeen struct {
	Wall int64 `json:"wall"`
	Sim  int64 `json:"sim"`
}

// TouchTablet is old touchTablet: tablet:seen:<sid> = {"wall": wall clock ms, "sim": site clock ms} EX 86400.
// A Redis error fails the request, as the old await did.
func (s *Store) TouchTablet(ctx context.Context, sessionID int64) error {
	b, err := jsjson.Marshal(tabletSeen{Wall: s.now().UnixMilli(), Sim: siteclock.Now(ctx, s.rdb).UnixMilli()})
	if err != nil {
		return fmt.Errorf("auth: tablet:seen: %w", err)
	}
	if err := s.rdb.Set(ctx, realtime.KeyTabletSeen(sessionID), b, tabletSeenTTL).Err(); err != nil {
		return fmt.Errorf("auth: tablet:seen: %w", err)
	}
	return nil
}
