package geofence

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/auth/authtest"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/sitestate"
)

const (
	unauthorized = `{"error":{"code":"UNAUTHORIZED","message":"Sesi berakhir. Silakan masuk lagi."}}`
	forbidden    = `{"error":{"code":"FORBIDDEN","message":"Akun ini tidak punya akses ke fitur tersebut. Minta admin menambah akses."}}`
	notJSON      = `{"error":{"code":"BAD_REQUEST","message":"Body permintaan bukan JSON yang valid."}}`
)

// web is the api of the five routes as cmd/api registers them, with sessions for a dispatcher (site_editor), a
// manager (master only: allowed too) and a safety user (neither).
type web struct {
	h                     http.Handler
	env                   *env
	disp, manager, safety string
}

func newWeb(t *testing.T) *web {
	t.Helper()
	e := newEnv(t)
	e.exec(t, `INSERT INTO test_account (id, full_name, role, password_hash) VALUES
		('uji_safety', 'Dewi', 'safety', 'x'), ('uji_manager', 'Budi', 'manager', 'x')`)
	store := authtest.Store(t, e.pool, e.rdb)
	mux := http.NewServeMux()
	api := httpx.NewAPI(mux)
	api.UseMiddleware(sitestate.Middleware(sitestate.NewProvider(e.pool, e.rdb)))
	RegisterEditorRoutes(api, NewEditorHandler(e.svc), auth.RequireAccess(store),
		auth.RequireAccess(store, access.KeySiteEditor, access.KeyMaster))
	w := &web{h: httpx.Wrap(mux), env: e}
	for _, u := range []struct {
		id  string
		tok *string
	}{{"dispatcher", &w.disp}, {"uji_manager", &w.manager}, {"uji_safety", &w.safety}} {
		var err error
		if *u.tok, err = authtest.IssueControl(t.Context(), store, u.id); err != nil {
			t.Fatal(err)
		}
	}
	return w
}

type req struct{ method, path, token, body, lang string }

func (w *web) do(t *testing.T, r req) (int, http.Header, string) {
	t.Helper()
	rq := httptest.NewRequestWithContext(t.Context(), r.method, r.path, strings.NewReader(r.body))
	if r.body != "" {
		rq.Header.Set("Content-Type", "application/json")
	}
	if r.token != "" {
		rq.Header.Set("Authorization", "Bearer "+r.token)
	}
	if r.lang != "" {
		rq.AddCookie(&http.Cookie{Name: i18n.LocaleCookie, Value: r.lang})
	}
	rec := httptest.NewRecorder()
	w.h.ServeHTTP(rec, rq)
	return rec.Code, rec.Header(), strings.TrimSpace(rec.Body.String())
}

func (w *web) expect(t *testing.T, r req, status int, body string) {
	t.Helper()
	if code, _, got := w.do(t, r); code != status || got != body {
		t.Errorf("%s %s %s\n got  %d %s\n want %d %s", r.method, r.path, r.body, code, got, status, body)
	}
}

func TestEditorOutputTypesEncodeLikeJS(t *testing.T) {
	for _, typ := range []reflect.Type{
		reflect.TypeFor[GeofenceEditorListOutput](), reflect.TypeFor[GeofenceCreatedOutput](),
		reflect.TypeFor[GeofenceUpdatedOutput](), reflect.TypeFor[GeofenceIDOutput](),
	} {
		jsjson.CheckType(t, typ)
	}
}

// Old requireAccess ran before the id and the body were read: no session is 401, a role with neither `site_editor` nor
// `master` is 403, both with an id and a body that would be a 400, and never the 400; nothing is written or published.
func TestAccessGeofences(t *testing.T) {
	w := newWeb(t)
	w.env.rec.Reset()
	writes := []req{
		{method: http.MethodPost, path: "/api/site/geofences", body: `{`},
		{method: http.MethodPost, path: "/api/site/geofences", body: `{}`},
		{method: http.MethodPatch, path: "/api/site/geofences/GF-LZ-01", body: `{`},
		{method: http.MethodPatch, path: "/api/site/geofences/x_1", body: `{}`},
		{method: http.MethodDelete, path: "/api/site/geofences/x_1"},
		{method: http.MethodDelete, path: "/api/site/geofences/GF-LZ-01"},
		{method: http.MethodPost, path: "/api/site/geofences/x_1/destination"},
		{method: http.MethodPost, path: "/api/site/geofences/GF-LZ-01/destination"},
	}
	for _, r := range writes {
		w.expect(t, r, http.StatusUnauthorized, unauthorized)
		r.token = "not-a-session"
		w.expect(t, r, http.StatusUnauthorized, unauthorized)
		r.token = w.safety
		w.expect(t, r, http.StatusForbidden, forbidden)
		r.lang = "en"
		w.expect(t, r, http.StatusForbidden,
			`{"error":{"code":"FORBIDDEN","message":"This account has no access to that feature. Ask an admin to add access."}}`)
	}
	w.expect(t, req{method: http.MethodGet, path: "/api/site/geofences"}, http.StatusUnauthorized, unauthorized)
	if code, h, _ := w.do(t, req{method: http.MethodGet, path: "/api/site/geofences", token: w.safety}); code != http.StatusOK || h.Get("Cache-Control") != noStore {
		t.Errorf("safety list %d %q", code, h.Get("Cache-Control"))
	}
	if n := len(w.env.rec.Lines()); n != 0 {
		t.Errorf("published %d", n)
	}
	// `master` alone is enough (either key): the manager reaches the id check
	w.expect(t, req{method: http.MethodDelete, path: "/api/site/geofences/x_1", token: w.manager}, http.StatusBadRequest,
		`{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid: ID geofence tidak valid."}}`)
}

// The routes on the bka seed: list shape, validation order (id, then body), create, patch, stale patch, destination
// rebuild and delete, as the parity cases send them.
func TestEditorHTTPFlow(t *testing.T) {
	w := newWeb(t)
	as := func(method, path, body string) (int, string) {
		code, _, b := w.do(t, req{method: method, path: path, body: body, token: w.disp})
		return code, b
	}
	code, list := as(http.MethodGet, "/api/site/geofences", "")
	if code != http.StatusOK || !strings.HasPrefix(list, `{"data":{"type":"FeatureCollection","features":[{"type":"Feature","id":"`) ||
		!strings.Contains(list, `"nodeManual":false,"urgent":false,"isActive":true,"source":"site","shape":{"kind":"polygon"},"updatedAt":"`) {
		t.Fatalf("list %d %.400s", code, list)
	}
	w.expect(t, req{method: http.MethodPatch, path: "/api/site/geofences/x_1", body: `{`, token: w.disp}, http.StatusBadRequest,
		`{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid: ID geofence tidak valid."}}`)
	w.expect(t, req{method: http.MethodPatch, path: "/api/site/geofences/GF-LZ-01", body: `{`, token: w.disp}, http.StatusBadRequest, notJSON)
	w.expect(t, req{method: http.MethodPatch, path: "/api/site/geofences/GF-LZ-01", body: `{}`, token: w.disp, lang: "en"}, http.StatusBadRequest,
		`{"error":{"code":"VALIDATION","message":"The submitted data is not valid: Nothing was changed."}}`)
	w.expect(t, req{method: http.MethodPost, path: "/api/site/geofences", body: `{"name":"Zona","type":"restricted"}`, token: w.disp},
		http.StatusBadRequest, `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid (geometry): Input tidak valid."}}`)
	geom := `{"type":"Polygon","coordinates":[[[116.81,-0.649],[116.8101,-0.649],[116.8101,-0.6489],[116.81,-0.649]]]}`
	code, body := as(http.MethodPost, "/api/site/geofences", `{"name":" Zona uji ","type":"restricted","geometry":`+geom+`}`)
	if code != http.StatusCreated || !strings.HasPrefix(body, `{"data":{"id":"GF-RZ-`) || strings.Contains(body, "destinationId") {
		t.Fatalf("create %d %s", code, body)
	}
	id := strings.TrimSuffix(strings.TrimPrefix(body, `{"data":{"id":"`), `"}}`)
	code, body = as(http.MethodPatch, "/api/site/geofences/"+id, `{"isActive":false,"shape":{"kind":"circle","center":[116.81005,-0.64895],"radiusM":10}}`)
	if code != http.StatusOK || !strings.HasPrefix(body, `{"data":{"id":"`+id+`","updatedAt":"`) || strings.Contains(body, "fleets") {
		t.Fatalf("patch %d %s", code, body)
	}
	w.expect(t, req{method: http.MethodPatch, path: "/api/site/geofences/" + id, body: `{"name":"Lagi","expectUpdatedAt":"2020-01-01T00:00:00Z"}`, token: w.disp},
		http.StatusConflict, `{"error":{"code":"GEOFENCE_STALE","message":"Geofence ini baru diubah pengguna lain. Muat ulang lalu ulangi perubahan."}}`)
	_, list = as(http.MethodGet, "/api/site/geofences", "")
	if !strings.Contains(list, `"isActive":false,"source":"editor","shape":{"kind":"circle","center":[116.81005,-0.64895],"radiusM":10}`) {
		t.Errorf("edited row not listed: %.200s", list[strings.Index(list, id):])
	}
	w.expect(t, req{method: http.MethodPost, path: "/api/site/geofences/" + id + "/destination", token: w.disp}, http.StatusBadRequest,
		`{"error":{"code":"DESTINATION_PARENT","message":"Kotak antrean hanya untuk front loading atau dumping point. Pilih area kerja dulu."}}`)
	w.expect(t, req{method: http.MethodPost, path: "/api/site/geofences/GF-LZ-01/destination", token: w.disp}, http.StatusOK,
		`{"data":{"id":"GF-DS-LZ-01"}}`)
	w.expect(t, req{method: http.MethodDelete, path: "/api/site/geofences/" + id, token: w.disp}, http.StatusOK, `{"data":{"id":"`+id+`"}}`)
	w.expect(t, req{method: http.MethodDelete, path: "/api/site/geofences/" + id, token: w.disp}, http.StatusNotFound,
		`{"error":{"code":"NOT_FOUND","message":"Geofence tidak ditemukan. Muat ulang halaman lalu coba lagi."}}`)
	w.expect(t, req{method: http.MethodDelete, path: "/api/site/geofences/GF-LZ-01", token: w.disp}, http.StatusConflict,
		`{"error":{"code":"CONFLICT","message":"Geofence bawaan peta site tidak bisa dihapus. Nonaktifkan saja kalau tidak dipakai."}}`)
}

// A patch with only nodeId (plus confirm and version) has no field keys: the audit stores fields [] like the old
// Object.keys(patch), never null.
func TestEditorNodeOnlyPatchAuditsEmptyFields(t *testing.T) {
	w := newWeb(t)
	node := *w.env.text(t, `SELECT node_id FROM geofence WHERE id = 'GF-LZ-01'`)
	body := `{"nodeId":"` + node + `","confirmRouteChange":true}`
	if code, _, got := w.do(t, req{method: http.MethodPatch, path: "/api/site/geofences/GF-LZ-01", token: w.disp, body: body}); code != http.StatusOK {
		t.Fatalf("%d %s", code, got)
	}
	var empty bool
	w.env.scan(t, `SELECT data->'fields' = '[]'::jsonb FROM audit_log WHERE action = 'geofence_update' AND entity_id = 'GF-LZ-01'
		ORDER BY id DESC LIMIT 1`, &empty)
	if !empty {
		t.Error("audit fields is not []")
	}
}
