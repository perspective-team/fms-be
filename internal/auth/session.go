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
	"github.com/perspective-team/fms-be/internal/shift"
	"github.com/perspective-team/fms-be/internal/siteclock"
	"github.com/perspective-team/fms-be/internal/sitestate"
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
	// tabletRenewAfter: a tablet login in use is renewed at most this often (old RENEW_AFTER_MS).
	tabletRenewAfter = time.Hour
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
	state  *sitestate.Provider // shift calendar for the requests without site state in their context
	maps   mapSessions
}

// NewStore builds the Store of a site on the pool and the Redis number of that site.
func NewStore(core *Core, siteID string, pool *pgxpool.Pool, rdb redis.Cmdable) *Store {
	return &Store{cookies: core.cookies, core: core, siteID: siteID, pool: pool, rdb: rdb, state: sitestate.NewProvider(pool, rdb).WithSite(siteID)}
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

// CurrentTablet is old requireTablet for the raw SSE handler, before the stream opens: nil without a session that may still
// be used; on success the tablet is recorded as seen and a renewed cookie goes into h.
func (s *Store) CurrentTablet(ctx context.Context, h http.Header, r *http.Request) (*TabletSession, error) {
	t, renewed, err := s.requireTablet(ctx, RequestToken(r, KindTablet))
	if renewed {
		s.SetCookie(h, KindTablet, t.Token)
	}
	return t, err
}

// requireTablet is the session of token when it may still be used, nil when the operator must log in again. A login lasts
// 13 h from the last renewal; it is renewed, at most once an hour, while the session is live and its operator active, so
// one login that goes on into the next shift is not cut off at work. renewed: the caller sends the cookie again.
func (s *Store) requireTablet(ctx context.Context, token string) (t *TabletSession, renewed bool, err error) {
	hash, ok := hashToken(token)
	if !ok {
		return nil, false, nil
	}
	o, err := tabletOwner(ctx, s.pool, hash)
	if err != nil || o == nil || !o.Open {
		return nil, false, err
	}
	if live, err := s.withinLogin(ctx, string(o.ShiftDate), o.ShiftCode); err != nil || !live {
		return nil, false, err
	}
	if err := s.TouchTablet(ctx, o.SessionID); err != nil {
		return nil, false, err
	}
	if o.OperatorActive {
		if renewed, err = renewTablet(ctx, s.pool, hash); err != nil {
			return nil, false, err
		}
	}
	return o.session(token), renewed, nil
}

// TabletOwner is the operator and session a token of this site names, also when that session is closed or past its limit
// (old cookieOwner and logout); nil when the token is not one of this site.
func (s *Store) TabletOwner(ctx context.Context, token string) (*TabletSession, error) {
	hash, ok := hashToken(token)
	if !ok {
		return nil, nil
	}
	o, err := tabletOwner(ctx, s.pool, hash)
	if err != nil || o == nil {
		return nil, err
	}
	return o.session(token), nil
}

// LiveTablet reports whether an operator session may still be used: open in the database and not past the longest login
// (old liveSession).
func (s *Store) LiveTablet(ctx context.Context, sessionID int64) (bool, error) {
	date, code, err := openSessionShift(ctx, s.pool, sessionID)
	if err != nil || date == "" {
		return false, err
	}
	return s.withinLogin(ctx, date, code)
}

// withinLogin: a login lasts at most to the end of the shift after its own. The limit always comes from the session row,
// the token does not carry it.
func (s *Store) withinLogin(ctx context.Context, shiftDate, shiftCode string) (bool, error) {
	cal := sitestate.From(ctx).Calendar
	if cal.Loc == nil { // the tablet stream runs outside the site state middleware
		st, err := s.state.Current(ctx)
		if err != nil {
			return false, fmt.Errorf("auth: jadwal shift: %w", err)
		}
		cal = st.Calendar
	}
	end, err := cal.SessionExpiresAt(shiftDate, shift.Code(shiftCode))
	if err != nil {
		return false, fmt.Errorf("auth: batas sesi tablet: %w", err)
	}
	return !siteclock.Now(ctx, s.rdb).After(end), nil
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
