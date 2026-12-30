package material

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

// web is the api of the four routes as cmd/api registers them, with a session for the admin and for a safety user
// (the safety role has no `master` access).
type web struct {
	h       http.Handler
	admin   string
	safety  string
	env     *env
	catalog string
}

func newWeb(t *testing.T) *web {
	t.Helper()
	e := newEnv(t)
	store := authtest.Store(t, e.pool, e.rdb)
	mux := http.NewServeMux()
	api := httpx.NewAPI(mux)
	api.UseMiddleware(sitestate.Middleware(sitestate.NewProvider(e.pool, e.rdb)))
	RegisterRoutes(api, NewHandler(e.svc), auth.RequireAccess(store), auth.RequireAccess(store, access.KeyMaster))
	w := &web{h: httpx.Wrap(mux), env: e}
	var err error
	if w.admin, err = authtest.IssueControl(t.Context(), store, "admin"); err != nil {
		t.Fatal(err)
	}
	if w.safety, err = authtest.IssueControl(t.Context(), store, "sfty"); err != nil {
		t.Fatal(err)
	}
	return w
}

type req struct{ method, path, token, body, lang string }

func (w *web) do(t *testing.T, r req) (int, string) {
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
	return rec.Code, strings.TrimSpace(rec.Body.String())
}

func (w *web) expect(t *testing.T, r req, status int, body string) {
	t.Helper()
	if code, got := w.do(t, r); code != status || got != body {
		t.Errorf("%s %s\n got  %d %s\n want %d %s", r.method, r.path, code, got, status, body)
	}
}

// Old requireAccess ran before the code and the body were read: no session is 401, a role without `master` is 403,
// both with a body that would be a 400, and never the 400.
func TestAccessMaterials(t *testing.T) {
	w := newWeb(t)
	writes := []req{
		{method: http.MethodPost, path: "/api/materials", body: `{`},
		{method: http.MethodPatch, path: "/api/materials/OB", body: `{`},
		{method: http.MethodPatch, path: "/api/materials/nope", body: `{`},
		{method: http.MethodDelete, path: "/api/materials/nope"},
		{method: http.MethodDelete, path: "/api/materials/OB"},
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
	w.expect(t, req{method: http.MethodGet, path: "/api/materials"}, http.StatusUnauthorized, unauthorized)
	// the list needs a login only (requireAccess() without a key)
	if code, _ := w.do(t, req{method: http.MethodGet, path: "/api/materials", token: w.safety}); code != http.StatusOK {
		t.Errorf("GET with the safety role: %d", code)
	}
	if code, _ := w.do(t, req{method: http.MethodGet, path: "/api/materials", token: w.admin}); code != http.StatusOK {
		t.Errorf("GET with the admin role: %d", code)
	}
	// nothing was written
	w.env.lines(t)
}

func TestMaterialHTTPFlow(t *testing.T) {
	w := newWeb(t)
	_, list := w.do(t, req{method: http.MethodGet, path: "/api/materials", token: w.admin})
	const ob = `{"code":"OB","name":"Overburden","kind":"waste","unit":"BCM","densityTPerBcm":2.35,"color":"chart-1","sort":1,"isActive":true,` +
		`"updatedAt":null,"updatedBy":null,"payloads":[{"modelId":"HD465-7R","payload":24},{"modelId":"HD785-7","payload":40}],` +
		`"usage":{"fleets":1,"activeFleetIds":["F1"],"geofences":1,"cycles":2,"cycles30d":1,"targets":0}}`
	if !strings.HasPrefix(list, `{"data":{"materials":[`+ob+`,{"code":"COAL"`) ||
		!strings.HasSuffix(list, `"truckModels":[{"id":"FMX440-8x4","brand":"Volvo","model":"FMX440"},{"id":"HD465-7R","brand":"Komatsu","model":"HD465-7R"},{"id":"HD785-7","brand":"Komatsu","model":"HD785-7"}]}}`) {
		t.Errorf("list %s", list)
	}

	create := `{"code":" limestone ","name":" Batu gamping ","kind":"product","unit":"TON","color":"chart-3","sort":3,"payloads":[{"modelId":"HD785-7","payload":35.5}]}`
	w.expect(t, req{method: http.MethodPost, path: "/api/materials", token: w.admin, body: create}, http.StatusCreated, `{"data":{"code":"LIMESTONE"}}`)
	w.env.lines(t, announced("LIMESTONE")...)
	w.expect(t, req{method: http.MethodPost, path: "/api/materials", token: w.admin, body: create}, http.StatusConflict,
		`{"error":{"code":"MATERIAL_EXISTS","message":"Kode LIMESTONE sudah dipakai material lain. Pakai kode lain."}}`)
	w.env.rec.Reset()

	w.expect(t, req{method: http.MethodPatch, path: "/api/materials/LIMESTONE", token: w.admin, body: `{"name":"Kapur","densityTPerBcm":null}`},
		http.StatusOK, `{"data":{"code":"LIMESTONE"}}`)
	w.env.lines(t, announced("LIMESTONE")...)
	w.expect(t, req{method: http.MethodDelete, path: "/api/materials/LIMESTONE", token: w.admin}, http.StatusOK, `{"data":{"code":"LIMESTONE"}}`)
	w.expect(t, req{method: http.MethodDelete, path: "/api/materials/LIMESTONE", token: w.admin}, http.StatusNotFound,
		`{"error":{"code":"NOT_FOUND","message":"Material LIMESTONE tidak ditemukan. Muat ulang halaman lalu coba lagi."}}`)
	w.expect(t, req{method: http.MethodDelete, path: "/api/materials/OB", token: w.admin, lang: "en"}, http.StatusConflict,
		`{"error":{"code":"MATERIAL_IN_USE","message":"OB cannot be deleted. It is used in 1 fleets, 1 geofences, 2 loads. Deactivate it instead."}}`)
}

// The old controllers parse the code of the URL before the body, and a body that is not JSON before any zod issue.
func TestMaterialHTTPValidation(t *testing.T) {
	w := newWeb(t)
	admin := w.admin
	const codeBad = `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid: String tidak valid: harus sesuai pola /^[A-Z][A-Z0-9_]{1,9}$/."}}`
	for _, c := range []struct {
		r      req
		status int
		want   string
	}{
		{req{method: http.MethodPatch, path: "/api/materials/nope", body: `{`}, 400, codeBad},
		{req{method: http.MethodDelete, path: "/api/materials/nope"}, 400, codeBad},
		{
			req{method: http.MethodDelete, path: "/api/materials/nope", lang: "en"},
			400,
			`{"error":{"code":"VALIDATION","message":"The submitted data is not valid: Invalid string: must match pattern /^[A-Z][A-Z0-9_]{1,9}$/."}}`,
		},
		{req{method: http.MethodPatch, path: "/api/materials/OB", body: `{`}, 400, notJSON},
		{req{method: http.MethodPost, path: "/api/materials"}, 400, notJSON},
		{
			req{method: http.MethodPost, path: "/api/materials", body: `{}`},
			400,
			`{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid (code): Input tidak valid: diharapkan string, diterima undefined."}}`,
		},
		{
			req{method: http.MethodPost, path: "/api/materials", body: `[]`},
			400,
			`{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid: Input tidak valid: diharapkan object, diterima array."}}`,
		},
		{
			req{method: http.MethodPost, path: "/api/materials", body: `{"code":"X"}`, lang: "en"},
			400,
			`{"error":{"code":"VALIDATION","message":"The submitted data is not valid (code): Code of 2 to 10 characters: capital letters, digits or underscores, starting with a letter.."}}`,
		},
		{
			req{method: http.MethodPatch, path: "/api/materials/OB", body: `{}`},
			400,
			`{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid: Tidak ada yang diubah.."}}`,
		},
		{
			req{method: http.MethodPatch, path: "/api/materials/OB", body: `{"payloads":[{"modelId":"HD785-7","payload":0}]}`},
			400,
			`{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid (payloads.0.payload): Payload harus lebih dari 0 dan maksimal 500.."}}`,
		},
	} {
		c.r.token = admin
		w.expect(t, c.r, c.status, c.want)
	}
	w.env.lines(t)
}

func TestMaterialDTOCheckTypes(t *testing.T) {
	for _, typ := range []reflect.Type{
		reflect.TypeFor[MaterialsListDTO](), reflect.TypeFor[MaterialCodeDTO](),
	} {
		jsjson.CheckType(t, typ)
	}
}
