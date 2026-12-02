package httpx

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/version"
)

// Huma builds every error through these hooks, so they are the single place that decides the wire format.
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
	return humago.New(mux, cfg)
}

var indexRe = regexp.MustCompile(`\[(\d+)\]`)

// toAppError maps what Huma reports onto the old error contract: 422 (bad params or fields) is VALIDATION,
// 400 (unreadable body) is BAD_REQUEST, anything 5xx is INTERNAL with the cause logged and hidden.
func toAppError(ctx context.Context, status int, msg string, errs []error) *apperr.Error {
	switch {
	case status >= http.StatusInternalServerError:
		slog.ErrorContext(ctx, "unhandled error", "request_id", RequestIDFrom(ctx), "err", errors.Join(errs...), "detail", msg)
		return apperr.New(apperr.CodeInternal, apperr.InternalMessage, errors.Join(errs...))
	case status == http.StatusUnprocessableEntity:
		return validationError(ctx, errs)
	case status == http.StatusBadRequest:
		return apperr.BadRequest(i18n.Tr(ctx, "Body permintaan bukan JSON yang valid."))
	default:
		// shortcut: 408/413/415 become plain BAD_REQUEST with Huma's English text, the old backend never sent them.
		return apperr.BadRequest(msg)
	}
}

// validationError reports only the first problem, like the old Zod handler: "(field): reason".
func validationError(ctx context.Context, errs []error) *apperr.Error {
	where, reason := "", i18n.Tr(ctx, "cek isian")
	if len(errs) > 0 {
		var d *huma.ErrorDetail
		if errors.As(errs[0], &d) {
			reason = d.Message
			// Huma locations look like "body.items[3].name" or "path.id"; the old format has no source prefix.
			if _, loc, ok := strings.Cut(d.Location, "."); ok {
				where = " (" + indexRe.ReplaceAllString(loc, ".$1") + ")"
			}
		} else {
			reason = errs[0].Error()
		}
	}
	return apperr.New(apperr.CodeValidation, i18n.Tr(ctx, "Data yang dikirim tidak valid{0}: {1}.", where, reason), nil)
}
