package geofence

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/auth/authtest"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
)

const wantTabletLogin = `{"error":{"code":"TABLET_LOGIN_REQUIRED","message":"Operator belum masuk di tablet ini. Pilih nama dan masukkan PIN."}}`

func serve(t *testing.T, seed ...string) (h http.Handler, token string) {
	t.Helper()
	pool := migratetest.Migrated(t)
	rdb := testenv.Redis(t)
	for _, q := range seed {
		if _, err := pool.Exec(t.Context(), q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	store, token := authtest.Tablet(t, pool, rdb)
	mux := http.NewServeMux()
	RegisterRoutes(httpx.NewAPI(mux), NewHandler(pool), auth.RequireTablet(store))
	return httpx.Wrap(mux), token
}

func get(t *testing.T, h http.Handler, tabletToken string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/tablet/geofences", nil)
	if tabletToken != "" {
		req.Header.Set("Cookie", auth.CookieTablet+"="+tabletToken)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// The old route (A:app/api/tablet/geofences/route.ts) lists every row, inactive ones too, ordered by id, and maps
// each to {type, id, geometry, properties:{id, name, type, speedLimitKmh, isActive}}.
func TestTabletGeofencesIncludesInactive(t *testing.T) {
	h, token := serve(t, `INSERT INTO geofence (id, name, type, speed_limit_kmh, is_active, geom) VALUES
	  ('GF-SZ-01', 'Zona pelan', 'speed_zone', 20, true,
	   ST_Multi(ST_GeomFromText('POLYGON((116.85 -0.62, 116.851 -0.62, 116.851 -0.619, 116.85 -0.62))', 4326))),
	  ('GF-LZ-01', 'Loading 1', 'loading', NULL, true,
	   ST_Multi(ST_GeomFromText('POLYGON((116.8500001234 -0.62, 116.851 -0.62, 116.851 -0.619, 116.8500001234 -0.62))', 4326))),
	  ('GF-RS-01', 'Zona terlarang', 'restricted', NULL, false,
	   ST_Multi(ST_GeomFromText('POLYGON((116.86 -0.62, 116.861 -0.62, 116.861 -0.619, 116.86 -0.62))', 4326)))`)
	rec := get(t, h, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	if got := rec.Header().Get("Cache-Control"); got != "" {
		t.Errorf("Cache-Control %q, the old route sent none", got)
	}
	want := `{"data":{"type":"FeatureCollection","features":[` +
		`{"type":"Feature","id":"GF-LZ-01","geometry":{"type":"MultiPolygon","coordinates":[[[[116.8500001,-0.62],[116.851,-0.62],[116.851,-0.619],[116.8500001,-0.62]]]]},"properties":{"id":"GF-LZ-01","name":"Loading 1","type":"loading","speedLimitKmh":null,"isActive":true}},` +
		`{"type":"Feature","id":"GF-RS-01","geometry":{"type":"MultiPolygon","coordinates":[[[[116.86,-0.62],[116.861,-0.62],[116.861,-0.619],[116.86,-0.62]]]]},"properties":{"id":"GF-RS-01","name":"Zona terlarang","type":"restricted","speedLimitKmh":null,"isActive":false}},` +
		`{"type":"Feature","id":"GF-SZ-01","geometry":{"type":"MultiPolygon","coordinates":[[[[116.85,-0.62],[116.851,-0.62],[116.851,-0.619],[116.85,-0.62]]]]},"properties":{"id":"GF-SZ-01","name":"Zona pelan","type":"speed_zone","speedLimitKmh":20,"isActive":true}}` +
		`]}}`
	if got := strings.TrimSpace(rec.Body.String()); got != want {
		t.Fatalf("body differs\n got: %s\nwant: %s", got, want)
	}
}

func TestResponseTypeEncodesLikeJS(t *testing.T) {
	jsjson.CheckType(t, reflect.TypeFor[GeofencesOutput]())
}

func TestTabletGeofencesNeedsTablet(t *testing.T) {
	h, _ := serve(t)
	rec := get(t, h, "")
	if got := strings.TrimSpace(rec.Body.String()); rec.Code != http.StatusUnauthorized || got != wantTabletLogin {
		t.Fatalf("got %d %s", rec.Code, got)
	}
}

func TestTabletGeofencesEmpty(t *testing.T) {
	h, token := serve(t)
	rec := get(t, h, token)
	if got := strings.TrimSpace(rec.Body.String()); rec.Code != http.StatusOK || got != `{"data":{"type":"FeatureCollection","features":[]}}` {
		t.Fatalf("got %d %s", rec.Code, got)
	}
}
