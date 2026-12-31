package auth

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
)

type userKey struct{}

type tabletKey struct{}

// UserFrom is the session stored by RequireUser or RequireAccess, the zero value outside such a route.
func UserFrom(ctx context.Context) ControlUser {
	u, _ := ctx.Value(userKey{}).(ControlUser)
	return u
}

// TabletFrom is the session stored by RequireTablet, the zero value outside such a route.
func TabletFrom(ctx context.Context) TabletSession {
	t, _ := ctx.Value(tabletKey{}).(TabletSession)
	return t
}

// TabletLoginRequired is the 401 of old loginRequired (A:server/modules/tablet/tablet.service.ts:104).
func TabletLoginRequired(ctx context.Context) *apperr.Error {
	return apperr.New(apperr.CodeTabletLoginRequired,
		i18n.Tr(ctx, "Operator belum masuk di tablet ini. Pilih nama dan masukkan PIN."), nil)
}

func humaToken(ctx huma.Context, kind Kind) string {
	value := ""
	if c, err := huma.ReadCookie(ctx, kind.CookieName()); err == nil {
		value = c.Value
	}
	return PickToken(ctx.Header("Authorization"), value)
}

// RequireSession is requireAccountSites for the routes without a site: 401 without a valid session, 403 while the
// password must be changed. SessionFrom gives the session.
func RequireSession(c *Core) func(huma.Context, func(huma.Context)) {
	return func(ctx huma.Context, next func(huma.Context)) {
		s, err := c.RequireSession(ctx.Context(), humaToken(ctx, KindControl))
		if err != nil {
			WriteError(ctx, AsError(ctx.Context(), err))
			return
		}
		next(huma.WithValue(ctx, sessionKey{}, s))
	}
}

// requireAccount only asks for a valid session (currentAccount): an account that must change its password passes.
func requireAccount(c *Core) func(huma.Context, func(huma.Context)) {
	return func(ctx huma.Context, next func(huma.Context)) {
		s, err := c.Session(ctx.Context(), humaToken(ctx, KindControl))
		switch {
		case err != nil:
			WriteError(ctx, apperr.Internal(ctx.Context(), err))
		case s == nil:
			WriteError(ctx, apperr.Unauthorized(ctx.Context()))
		default:
			next(huma.WithValue(ctx, sessionKey{}, s))
		}
	}
}

// SessionFrom is the control room session of the request, nil when no middleware read one.
func SessionFrom(ctx context.Context) *Session {
	s, _ := ctx.Value(sessionKey{}).(*Session)
	return s
}

// RequireUser is old requireUser as Huma middleware: 401 without a valid session, 403 while the password must be
// changed, 404 when the account may not open this site, 403 when the role may only look and the request is not a read.
func RequireUser(s *Store) func(huma.Context, func(huma.Context)) {
	return func(ctx huma.Context, next func(huma.Context)) {
		if c, _, ok := requireUser(ctx, s); ok {
			next(c)
		}
	}
}

// RequireAccess is old requireAccess: RequireUser, then 403 when keys are given and the role has none of them. The
// access map is read even without keys, like the old guard (a DB failure there is a 500).
func RequireAccess(s *Store, keys ...string) func(huma.Context, func(huma.Context)) {
	return func(ctx huma.Context, next func(huma.Context)) {
		c, u, ok := requireUser(ctx, s)
		if !ok {
			return
		}
		m, err := s.Access().Get(ctx.Context())
		if err != nil {
			WriteError(ctx, apperr.Internal(ctx.Context(), err))
			return
		}
		if len(keys) > 0 && !hasAny(m, u.Role, keys) {
			WriteError(ctx, apperr.Forbidden(ctx.Context()))
			return
		}
		next(c)
	}
}

// RequireRole is a role check that is not a menu key (the old requireDeveloper): RequireUser, then 403 unless the user's
// role is one of roles, whatever the access map says (admin is refused too).
func RequireRole(s *Store, roles ...string) func(huma.Context, func(huma.Context)) {
	return func(ctx huma.Context, next func(huma.Context)) {
		c, u, ok := requireUser(ctx, s)
		if !ok {
			return
		}
		if !slices.Contains(roles, u.Role) {
			WriteError(ctx, apperr.Forbidden(ctx.Context()))
			return
		}
		next(c)
	}
}

// requireUser writes the refusal itself and reports whether the request may go on, with the user in the context.
func requireUser(ctx huma.Context, s *Store) (huma.Context, ControlUser, bool) {
	sess, u, err := s.core.Authorize(ctx.Context(), humaToken(ctx, KindControl), s.siteID, ctx.Method())
	if err != nil {
		WriteError(ctx, AsError(ctx.Context(), err))
		return nil, ControlUser{}, false
	}
	return huma.WithValue(huma.WithValue(ctx, sessionKey{}, sess), userKey{}, *u), *u, true
}

// AsError is err when it is one of ours, else a 500.
func AsError(ctx context.Context, err error) *apperr.Error {
	var e *apperr.Error
	if errors.As(err, &e) {
		return e
	}
	return apperr.Internal(ctx, err)
}

func hasAny(m access.Map, role string, keys []string) bool {
	for _, k := range keys {
		if access.CanAccess(m, role, k) {
			return true
		}
	}
	return false
}

// RequireTablet is old requireTablet: 401 TABLET_LOGIN_REQUIRED without a tablet session that may still be used (its
// operator_session open and within the longest login); on success the tablet is recorded as seen (touchTablet) and, at
// most once an hour, the login renewed.
func RequireTablet(s *Store) func(huma.Context, func(huma.Context)) {
	return withTablet(func(ctx huma.Context, token string) (*TabletSession, error) {
		t, renewed, err := s.requireTablet(ctx.Context(), token)
		if renewed {
			h := http.Header{}
			s.SetCookie(h, KindTablet, t.Token)
			ctx.AppendHeader("Set-Cookie", h.Get("Set-Cookie"))
		}
		return t, err
	})
}

// RequireTabletOwner only asks whose token it is: the operator session may be closed or past its limit (old cookieOwner).
func RequireTabletOwner(s *Store) func(huma.Context, func(huma.Context)) {
	return withTablet(func(ctx huma.Context, token string) (*TabletSession, error) {
		return s.TabletOwner(ctx.Context(), token)
	})
}

func withTablet(find func(huma.Context, string) (*TabletSession, error)) func(huma.Context, func(huma.Context)) {
	return func(ctx huma.Context, next func(huma.Context)) {
		t, err := find(ctx, humaToken(ctx, KindTablet))
		if err != nil {
			WriteError(ctx, apperr.Internal(ctx.Context(), err))
			return
		}
		if t == nil {
			WriteError(ctx, TabletLoginRequired(ctx.Context()))
			return
		}
		next(huma.WithValue(ctx, tabletKey{}, *t))
	}
}

// WriteError writes the error contract from middleware (Huma's transformers do not run here), logging 5xx causes
// like httpx does. Causes come from pgx and go-redis and never carry the token or its hash.
func WriteError(ctx huma.Context, e *apperr.Error) {
	if e.GetStatus() >= http.StatusInternalServerError {
		slog.ErrorContext(ctx.Context(), "server error", "request_id", httpx.RequestIDFrom(ctx.Context()),
			"method", ctx.Method(), "path", ctx.URL().Path, "err", e.Err)
	}
	b, _ := e.MarshalJSON() // only strings, cannot fail; not json.Marshal, which would HTML-escape again
	ctx.SetHeader("Content-Type", "application/json")
	ctx.SetStatus(e.GetStatus())
	_, _ = ctx.BodyWriter().Write(b)
}
