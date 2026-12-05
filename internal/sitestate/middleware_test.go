package sitestate_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/sitestate"
)

type stateOut struct {
	Body struct {
		Profile string `json:"profile"`
		Zone    string `json:"zone"`
		DS      string `json:"ds"`
	}
}

// httpx.WithSiteState lives in platform, which may not import migratetest, so its test lives here.
func TestWithSiteStateStoresStateInContext(t *testing.T) {
	pool := migratetest.Migrated(t)
	rdb := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"})
	_ = rdb.Close() // Redis down: the state still loads from the DB

	mux := http.NewServeMux()
	api := httpx.NewAPI(mux)
	api.UseMiddleware(httpx.WithSiteState(sitestate.NewProvider(pool, rdb)))
	huma.Get(api, "/state", func(ctx context.Context, _ *struct{}) (*stateOut, error) {
		s := sitestate.From(ctx)
		out := &stateOut{}
		out.Body.Profile, out.Body.Zone, out.Body.DS = s.Profile, s.DisplayZone(), s.Calendar.Schedule[0].DSStart
		return out, nil
	})
	rec := httptest.NewRecorder()
	httpx.Wrap(mux).ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/state", nil))
	const want = `{"profile":"bka","zone":"Asia/Makassar","ds":"06:00"}`
	if got := strings.TrimSpace(rec.Body.String()); rec.Code != http.StatusOK || got != want {
		t.Fatalf("%d %s, want 200 %s", rec.Code, got, want)
	}
}
