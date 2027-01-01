package tablet

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/perspective-team/fms-be/internal/auth"
)

// cancelled sends c with a request context that is already cancelled: the client left before the handler ran.
func cancelled(t *testing.T, h http.Handler, c call) *httptest.ResponseRecorder {
	t.Helper()
	ctx, cancel := context.WithCancel(context.WithoutCancel(t.Context()))
	cancel()
	req := httptest.NewRequestWithContext(ctx, c.method, c.path, strings.NewReader(c.body))
	if c.body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range c.header {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// C1: login, a P2H with a stop finding and shift end run to the end after the client left, like the old Next.js
// handlers (httpx detachWrites). Without it the first query fails on the cancelled context and nothing happens; a
// cancel between steps would leave a committed row without its publishes.
func TestWritesFinishAfterClientLeft(t *testing.T) {
	e := flowEnv(t)
	e.withTemplate(t)
	h := e.server()

	rec := cancelled(t, h, call{method: http.MethodPost, path: "/api/tablet/login", body: loginBudi})
	if rec.Code != http.StatusOK {
		t.Fatalf("login: %d %s", rec.Code, body(rec))
	}
	c := map[string]string{"Cookie": auth.CookieTablet + "=" + cookieToken(t, rec)}
	if n := e.openCount(t, dt101); n != 1 || !e.has(t, simTablet(dt101, true)) {
		t.Fatalf("login side effects: open %d, published %q", n, e.rec.Lines())
	}
	e.rec.Reset()

	rec = cancelled(t, h, call{
		method: http.MethodPost, path: "/api/tablet/p2h", header: c,
		body: `{"items":{"a":false,"b":true},"reasons":{"a":"blong"},"hm":999999}`,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("p2h: %d %s", rec.Code, body(rec))
	}
	var open int
	if err := e.pool.QueryRow(t.Context(), `SELECT count(*) FROM breakdown WHERE unit_id = 'DT-101' AND resolved_at IS NULL`).
		Scan(&open); err != nil || open != 1 {
		t.Errorf("open breakdowns %d %v, want 1", open, err)
	}
	if !slices.ContainsFunc(e.ops(t), func(m map[string]any) bool { return m["type"] == "breakdown_reported" }) {
		t.Errorf("p2h: no breakdown_reported in %q", e.rec.Lines())
	}
	e.rec.Reset()

	rec = cancelled(t, h, call{method: http.MethodPost, path: "/api/tablet/shift-end", header: c, body: `{"hm":999999}`})
	if rec.Code != http.StatusOK {
		t.Fatalf("shift-end: %d %s", rec.Code, body(rec))
	}
	if n := e.openCount(t, dt101); n != 0 || !e.has(t, simTablet(dt101, false)) {
		t.Errorf("shift-end side effects: open %d, published %q", n, e.rec.Lines())
	}
	if rec := do(t, h, call{method: http.MethodPost, path: "/api/tablet/status", header: c}); rec.Code != http.StatusUnauthorized {
		t.Errorf("token after shift-end: %d, want 401 (session closed)", rec.Code)
	}
	// but a breakdown still in the queue of a tablet that never got the answer is recorded
	if rec := do(t, h, call{method: http.MethodPost, path: "/api/tablet/sync", header: c, body: `{"items":[]}`}); rec.Code == http.StatusUnauthorized {
		t.Errorf("sync after shift-end: %d %s", rec.Code, body(rec))
	}
}
