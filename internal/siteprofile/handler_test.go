package siteprofile

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/auth/authtest"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/siteconfig"
	"github.com/perspective-team/fms-be/internal/sitestate"
)

type env struct {
	pool *pgxpool.Pool
	rdb  *redis.Client
	h    http.Handler
	tok  string // control session sent with every request, "" for none
}

func newEnv(t *testing.T) *env {
	t.Helper()
	pool := migratetest.Migrated(t)
	rdb := testenv.Redis(t)
	provider := sitestate.NewProvider(pool, rdb)
	mux := http.NewServeMux()
	api := httpx.NewAPI(mux)
	api.UseMiddleware(sitestate.Middleware(provider))
	store := authtest.Store(t, pool, rdb)
	RegisterRoutes(api, NewHandler(NewService()), store)
	if _, err := pool.Exec(t.Context(), `INSERT INTO test_account (id, full_name, role, password_hash) VALUES ('safety', 'Dewi', 'safety', 'x')`); err != nil {
		t.Fatal(err)
	}
	tok, err := authtest.IssueControl(t.Context(), store, "safety")
	if err != nil {
		t.Fatal(err)
	}
	return &env{pool: pool, rdb: rdb, h: httpx.Wrap(mux), tok: tok}
}

func (e *env) do(t *testing.T, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, path, nil)
	if e.tok != "" {
		req.Header.Set("Cookie", auth.CookieControl+"="+e.tok)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func wantBody(t *testing.T, rec *httptest.ResponseRecorder, status int, want string) {
	t.Helper()
	if got := strings.TrimSpace(rec.Body.String()); rec.Code != status || got != want {
		t.Fatalf("got %d %s\nwant %d %s", rec.Code, got, status, want)
	}
}

// Oracle: layout() of the old service over the embedded file and JSON.stringify of NextResponse.json, run with Node on the
// same files (size and sha-256 of the text):
//
//	node -e "const fs=require('fs'),c=require('crypto'); for (const p of ['site/site-layout.geojson','profiles/wbn/site/site-layout.geojson',
//	  'profiles/mbma/site/site-layout.geojson']) {
//	  const fc=JSON.parse(fs.readFileSync('internal/siteconfig/data/'+p,'utf8')); const s=JSON.stringify({...fc, features: fc.features.map(f =>
//	  f.geometry?.type==='LinearRing' ? {...f, geometry: {...f.geometry, type:'LineString'}} : f)});
//	  console.log(p, s.length, c.createHash('sha256').update(s).digest('hex')) }"
func TestLayoutMatchesOldOutput(t *testing.T) {
	for _, c := range []struct {
		profile string
		size    int
		sha     string
	}{
		{"bka", 398102, "8cbc5d102f46b35193b2f237044e2a2b0e4aa7366dbd20a2fd90592b2a7bb654"},
		{"wbn", 400178, "d5709b3a9bdb2a41a453c02ad799179095d4c0b42a5b42de8946ecbe91c997e1"},
		{"mbma", 187963, "95f58fe788ad837a8f6dded6fe6ac2bb5ca7a59947b945a1de5abd5f0dc9fc13"},
	} {
		s := NewService()
		got, err := s.Layout(sitestate.WithState(t.Context(), sitestate.State{Profile: c.profile}))
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(got)
		if len(got) != c.size || hex.EncodeToString(sum[:]) != c.sha {
			t.Errorf("%s: %d bytes sha %x, want %d bytes sha %s", c.profile, len(got), sum, c.size, c.sha)
		}
		if strings.Contains(string(got), "LinearRing") {
			t.Errorf("%s: a LinearRing is left", c.profile)
		}
	}
}

// The conversion by hand: a LinearRing becomes a LineString in place (its key keeps its position), numbers are written like
// JSON.stringify (70.0 is 70, -0 is 0), the order of keys and the other geometries stay, and a file that is not a
// FeatureCollection is refused (zod's z.literal and z.array).
func TestConvertLayout(t *testing.T) {
	in := `{"type":"FeatureCollection","features":[` +
		`{"type":"Feature","properties":{"z":1,"a":70.0,"n":-0},"geometry":{"coordinates":[[1.50,2e0]],"type":"LinearRing"}},` +
		`{"type":"Feature","properties":null,"geometry":{"type":"Polygon","coordinates":[]}},` +
		`{"type":"Feature","properties":{},"geometry":null},{"type":"Feature"},7,"x",null]}`
	want := `{"type":"FeatureCollection","features":[` +
		`{"type":"Feature","properties":{"z":1,"a":70,"n":0},"geometry":{"coordinates":[[1.5,2]],"type":"LineString"}},` +
		`{"type":"Feature","properties":null,"geometry":{"type":"Polygon","coordinates":[]}},` +
		`{"type":"Feature","properties":{},"geometry":null},{"type":"Feature"},7,"x",null]}`
	got, err := convertLayout([]byte(in))
	if err != nil || string(got) != want {
		t.Errorf("got %s (%v)\nwant %s", got, err, want)
	}
	for _, bad := range []string{`[]`, `{"type":"Feature","features":[]}`, `{"type":"FeatureCollection"}`, `{"type":"FeatureCollection","features":{}}`, `{`} {
		if _, err := convertLayout([]byte(bad)); err == nil {
			t.Errorf("%s was accepted", bad)
		}
	}
}

// Without a session the map files answer like a site that does not exist, before the file name is looked at.
func TestMapFilesNeedASession(t *testing.T) {
	e := newEnv(t)
	e.tok = ""
	for _, path := range []string{"/api/map/layout", "/api/map/site/site-meta.json", "/api/map/site/nope"} {
		wantBody(t, e.do(t, http.MethodGet, path), http.StatusNotFound,
			`{"error":{"code":"NOT_FOUND","message":"Site tidak ditemukan. Muat ulang halaman lalu coba lagi."}}`)
	}
}

// GET /api/map/layout: the answer is the raw GeoJSON, not { data }, cached 5
// minutes by the browser, and the site profile of the request state picks the file.
func TestMapLayout(t *testing.T) {
	e := newEnv(t)
	rec := e.do(t, http.MethodGet, "/api/map/layout")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/json" ||
		rec.Header().Get("Cache-Control") != "private, max-age=300" {
		t.Fatalf("%d %v", rec.Code, rec.Header())
	}
	if !strings.HasPrefix(rec.Body.String(), `{"type":"FeatureCollection","features":[`) || len(rec.Body.Bytes()) != 398102 {
		t.Errorf("body of %d bytes starts %.60s", rec.Body.Len(), rec.Body)
	}
	if _, err := e.pool.Exec(t.Context(), `INSERT INTO site_setting (key, value) VALUES ('site_profile', '{"id":"wbn"}')`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.rdb.Incr(t.Context(), realtime.KeyShiftScheduleVersion).Result(); err != nil { // like a seed: the state reloads
		t.Fatal(err)
	}
	t.Cleanup(func() { e.rdb.Del(context.WithoutCancel(t.Context()), realtime.KeyShiftScheduleVersion) })
	rec = e.do(t, http.MethodGet, "/api/map/layout")
	if rec.Code != http.StatusOK || rec.Body.Len() != 400178 {
		t.Errorf("wbn: %d with %d bytes, want 400178", rec.Code, rec.Body.Len())
	}
}

// GET /api/map/site/{file}: the file of the active profile as it is on disk, only names of the
// fixed list, and no way out of the folder.
func TestMapSiteFile(t *testing.T) {
	e := newEnv(t)
	for name, contentType := range map[string]string{
		"site-meta.json": "application/json", "road-nodes.geojson": "application/geo+json", "road-network.geojson": "application/geo+json",
		"km-markers.geojson": "application/geo+json", "cameras.geojson": "application/geo+json", "contours.geojson": "application/geo+json",
		"basemap-dark.webp": "image/webp", "basemap-dark@2x.webp": "image/webp", "basemap-light.webp": "image/webp",
		"basemap-light@2x.webp": "image/webp",
	} {
		want, err := siteconfig.SiteFile("bka", name)
		if err != nil {
			t.Fatal(err)
		}
		rec := e.do(t, http.MethodGet, "/api/map/site/"+name)
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != contentType ||
			rec.Header().Get("Cache-Control") != "private, max-age=300" || !bytes.Equal(rec.Body.Bytes(), want) {
			t.Errorf("%s: %d %v, %d bytes", name, rec.Code, rec.Header(), rec.Body.Len())
		}
	}
	const notFound = `{"error":{"code":"NOT_FOUND","message":"File peta tidak ditemukan. Muat ulang halaman lalu coba lagi."}}`
	for _, name := range []string{"site-layout.geojson", "site.json", "SITE-META.JSON", "..%2Fsite-meta.json", "..%2F..%2Fmaster%2Fusers.json", "%2Fetc%2Fpasswd"} {
		wantBody(t, e.do(t, http.MethodGet, "/api/map/site/"+name), http.StatusNotFound, notFound)
	}
	if rec := e.do(t, http.MethodGet, "/api/map/site/constructor"); rec.Code != http.StatusInternalServerError {
		t.Errorf("constructor (old bug): %d %s", rec.Code, rec.Body)
	}
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/map/site/x", nil)
	req.AddCookie(&http.Cookie{Name: "fms_lang", Value: "en"})
	req.AddCookie(&http.Cookie{Name: auth.CookieControl, Value: e.tok})
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	wantBody(t, rec, http.StatusNotFound, `{"error":{"code":"NOT_FOUND","message":"Map file not found. Reload the page, then try again."}}`)
}

// The profile of the request picks the file; one the profile does not have is the bka file (profilePath).
func TestSiteFileProfile(t *testing.T) {
	s := NewService()
	get := func(profile, name string) []byte {
		t.Helper()
		b, _, ok, err := s.SiteFile(sitestate.WithState(t.Context(), sitestate.State{Profile: profile}), name)
		if err != nil || !ok {
			t.Fatalf("%s %s: %v %v", profile, name, ok, err)
		}
		return b
	}
	if bytes.Equal(get("mbma", "road-network.geojson"), get("bka", "road-network.geojson")) {
		t.Error("mbma has its own roads")
	}
	if !bytes.Equal(get("wbn", "basemap-dark.webp"), get("bka", "basemap-dark.webp")) {
		t.Error("wbn has no base map image, so it is the bka one")
	}
}
