package httpx_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
)

type ctxSeen struct {
	err      error
	deadline time.Duration
	locale   i18n.Locale
	reqID    string
}

// C1: a client that leaves mid-request must not stop a write halfway (the old handlers always ran to the end). Non-GET
// operations get a context that ignores the client's cancel but keeps its values and has a deadline; GET keeps the
// request context.
func TestNonGetIgnoresClientCancel(t *testing.T) {
	seen := map[string]*ctxSeen{}
	mux := http.NewServeMux()
	api := httpx.NewAPI(mux)
	record := func(ctx context.Context, key string) {
		s := &ctxSeen{err: ctx.Err(), locale: i18n.LocaleFrom(ctx), reqID: httpx.RequestIDFrom(ctx)}
		if d, ok := ctx.Deadline(); ok {
			s.deadline = time.Until(d)
		}
		seen[key] = s
	}
	for _, m := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete} {
		huma.Register(api, huma.Operation{Method: m, Path: "/c", OperationID: "c-" + strings.ToLower(m)},
			func(ctx context.Context, _ *empty) (*okOut, error) {
				record(ctx, m)
				return &okOut{}, nil
			})
	}
	h := httpx.Wrap(mux)
	for _, m := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete} {
		ctx, cancel := context.WithCancel(context.Background())
		cancel() // the client is already gone
		req := httptest.NewRequestWithContext(ctx, m, "/c", nil)
		req.AddCookie(&http.Cookie{Name: i18n.LocaleCookie, Value: "en"})
		h.ServeHTTP(httptest.NewRecorder(), req)
		s := seen[m]
		if s == nil {
			t.Fatalf("%s: handler did not run", m)
		}
		if s.locale != i18n.LocaleEN || s.reqID == "" {
			t.Errorf("%s: values lost: locale %v request id %q", m, s.locale, s.reqID)
		}
		if m == http.MethodGet {
			if s.err == nil {
				t.Errorf("GET: ctx not cancelled, want the request context")
			}
			continue
		}
		if s.err != nil || s.deadline <= 0 || s.deadline > 30*time.Second {
			t.Errorf("%s: err %v deadline %v, want live context with a deadline up to 30 s", m, s.err, s.deadline)
		}
	}
}
