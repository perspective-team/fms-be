package sitestate

import (
	"encoding/json"
	"log/slog"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
)

// Middleware is the Huma middleware that loads the site state (shift calendar, site profile, display zone) and
// stores it in the request context for From, like the old handle() synced the schedule and the display zone before
// every handler. Routes the old code served without handle() (health) are registered before it.
func Middleware(p *Provider) func(huma.Context, func(huma.Context)) {
	return func(ctx huma.Context, next func(huma.Context)) {
		s, err := p.Current(ctx.Context())
		if err != nil { // only a broken embedded site config; the old handle() would have answered INTERNAL
			slog.ErrorContext(ctx.Context(), "server error", "request_id", httpx.RequestIDFrom(ctx.Context()),
				"method", ctx.Method(), "path", ctx.URL().Path, "err", err)
			ctx.SetHeader("Content-Type", "application/json")
			ctx.SetStatus(http.StatusInternalServerError)
			b, _ := json.Marshal(apperr.New(apperr.CodeInternal, apperr.InternalMessage, nil)) // only strings, cannot fail
			_, _ = ctx.BodyWriter().Write(b)
			return
		}
		next(huma.WithContext(ctx, WithState(ctx.Context(), s)))
	}
}
