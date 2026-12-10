package auth

import (
	"context"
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

// RequireUser is old requireUser as Huma middleware: 401 UNAUTHORIZED without a valid session.
func RequireUser(s *Store) func(huma.Context, func(huma.Context)) {
	return func(ctx huma.Context, next func(huma.Context)) {
		if u, ok := requireUser(ctx, s); ok {
			next(huma.WithValue(ctx, userKey{}, u))
		}
	}
}

// RequireAccess is old requireAccess: 401 without a valid session, then 403 when keys are given and the role has
// none of them. The access map is read even without keys, like the old guard (a DB failure there is a 500).
func RequireAccess(s *Store, keys ...string) func(huma.Context, func(huma.Context)) {
	return func(ctx huma.Context, next func(huma.Context)) {
		u, ok := requireUser(ctx, s)
		if !ok {
			return
		}
		m, err := s.access.Get(ctx.Context())
		if err != nil {
			writeErr(ctx, internal(err))
			return
		}
		if len(keys) > 0 && !hasAny(m, u.Role, keys) {
			writeErr(ctx, apperr.Forbidden(ctx.Context()))
			return
		}
		next(huma.WithValue(ctx, userKey{}, u))
	}
}

// RequireRole is a role check that is not a menu key (the old requireDeveloper of the site profile): 401 without a
// valid session, then 403 unless the user's role is one of roles, whatever the access map says (admin is refused too).
func RequireRole(s *Store, roles ...string) func(huma.Context, func(huma.Context)) {
	return func(ctx huma.Context, next func(huma.Context)) {
		u, ok := requireUser(ctx, s)
		if !ok {
			return
		}
		if !slices.Contains(roles, u.Role) {
			writeErr(ctx, apperr.Forbidden(ctx.Context()))
			return
		}
		next(huma.WithValue(ctx, userKey{}, u))
	}
}

// requireUser writes the 401 (or the 500) itself and reports whether the request may go on.
func requireUser(ctx huma.Context, s *Store) (ControlUser, bool) {
	u, err := s.userOf(ctx.Context(), humaToken(ctx, KindControl))
	if err != nil {
		writeErr(ctx, internal(err))
		return ControlUser{}, false
	}
	if u == nil {
		writeErr(ctx, apperr.Unauthorized(ctx.Context()))
		return ControlUser{}, false
	}
	return *u, true
}

func hasAny(m access.Map, role string, keys []string) bool {
	for _, k := range keys {
		if access.CanAccess(m, role, k) {
			return true
		}
	}
	return false
}

// RequireTablet is old requireTablet: 401 TABLET_LOGIN_REQUIRED without a valid tablet session whose
// operator_session is open; on success the tablet is recorded as seen (touchTablet).
func RequireTablet(s *Store) func(huma.Context, func(huma.Context)) {
	return func(ctx huma.Context, next func(huma.Context)) {
		t, err := s.tabletOf(ctx.Context(), humaToken(ctx, KindTablet))
		if err != nil {
			writeErr(ctx, internal(err))
			return
		}
		if t == nil {
			writeErr(ctx, TabletLoginRequired(ctx.Context()))
			return
		}
		next(huma.WithValue(ctx, tabletKey{}, *t))
	}
}

func internal(err error) *apperr.Error {
	return apperr.New(apperr.CodeInternal, apperr.InternalMessage, err)
}

// writeErr writes the error contract from middleware (Huma's transformers do not run here), logging 5xx causes
// like httpx does. Causes come from pgx and go-redis and never carry the token or its hash.
func writeErr(ctx huma.Context, e *apperr.Error) {
	if e.GetStatus() >= http.StatusInternalServerError {
		slog.ErrorContext(ctx.Context(), "server error", "request_id", httpx.RequestIDFrom(ctx.Context()),
			"method", ctx.Method(), "path", ctx.URL().Path, "err", e.Err)
	}
	b, _ := e.MarshalJSON() // only strings, cannot fail; not json.Marshal, which would HTML-escape again
	ctx.SetHeader("Content-Type", "application/json")
	ctx.SetStatus(e.GetStatus())
	_, _ = ctx.BodyWriter().Write(b)
}
