// Package auth holds the login sessions of the control room and the tablet (A:server/auth/session.ts, guard.ts,
// access.ts and requireTablet of A:server/modules/tablet/tablet.service.ts). Decision D-P4-1: a session is a random
// token stored as SHA-256 in auth_session; the same token works as cookie (web) or Authorization: Bearer (Android).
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
	"github.com/perspective-team/fms-be/internal/platform/config"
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

// Kind is the session kind, also the auth_session.kind value.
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

// ControlUser is a valid control room session (old ControlSession): role and name come from app_user.
type ControlUser struct {
	UserID, Role, Name string
}

// TabletSession is a valid tablet session (old TabletSession). Token is the one the request used, so logout and
// shift end can revoke it (D-P4-4); it is never logged or serialised.
type TabletSession struct {
	UnitID, OperatorID string
	SessionID          int64
	Token              string `json:"-"`
}

// Store issues, checks and revokes sessions. Safe for concurrent use; one per process.
type Store struct {
	pool   *pgxpool.Pool
	rdb    redis.Cmdable
	secure bool
	access *AccessCache
	now    func() time.Time // wall clock of the cookie Expires (Date.now()); tests replace it
}

// NewStore builds the Store and its role access cache.
func NewStore(pool *pgxpool.Pool, rdb redis.Cmdable, cfg config.Config) *Store {
	return &Store{pool: pool, rdb: rdb, secure: cfg.CookieSecure, access: NewAccessCache(pool, rdb), now: time.Now}
}

// Access is the process cache of role access (old getRoleAccess / invalidateRoleAccess).
func (s *Store) Access() *AccessCache { return s.access }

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

func (s *Store) issue(ctx context.Context, n newSession) (string, error) {
	token, hash := newToken()
	if err := insertSession(ctx, s.pool, hash, n, sessionTTL); err != nil {
		return "", err
	}
	return token, nil
}

// IssueControl starts a control room session for userID and returns its token.
func (s *Store) IssueControl(ctx context.Context, userID string) (string, error) {
	return s.issue(ctx, newSession{kind: KindControl, userID: &userID})
}

// IssueTablet starts a tablet session bound to one open operator_session and returns its token.
func (s *Store) IssueTablet(ctx context.Context, unitID, operatorID string, operatorSessionID int64) (string, error) {
	return s.issue(ctx, newSession{kind: KindTablet, unitID: &unitID, operatorID: &operatorID, operatorSessionID: &operatorSessionID})
}

// Revoke ends the session of token. Unknown, malformed or already revoked tokens are not an error.
func (s *Store) Revoke(ctx context.Context, token string) error {
	hash, ok := hashToken(token)
	if !ok {
		return nil
	}
	return revokeSession(ctx, s.pool, hash)
}

// SessionUserID is the user a live control token names, active or not ("" when none): what the old logout read
// from the cookie (session.userId) to write the audit row.
func (s *Store) SessionUserID(ctx context.Context, token string) (string, error) {
	hash, ok := hashToken(token)
	if !ok {
		return "", nil
	}
	return sessionUserID(ctx, s.pool, hash)
}

// Live reports whether token is a live session of kind, whatever the state of its user or operator_session (the map
// tiles: old hasSession only unsealed the cookie). A malformed token is false without a DB read.
func (s *Store) Live(ctx context.Context, kind Kind, token string) (bool, error) {
	hash, ok := hashToken(token)
	if !ok {
		return false, nil
	}
	return liveSession(ctx, s.pool, hash, kind)
}

// SetCookie appends the session cookie the way iron-session's session.save() did through Next's cookie store:
// same attributes, order and spelling (see TestCookieAttributesMatchIronSession for the sources).
func (s *Store) SetCookie(h http.Header, kind Kind, token string) {
	expires := s.now().Add(cookieMaxAge).UTC().Format(http.TimeFormat)
	h.Add("Set-Cookie", kind.CookieName()+"="+token+"; Path=/; Expires="+expires+
		"; Max-Age="+strconv.Itoa(int(cookieMaxAge.Seconds()))+s.flags())
}

// ClearCookie appends the delete cookie of iron-session's session.destroy(): empty value, Max-Age=0, no Expires.
func (s *Store) ClearCookie(h http.Header, kind Kind) {
	h.Add("Set-Cookie", kind.CookieName()+"=; Path=/; Max-Age=0"+s.flags())
}

func (s *Store) flags() string {
	if s.secure {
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

// CurrentUser is old currentUser for the raw SSE handlers: nil without a valid session or for an inactive user.
func (s *Store) CurrentUser(ctx context.Context, r *http.Request) (*ControlUser, error) {
	return s.userOf(ctx, RequestToken(r, KindControl))
}

// CurrentTablet is old requireTablet for the raw SSE handlers: nil without a valid session; on success it records
// the tablet as seen (touchTablet), like requireTablet did.
func (s *Store) CurrentTablet(ctx context.Context, r *http.Request) (*TabletSession, error) {
	return s.tabletOf(ctx, RequestToken(r, KindTablet))
}

// UserByToken is the user of a control room token: nil for an empty, unknown or revoked token or an inactive user.
func (s *Store) UserByToken(ctx context.Context, token string) (*ControlUser, error) {
	return s.userOf(ctx, token)
}

func (s *Store) userOf(ctx context.Context, token string) (*ControlUser, error) {
	hash, ok := hashToken(token)
	if !ok {
		return nil, nil
	}
	u, err := controlUser(ctx, s.pool, hash)
	if err != nil || u == nil || !u.IsActive {
		return nil, err
	}
	return &ControlUser{UserID: u.ID, Role: u.Role, Name: u.FullName}, nil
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
