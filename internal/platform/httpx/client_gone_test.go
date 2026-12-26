package httpx_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/platform/httpx"
)

// A read the browser cancelled is logged as 499 without an ERROR line. A real failure, a timeout and a failed write
// stay 500 with an ERROR line, also when the client has left.
func TestCanceledReadIsNotAServerError(t *testing.T) {
	canceled := fmt.Errorf("query: %w", context.Canceled)
	cases := []struct {
		name, method string
		gone         bool
		err          error
		status       string
		logged       bool
	}{
		{"read canceled by the client", http.MethodGet, true, canceled, "status=499", false},
		{"real error, client gone", http.MethodGet, true, errors.New("db down"), "status=499", true},
		{"canceled inside, client still there", http.MethodGet, false, canceled, "status=500", true},
		{"timeout", http.MethodGet, false, context.DeadlineExceeded, "status=500", true},
		{"write, client gone", http.MethodPost, true, canceled, "status=500", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			logs := captureLogs(t)
			mux := http.NewServeMux()
			huma.Register(httpx.NewAPI(mux), huma.Operation{Method: c.method, Path: "/x", OperationID: "x"},
				func(context.Context, *empty) (*okOut, error) { return nil, c.err })
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if c.gone {
				cancel()
			}
			httpx.Wrap(mux).ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, c.method, "/x", nil))
			out := logs.String()
			if !strings.Contains(out, c.status) {
				t.Errorf("want %s in %s", c.status, out)
			}
			if got := strings.Contains(out, "level=ERROR"); got != c.logged {
				t.Errorf("ERROR line %v, want %v: %s", got, c.logged, out)
			}
		})
	}
}
