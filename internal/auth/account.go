package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/platform/config"
	"github.com/perspective-team/fms-be/internal/platform/redisx"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/site"
)

const (
	// renewEvery and renewMax are the hour and RENEW_MAX_MS of renewSession: a session in use is extended at most once an
	// hour and ends 30 days after the login whatever happens, so a stolen one does not live forever.
	renewEvery = time.Hour
	renewMax   = 30 * 24 * time.Hour
	stampLen   = 16
	// notifyTimeout is NOTIFY_TIMEOUT_MS: how long each message after a save may take; the rows are saved by then.
	notifyTimeout  = time.Second
	siteKindAccess = "access"
)

// Account is an account of schema core (old AccountRow).
type Account struct {
	ID, FullName string
	Title        *string
	// GlobalRole opens every site (developer or central_admin), nil for an account with a role per site.
	GlobalRole         *string
	IsDemo             bool
	MustChangePassword bool
}

// AccountSite is a site an account may open, with its role there.
type AccountSite struct {
	site.Row
	RoleID, BaseRole string
}

// Session is a valid control room session: the account and the sites it may open, none while it must change its
// password (accountSites, A:server/sites.ts).
type Session struct {
	Account Account
	Sites   []AccountSite

	token              string
	loginAt, renewedAt time.Time
}

// At is the account on one site, nil when it may not open it (userAt).
func (s *Session) At(siteID string) *ControlUser {
	for _, x := range s.Sites {
		if x.ID == siteID {
			return &ControlUser{UserID: s.Account.ID, Name: s.Account.FullName, Role: x.RoleID, BaseRole: x.BaseRole}
		}
	}
	return nil
}

// Core is the login side all sites share: accounts, control room sessions and the role access, on schema core and Redis
// number 0. One per process. Safe for concurrent use.
type Core struct {
	cookies
	pool   *pgxpool.Pool
	rdb    redis.Cmdable
	sites  *site.List
	access *AccessCache
}

// NewCore builds the Core. pool is the core account, rdb is Redis number 0.
func NewCore(pool *pgxpool.Pool, rdb redis.Cmdable, sites *site.List, cfg config.Config) *Core {
	return &Core{
		cookies: cookies{secure: cfg.CookieSecure, now: time.Now}, pool: pool, rdb: rdb, sites: sites,
		access: NewAccessCache(pool, rdb),
	}
}

// Access is the process cache of the roles and what they may open (old getRoleAccess, getRoles, invalidateRoleAccess).
func (c *Core) Access() *AccessCache { return c.access }

// AnnounceAccess makes a committed change of the roles count at once (announce, M:access/access.service.ts): this process,
// the other processes (the version in Redis number 0) and the browsers of every active site. Each message has
// notifyTimeout; a failure is logged and does not fail the request, the others catch up within 30 s.
func (c *Core) AnnounceAccess(ctx context.Context) {
	c.access.Invalidate()
	notify(ctx, "naikkan versi", func(ctx context.Context) error {
		return c.rdb.Incr(ctx, realtime.KeyAccessVersion).Err()
	})
	notify(ctx, "kirim event", func(ctx context.Context) error { return c.publishAll(ctx, siteKindAccess) })
}

// publishAll sends a site_changed event to every active site (publishUiAll).
func (c *Core) publishAll(ctx context.Context, kind string) error {
	rows, err := c.sites.All(ctx)
	if err != nil {
		return err
	}
	payload, err := jsjson.Marshal(realtime.Event{Type: realtime.EventSiteChanged, Data: realtime.SiteChanged{Kind: kind}})
	if err != nil {
		return err
	}
	_, err = c.rdb.Pipelined(ctx, func(p redis.Pipeliner) error {
		for _, r := range rows {
			if r.IsActive {
				p.Publish(ctx, realtime.SiteChannel(r.ID, realtime.ChannelUIEvents), payload)
			}
		}
		return nil
	})
	return err
}

func notify(ctx context.Context, what string, fn func(context.Context) error) {
	_, err := redisx.Race(ctx, notifyTimeout, func(ctx context.Context) (struct{}, error) { return struct{}{}, fn(ctx) })
	if err != nil {
		slog.WarnContext(ctx, "hak akses tersimpan, "+what+" gagal", "err", err)
	}
}

// Pool is the pool of the core account, for the services that write to schema core.
func (c *Core) Pool() *pgxpool.Pool { return c.pool }

// Sites is the list of sites.
func (c *Core) Sites() *site.List { return c.sites }

// PasswordStamp is the short mark of a password hash that a session carries (passwordStamp): another password, another
// mark. The hash itself never leaves the server.
func PasswordStamp(hash string) string {
	sum := sha256.Sum256([]byte(hash))
	return hex.EncodeToString(sum[:])[:stampLen]
}

// IssueControl starts a control room session and returns its token. stamp is the PasswordStamp of the password that was
// just checked, not of the one in the database now: a reset in between must win.
func (c *Core) IssueControl(ctx context.Context, accountID, stamp string) (string, error) {
	token, hash := newToken()
	if err := insertCoreSession(ctx, c.pool, hash, accountID, stamp); err != nil {
		return "", err
	}
	return token, nil
}

// Revoke ends the control room session of token. Unknown, malformed or already revoked tokens are not an error.
func (c *Core) Revoke(ctx context.Context, token string) error {
	hash, ok := hashToken(token)
	if !ok {
		return nil
	}
	return revokeCoreSession(ctx, c.pool, hash)
}

type sessionKey struct{}

// WithSession returns ctx carrying a session that was just read, so the handlers of the same request do not read it again.
func WithSession(ctx context.Context, s *Session) context.Context {
	return context.WithValue(ctx, sessionKey{}, s)
}

// Session is the session of token, nil when there is no valid one: unknown, expired or revoked token, inactive account,
// another password than at login, or a demo account while the quick login is off (activeAccount). Within a request it is
// read once.
func (c *Core) Session(ctx context.Context, token string) (*Session, error) {
	if s, _ := ctx.Value(sessionKey{}).(*Session); s != nil && s.token == token {
		return s, nil
	}
	return c.freshSession(ctx, token)
}

// freshSession always reads the database: a stream that stays open must see access that was taken away.
func (c *Core) freshSession(ctx context.Context, token string) (*Session, error) {
	hash, ok := hashToken(token)
	if !ok {
		return nil, nil
	}
	row, err := coreSession(ctx, c.pool, hash)
	if err != nil || row == nil {
		return nil, err
	}
	s, err := c.accountSites(ctx, row.AccountID, row.PasswordStamp)
	if err != nil || s == nil {
		return nil, err
	}
	s.token, s.loginAt, s.renewedAt = token, row.CreatedAt, row.RenewedAt
	return s, nil
}

// accountSites reads the account and its sites on every call: access that was taken away counts at the next request. Only
// the names of the sites come from the cached list.
func (c *Core) accountSites(ctx context.Context, id, stamp string) (*Session, error) {
	a, err := findAccount(ctx, c.pool, id)
	if err != nil {
		return nil, err
	}
	if a == nil || !a.IsActive || PasswordStamp(a.PasswordHash) != stamp || (a.IsDemo && !a.QuickLogin) {
		return nil, nil
	}
	s := &Session{Account: Account{
		ID: a.ID, FullName: a.FullName, Title: a.Title, GlobalRole: a.GlobalRole, IsDemo: a.IsDemo,
		MustChangePassword: a.MustChangePassword,
	}}
	if a.MustChangePassword {
		return s, nil
	}
	grants, err := accountGrants(ctx, c.pool, id)
	if err != nil {
		return nil, err
	}
	all, err := c.sites.All(ctx)
	if err != nil {
		return nil, err
	}
	for _, g := range grants {
		i := slices.IndexFunc(all, func(r site.Row) bool { return r.ID == g.SiteID })
		if g.IsActive && i >= 0 {
			s.Sites = append(s.Sites, AccountSite{Row: all[i], RoleID: g.RoleID, BaseRole: g.BaseRole})
		}
	}
	return s, nil
}

// Renew extends a session that is in use (renewSession) and sets its cookie again; the first time at once,
// then at most once an hour, and never past renewMax.
func (c *Core) Renew(ctx context.Context, h http.Header, s *Session) error {
	now := c.now()
	if now.Sub(s.loginAt) > renewMax || now.Sub(s.renewedAt) < renewEvery {
		return nil
	}
	hash, ok := hashToken(s.token)
	if !ok {
		return nil
	}
	if err := extendCoreSession(ctx, c.pool, hash); err != nil {
		return err
	}
	c.SetCookie(h, KindControl, s.token)
	return nil
}

// SiteNotFound is the 404 of a site that does not exist and of one the account may not open: the same answer, so nobody
// can find out the names of other sites.
func SiteNotFound(ctx context.Context) *apperr.Error {
	return apperr.NotFound(ctx, i18n.Tr(ctx, "Site"))
}

// PasswordChangeRequired is Errors.passwordChangeRequired.
func PasswordChangeRequired(ctx context.Context) *apperr.Error {
	return apperr.New(apperr.CodePasswordChangeRequired,
		i18n.Tr(ctx, "Password harus diganti dulu. Buka halaman utama."), nil)
}

func readOnlyRole(ctx context.Context) *apperr.Error {
	return apperr.New(apperr.CodeForbidden,
		i18n.Tr(ctx, "Role Owner hanya bisa melihat. Minta admin kalau ada data yang perlu diubah."), nil)
}

// RequireSession is requireAccountSites: 401 without a session, 403 while the password must be changed.
func (c *Core) RequireSession(ctx context.Context, token string) (*Session, error) {
	s, err := c.Session(ctx, token)
	switch {
	case err != nil:
		return nil, apperr.Internal(ctx, err)
	case s == nil:
		return nil, apperr.Unauthorized(ctx)
	case s.Account.MustChangePassword:
		return nil, PasswordChangeRequired(ctx)
	}
	return s, nil
}

// Authorize is requireUser for one site: 401, 403 and 404 as above, and the one place where a role that may only look is
// stopped (every method but GET and HEAD is 403).
func (c *Core) Authorize(ctx context.Context, token, siteID, method string) (*Session, *ControlUser, error) {
	s, err := c.RequireSession(ctx, token)
	if err != nil {
		return nil, nil, err
	}
	u := s.At(siteID)
	if u == nil {
		return nil, nil, SiteNotFound(ctx)
	}
	if access.ReadOnly(u.Role) && method != http.MethodGet && method != http.MethodHead {
		return nil, nil, readOnlyRole(ctx)
	}
	return s, u, nil
}
