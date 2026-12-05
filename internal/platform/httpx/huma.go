package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/sitestate"
	"github.com/perspective-team/fms-be/internal/version"
)

// Huma builds every error through these hooks, so they are the single place that decides the wire format.
// The plain hook has no request, so its messages are Indonesian; handlers must use apperr (see forbidigo).
func init() {
	huma.NewError = func(status int, msg string, errs ...error) huma.StatusError {
		return toAppError(context.Background(), status, msg, errs)
	}
	huma.NewErrorWithContext = func(ctx huma.Context, status int, msg string, errs ...error) huma.StatusError {
		return toAppError(ctx.Context(), status, msg, errs)
	}
}

// NewAPI creates the Huma API on mux. The docs page is off (the old backend has none);
// /openapi.json stays for the Android contract.
func NewAPI(mux *http.ServeMux) huma.API {
	cfg := huma.DefaultConfig("Perspective FMS", version.String())
	cfg.DocsPath = ""
	// The old Zod objects ignored unknown properties; Huma rejects them unless this is set.
	cfg.AllowAdditionalPropertiesByDefault = true
	// The old backend returns bare bodies: drop Huma's "$schema" body property and Link header.
	cfg.CreateHooks = nil
	cfg.Transformers = append(cfg.Transformers, logServerError)
	// Response DTOs carry jsjson types; document them as what they encode to.
	cfg.Components.Schemas.RegisterTypeAlias(reflect.TypeFor[jsjson.Time](), reflect.TypeFor[time.Time]())
	cfg.Components.Schemas.RegisterTypeAlias(reflect.TypeFor[jsjson.Num](), reflect.TypeFor[float64]())
	return humago.New(mux, cfg)
}

// logServerError is the one place a 5xx error is logged, whichever path built it (handler return,
// unknown error, Huma failure). It runs for every response Huma writes and passes the value through.
func logServerError(ctx huma.Context, _ string, v any) (any, error) {
	if e, ok := v.(*apperr.Error); ok && e.GetStatus() >= http.StatusInternalServerError {
		slog.ErrorContext(ctx.Context(), "server error",
			"request_id", RequestIDFrom(ctx.Context()), "method", ctx.Method(), "path", ctx.URL().Path, "err", e.Err)
	}
	return v, nil
}

const (
	humaValidationFailed = "validation failed"
	humaBodyRequired     = "request body is required"
)

// toAppError maps what Huma reports onto the old error contract. Huma's own 422 (bad params or fields)
// is VALIDATION, its own 400 (body missing or not JSON) is BAD_REQUEST with the fixed body message,
// 401/403/404/409 keep their message under the matching code, 5xx is INTERNAL with the cause kept for the log.
func toAppError(ctx context.Context, status int, msg string, errs []error) *apperr.Error {
	switch {
	case status >= http.StatusInternalServerError:
		cause := errors.Join(errs...)
		if cause == nil {
			cause = errors.New(msg)
		} else {
			cause = fmt.Errorf("%s: %w", msg, cause)
		}
		return apperr.New(apperr.CodeInternal, apperr.InternalMessage, cause)
	case status == http.StatusUnprocessableEntity:
		return validationError(ctx, errs)
	case status == http.StatusBadRequest && (msg == humaValidationFailed || msg == humaBodyRequired):
		return apperr.BadRequest(i18n.Tr(ctx, "Body permintaan bukan JSON yang valid."))
	case status == http.StatusUnauthorized:
		return apperr.New(apperr.CodeUnauthorized, msg, nil)
	case status == http.StatusForbidden:
		return apperr.New(apperr.CodeForbidden, msg, nil)
	case status == http.StatusNotFound:
		return apperr.New(apperr.CodeNotFound, msg, nil)
	case status == http.StatusConflict:
		return apperr.Conflict(msg)
	default:
		// shortcut: other 4xx (406/408/413/415) become BAD_REQUEST with Huma's English text, the old backend never sent them.
		return apperr.BadRequest(msg)
	}
}

// validationError reports only the first problem, like the old Zod handler: "(field): reason".
func validationError(ctx context.Context, errs []error) *apperr.Error {
	where, text := "", i18n.Tr(ctx, "cek isian")
	if len(errs) > 0 {
		var d *huma.ErrorDetail
		if errors.As(errs[0], &d) {
			where, text = describe(i18n.LocaleFrom(ctx), d)
		} else {
			text = errs[0].Error()
		}
	}
	return apperr.New(apperr.CodeValidation, i18n.Tr(ctx, "Data yang dikirim tidak valid{0}: {1}.", where, text), nil)
}

// WithSiteState is the Huma middleware that loads the site state (shift calendar, site profile, display zone) and
// stores it in the request context for sitestate.From, like the old handle() synced the schedule and the display
// zone before every handler. Routes the old code served without handle() (health) are registered before it.
func WithSiteState(p *sitestate.Provider) func(huma.Context, func(huma.Context)) {
	return func(ctx huma.Context, next func(huma.Context)) {
		s, err := p.Current(ctx.Context())
		if err != nil { // only a broken embedded site config; the old handle() would have answered INTERNAL
			slog.ErrorContext(ctx.Context(), "server error", "request_id", RequestIDFrom(ctx.Context()),
				"method", ctx.Method(), "path", ctx.URL().Path, "err", err)
			ctx.SetHeader("Content-Type", "application/json")
			ctx.SetStatus(http.StatusInternalServerError)
			b, _ := json.Marshal(apperr.New(apperr.CodeInternal, apperr.InternalMessage, nil)) // only strings, cannot fail
			_, _ = ctx.BodyWriter().Write(b)
			return
		}
		next(huma.WithContext(ctx, sitestate.WithState(ctx.Context(), s)))
	}
}
