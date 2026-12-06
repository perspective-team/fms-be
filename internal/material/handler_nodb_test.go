package material

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/platform/httpx"
)

// nodb serves the four routes with pass-through auth and a service without a database: only requests that Huma
// answers before the handler runs (body size, missing body) can be tested this way.
func nodb(t *testing.T, r req) (int, string) {
	t.Helper()
	pass := func(ctx huma.Context, next func(huma.Context)) { next(ctx) }
	mux := http.NewServeMux()
	api := httpx.NewAPI(mux)
	RegisterRoutes(api, NewHandler(NewAdminService(nil, nil)), pass, pass)
	rq := httptest.NewRequestWithContext(t.Context(), r.method, r.path, strings.NewReader(r.body))
	if r.body != "" {
		rq.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	httpx.Wrap(mux).ServeHTTP(rec, rq)
	return rec.Code, strings.TrimSpace(rec.Body.String())
}

// Accepted deviation: Huma refuses an empty body (the body is required) before Resolve runs, so a PATCH with a bad
// code and no body answers BAD_REQUEST "not JSON"; the old controller checked the code first (VALIDATION). With a
// body, the code is checked first (TestMaterialHTTPValidation).
func TestPatchEmptyBodyBadCode(t *testing.T) {
	status, body := nodb(t, req{method: http.MethodPatch, path: "/api/materials/nope"})
	if status != http.StatusBadRequest || body != notJSON {
		t.Errorf("got %d %s, want 400 %s", status, body, notJSON)
	}
}

// Accepted deviation: Huma caps a body at 1 MiB (the old Next.js route had no limit). A body over it is a 400
// BAD_REQUEST, never a 500, on both write routes.
func TestBodyOver1MiB(t *testing.T) {
	big := strings.Repeat("x", 1<<20+1)
	for _, r := range []req{
		{method: http.MethodPost, path: "/api/materials", body: big},
		{method: http.MethodPatch, path: "/api/materials/OB", body: big},
	} {
		status, body := nodb(t, r)
		if status != http.StatusBadRequest || !strings.HasPrefix(body, `{"error":{"code":"BAD_REQUEST","message":`) {
			t.Errorf("%s %s: got %d %.120s", r.method, r.path, status, body)
		}
	}
}
