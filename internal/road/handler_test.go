package road

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/auth/authtest"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
)

const wantTabletLogin = `{"error":{"code":"TABLET_LOGIN_REQUIRED","message":"Operator belum masuk di tablet ini. Pilih nama dan masukkan PIN."}}`

// seed: three nodes, three segments (E1 used by a route, E2 inactive, E3 without width and grade) and the points
// on them. Signs that must not show: RS-0003 (inactive), RS-0004 (on the inactive segment E2); STA-0001 is not a sign.
func seed(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	for _, q := range []string{
		`INSERT INTO road_node (id, kind, name, geom) VALUES
		   ('N1', 'junction', 'N1', ST_SetSRID(ST_MakePoint(116.85, -0.62), 4326)),
		   ('N2', 'junction', 'N2', ST_SetSRID(ST_MakePoint(116.85, -0.61), 4326)),
		   ('N3', 'junction', 'N3', ST_SetSRID(ST_MakePoint(116.86, -0.61), 4326))`,
		`INSERT INTO road_segment (id, road_code, road_name, from_node, to_node, kind, length_m, speed_limit_kmh, width_m,
		                           grade_pct, two_way, source, is_active, geom) VALUES
		   ('E1', 'HR-01', 'Hauling utama', 'N1', 'N2', 'haul', 1111.9, 40, 20, NULL, true, 'site', true,
		    ST_GeomFromText('LINESTRING(116.85 -0.62, 116.85 -0.61)', 4326)),
		   ('E2', 'HR-01', 'Hauling utama', 'N2', 'N3', 'haul', 1000.0, 40, 20, 2.5, false, 'editor', false,
		    ST_GeomFromText('LINESTRING(116.85 -0.61, 116.86 -0.61)', 4326)),
		   ('E3', 'ZZ-02', 'Akses', 'N1', 'N3', 'access', 300.5, 25, NULL, NULL, true, 'site', true,
		    ST_GeomFromText('LINESTRING(116.85 -0.62, 116.8512345678 -0.6187654321)', 4326))`,
		`INSERT INTO route (id, name, kind, edges) VALUES ('R1', 'Rute 1', 'haul', '[{"edge":"E1","dir":"forward"}]')`,
		`INSERT INTO road_point (id, kind, segment_id, offset_m, direction, sign_type, speed_limit_kmh, label, source, is_active, geom) VALUES
		   ('RS-0001', 'sign', 'E1', 500, 'forward', 'speed_limit', 30, 'Batas 30', 'editor', true,
		    ST_SetSRID(ST_MakePoint(116.85000044, -0.6150000549), 4326)),
		   ('RS-0002', 'sign', 'E1', 700, 'reverse', 'stop', NULL, NULL, 'dxf', true,
		    ST_SetSRID(ST_MakePoint(116.85, -0.612), 4326)),
		   ('RS-0003', 'sign', 'E1', 900, 'both', 'dust', NULL, NULL, 'editor', false,
		    ST_SetSRID(ST_MakePoint(116.85, -0.611), 4326)),
		   ('RS-0004', 'sign', 'E2', 100, 'forward', 'speed_limit', 20, NULL, 'editor', true,
		    ST_SetSRID(ST_MakePoint(116.851, -0.61), 4326)),
		   ('RS-0005', 'sign', 'E3', 100, 'both', 'dust', NULL, 'Debu', 'editor', true,
		    ST_SetSRID(ST_MakePoint(116.8505, -0.6195), 4326))`,
		`INSERT INTO road_point (id, kind, segment_id, offset_m, label, geom) VALUES
		   ('STA-0001', 'sta', 'E1', 100, 'STA 0+100', ST_SetSRID(ST_MakePoint(116.85, -0.619), 4326))`,
	} {
		if _, err := pool.Exec(t.Context(), q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

func serve(t *testing.T) (h http.Handler, token string) {
	t.Helper()
	pool := migratetest.Migrated(t)
	rdb := testenv.Redis(t)
	seed(t, pool)
	store, token := authtest.Tablet(t, pool, rdb)
	mux := http.NewServeMux()
	api := httpx.NewAPI(mux)
	RegisterRoutes(api, NewHandler(NewService(pool)), auth.RequireTablet(store))
	return httpx.Wrap(mux), token
}

func get(t *testing.T, h http.Handler, tabletToken string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/tablet/roads", nil)
	if tabletToken != "" {
		req.Header.Set("Cookie", auth.CookieTablet+"="+tabletToken)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// Key order is the TS object literal of roadsGeo (A:modules/roads/roads.service.ts:303); the tablet keeps only
// segments and signs. Coordinates of signs go through round7, the geometry of segments is ST_AsGeoJSON(geom, 7) as is.
func TestTabletRoadsShape(t *testing.T) {
	h, token := serve(t)
	rec := get(t, h, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control %q, want no-store", got)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type %q, want application/json", got)
	}
	want := `{"data":{"segments":{"type":"FeatureCollection","features":[` +
		`{"type":"Feature","id":"E1","geometry":{"type":"LineString","coordinates":[[116.85,-0.62],[116.85,-0.61]]},"properties":{"id":"E1","road":"HR-01","road_name":"Hauling utama","kind":"haul","from_node":"N1","to_node":"N2","length_m":1111.9,"speed_limit_kmh":40,"width_m":20,"grade_pct":null,"two_way":true,"source":"site","is_active":true,"used":true,"has_speed_sign":true}},` +
		`{"type":"Feature","id":"E2","geometry":{"type":"LineString","coordinates":[[116.85,-0.61],[116.86,-0.61]]},"properties":{"id":"E2","road":"HR-01","road_name":"Hauling utama","kind":"haul","from_node":"N2","to_node":"N3","length_m":1000,"speed_limit_kmh":40,"width_m":20,"grade_pct":2.5,"two_way":false,"source":"editor","is_active":false,"used":false,"has_speed_sign":false}},` +
		`{"type":"Feature","id":"E3","geometry":{"type":"LineString","coordinates":[[116.85,-0.62],[116.8512346,-0.6187654]]},"properties":{"id":"E3","road":"ZZ-02","road_name":"Akses","kind":"access","from_node":"N1","to_node":"N3","length_m":300.5,"speed_limit_kmh":25,"width_m":null,"grade_pct":null,"two_way":true,"source":"site","is_active":true,"used":false,"has_speed_sign":false}}` +
		`]},"signs":{"type":"FeatureCollection","features":[` +
		`{"type":"Feature","id":"RS-0001","geometry":{"type":"Point","coordinates":[116.8500004,-0.6150001]},"properties":{"id":"RS-0001","sign_type":"speed_limit","speed_limit_kmh":30,"label":"Batas 30","direction":"forward","bearing":0,"segment_id":"E1","road":"HR-01","from_node":"N1","to_node":"N2","source":"editor","is_active":true}},` +
		`{"type":"Feature","id":"RS-0002","geometry":{"type":"Point","coordinates":[116.85,-0.612]},"properties":{"id":"RS-0002","sign_type":"stop","speed_limit_kmh":null,"label":null,"direction":"reverse","bearing":180,"segment_id":"E1","road":"HR-01","from_node":"N1","to_node":"N2","source":"dxf","is_active":true}},` +
		`{"type":"Feature","id":"RS-0005","geometry":{"type":"Point","coordinates":[116.8505,-0.6195]},"properties":{"id":"RS-0005","sign_type":"dust","speed_limit_kmh":null,"label":"Debu","direction":"both","bearing":null,"segment_id":"E3","road":"ZZ-02","from_node":"N1","to_node":"N3","source":"editor","is_active":true}}` +
		`]}}}`
	if got := strings.TrimSpace(rec.Body.String()); got != want {
		t.Fatalf("body differs\n got: %s\nwant: %s", got, want)
	}
}

func TestResponseTypeEncodesLikeJS(t *testing.T) {
	jsjson.CheckType(t, reflect.TypeFor[RoadsOutput]())
}

func TestTabletRoadsNeedsTablet(t *testing.T) {
	h, _ := serve(t)
	for name, token := range map[string]string{"no cookie": "", "unknown token": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"} {
		rec := get(t, h, token)
		if got := strings.TrimSpace(rec.Body.String()); rec.Code != http.StatusUnauthorized || got != wantTabletLogin {
			t.Errorf("%s: got %d %s", name, rec.Code, got)
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "" {
			t.Errorf("%s: Cache-Control %q on a 401, the old guard sent none", name, cc)
		}
	}
}

func TestTabletRoadsEmptySite(t *testing.T) {
	pool := migratetest.Migrated(t)
	rdb := testenv.Redis(t)
	store, token := authtest.Tablet(t, pool, rdb)
	mux := http.NewServeMux()
	RegisterRoutes(httpx.NewAPI(mux), NewHandler(NewService(pool)), auth.RequireTablet(store))
	rec := get(t, httpx.Wrap(mux), token)
	want := `{"data":{"segments":{"type":"FeatureCollection","features":[]},"signs":{"type":"FeatureCollection","features":[]}}}`
	if got := strings.TrimSpace(rec.Body.String()); rec.Code != http.StatusOK || got != want {
		t.Fatalf("got %d %s", rec.Code, got)
	}
}
