package httpx

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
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
	// Ordered maps encode as JSON objects. Without the alias Huma names Object[string] and Object[*string] both
	// "ObjectString" and panics; add a line per new value type used in a response (cmd/api TestOpenAPITypes fails
	// on one that is missing).
	cfg.Components.Schemas.RegisterTypeAlias(reflect.TypeFor[jsjson.Object[string]](), reflect.TypeFor[map[string]string]())
	cfg.Components.Schemas.RegisterTypeAlias(reflect.TypeFor[jsjson.Object[*string]](), reflect.TypeFor[map[string]*string]())
	cfg.Components.Schemas.RegisterTypeAlias(reflect.TypeFor[jsjson.Object[int32]](), reflect.TypeFor[map[string]int32]())
	cfg.Components.Schemas.RegisterTypeAlias(reflect.TypeFor[jsjson.Object[float64]](), reflect.TypeFor[map[string]float64]())
	cfg.Components.Schemas.RegisterTypeAlias(reflect.TypeFor[jsjson.Object[*jsjson.Num]](), reflect.TypeFor[map[string]*float64]())
	cfg.Components.Schemas.RegisterTypeAlias(reflect.TypeFor[jsjson.Object[jsjson.Num]](), reflect.TypeFor[map[string]float64]())
	api := humago.New(mux, cfg)
	// Registered first, so it wraps every operation and every later middleware (auth, site state).
	api.UseMiddleware(detachWrites)
	return api
}

// detachedTimeout bounds a non-GET operation once it no longer follows the client: room for bcrypt, the login lock
// wait, the transaction and the publishes, while a stuck step still frees its pool connection.
const detachedTimeout = 30 * time.Second

// detachWrites runs every operation except GET and HEAD on a context the client cannot cancel, bounded by
// detachedTimeout. The old Next.js handlers ran to the end after the client left; with the request context a dropped
// connection stopped pgx and go-redis halfway (row committed, publishes lost). Context values (locale, request id,
// site state, session) are kept.
func detachWrites(ctx huma.Context, next func(huma.Context)) {
	if m := ctx.Method(); m == http.MethodGet || m == http.MethodHead {
		next(ctx)
		return
	}
	c, cancel := context.WithTimeout(context.WithoutCancel(ctx.Context()), detachedTimeout)
	defer cancel()
	next(huma.WithContext(ctx, c))
}

// logServerError is the one place a 5xx error is logged, whichever path built it (handler return,
// unknown error, Huma failure). It runs for every response Huma writes and passes the value through.
func logServerError(ctx huma.Context, _ string, v any) (any, error) {
	if e, ok := v.(*apperr.Error); ok && e.GetStatus() >= http.StatusInternalServerError {
		LogError(ctx.Context(), ctx.Method(), ctx.URL().Path, e.Err)
	}
	return v, nil
}

// LogError logs the cause of a 5xx answer; middleware and the stream routes, which write their own answer, call it too.
// A read that stopped because the client left is not a server error: the access log line (499) is enough.
func LogError(ctx context.Context, method, path string, err error) {
	if clientGone(ctx) && errors.Is(err, context.Canceled) {
		return
	}
	slog.ErrorContext(ctx, "server error", "request_id", RequestIDFrom(ctx), "method", method, "path", path, "err", err)
}

// clientGone reports that the client closed the connection. A timeout is not that: it gives DeadlineExceeded.
func clientGone(ctx context.Context) bool { return errors.Is(ctx.Err(), context.Canceled) }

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
		return apperr.Internal(ctx, cause)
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
	return apperr.New(apperr.CodeValidation, i18n.Tr(ctx, "Data yang dikirim tidak valid{0}: {1}.", where, strings.TrimSuffix(text, ".")), nil)
}
