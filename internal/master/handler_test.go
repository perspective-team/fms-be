package master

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

// web is the api of the 16 routes as cmd/api registers them, with a session for the admin and for a safety user (the
// safety role has no `master` access).
type web struct {
	h      http.Handler
	admin  string
	safety string
	env    *env
}

func newWeb(t *testing.T) *web {
	t.Helper()
	e := newEnv(t)
	store := authtest.Store(t, e.pool, e.rdb)
	mux := http.NewServeMux()
	api := httpx.NewAPI(mux)
	api.UseMiddleware(sitestate.Middleware(sitestate.NewProvider(e.pool, e.rdb)))
	RegisterRoutes(api, NewHandler(NewService(e.pool), e.svc), auth.RequireAccess(store), auth.RequireAccess(store, access.KeyMaster))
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

// writes is one request per write route, each with a body that would be a 400.
func writes() []req {
	var out []req
	for _, base := range []string{"units", "operators", "delay-codes", "quick-messages"} {
		out = append(out,
			req{method: http.MethodPost, path: "/api/master/" + base, body: `{`},
			req{method: http.MethodPatch, path: "/api/master/" + base + "/x", body: `{`},
			req{method: http.MethodDelete, path: "/api/master/" + base + "/x"},
		)
	}
	return out
}

// Old requireAccess ran before the key and the body were read: no session is 401, a role without `master` is 403, both
// with a request that would be a 400, and never the 400. The three lists need a login only.
func TestAccessMaster(t *testing.T) {
	w := newWeb(t)
	for _, r := range append(writes(), req{method: http.MethodGet, path: "/api/master/overview"}) {
		w.expect(t, r, http.StatusUnauthorized, unauthorized)
		r.token = "not-a-session"
		w.expect(t, r, http.StatusUnauthorized, unauthorized)
		r.token = w.safety
		w.expect(t, r, http.StatusForbidden, forbidden)
		r.lang = "en"
		w.expect(t, r, http.StatusForbidden,
			`{"error":{"code":"FORBIDDEN","message":"This account has no access to that feature. Ask an admin to add access."}}`)
	}
	for _, path := range []string{"/api/master/delay-codes", "/api/master/operators", "/api/master/quick-messages"} {
		w.expect(t, req{method: http.MethodGet, path: path}, http.StatusUnauthorized, unauthorized)
		for _, token := range []string{w.safety, w.admin} {
			if code, body := w.do(t, req{method: http.MethodGet, path: path, token: token}); code != http.StatusOK {
				t.Errorf("GET %s: %d %s", path, code, body)
			}
		}
	}
	if code, body := w.do(t, req{method: http.MethodGet, path: "/api/master/overview", token: w.admin}); code != http.StatusOK {
		t.Errorf("GET overview: %d %s", code, body)
	}
	w.env.lines(t) // nothing was written
}

func TestMasterLists(t *testing.T) {
	w := newWeb(t)
	w.expect(t, req{method: http.MethodGet, path: "/api/master/delay-codes", token: w.admin}, http.StatusOK,
		`{"data":[{"code":"S01","category":"standby","name":"Tunggu muat"},{"code":"S02","category":"standby","name":"Istirahat"}]}`)
	w.expect(t, req{method: http.MethodGet, path: "/api/master/quick-messages", token: w.admin}, http.StatusOK,
		`{"data":{"broadcast":[{"code":"BC06","text":"Kondisi aman."}],"operator_to_dispatcher":[{"code":"Q01","text":"Siap"}]}}`)
	code, ops := w.do(t, req{method: http.MethodGet, path: "/api/master/operators", token: w.admin})
	if code != http.StatusOK || !strings.HasPrefix(ops, `{"data":[{"id":"OPR-1001","name":"Agus","crew":"A","role":"operator","title":null,"photoUpdatedAt":null},`) ||
		strings.Contains(ops, "pin") || strings.Contains(ops, "sim") {
		t.Errorf("operators %d %s", code, ops)
	}
	code, ov := w.do(t, req{method: http.MethodGet, path: "/api/master/overview", token: w.admin})
	if code != http.StatusOK || !strings.HasPrefix(ov, `{"data":{"units":[{"id":"DT-101","cls":"dump_truck","modelId":"HD785-7","year":null,"hmStart":0,"haulGroup":null,"devices":{},"fleetId":null,"isActive":true,"updatedAt":"`) ||
		!strings.Contains(ov, `"id":"EX-01","cls":"excavator","modelId":"PC2000-8","year":null,"hmStart":0,"haulGroup":null,"devices":{"payload_source":"plm"}`) ||
		!strings.Contains(ov, `"operators":[{"id":"OPR-1001","name":"Agus","employeeNo":"BKA-1001","crew":"A","role":"operator","title":null,"simper":null,"isActive":true,"updatedAt":"`) ||
		!strings.Contains(ov, `"roads":[],"geofences":[{"id":"GF-LZ-01","name":"Front 1","type":"loading","speedLimitKmh":null,"materialCode":null,"loaderUnitId":null,"isActive":true,"updatedAt":"`) ||
		!strings.Contains(ov, `}],"delayCodes":[{"code":"S01","category":"standby","name":"Tunggu muat","pinned":false,"isActive":true}`) ||
		!strings.HasSuffix(ov, `"models":[{"id":"HD785-7","cls":"dump_truck","brand":"Komatsu","model":"HD785-7"},{"id":"PC2000-8","cls":"excavator","brand":"Komatsu","model":"PC2000-8"}]}}`) {
		t.Errorf("overview %d %s", code, ov)
	}
}

func TestMasterHTTPFlow(t *testing.T) {
	w := newWeb(t)
	a := w.admin
	unit := `{"id":" dt-990 ","modelId":"HD785-7","year":2024,"hmStart":10,"gpsImei":null,"fuelFlowMeter":null,"dashcam":null,"tablet":"TAB-990","isActive":true}`
	w.expect(t, req{method: http.MethodPost, path: "/api/master/units", token: a, body: unit}, http.StatusCreated, `{"data":{"id":"DT-990"}}`)
	w.env.lines(t, announced("DT-990"))
	w.expect(t, req{method: http.MethodPost, path: "/api/master/units", token: a, body: unit}, http.StatusConflict,
		`{"error":{"code":"MASTER_EXISTS","message":"Kode DT-990 sudah dipakai. Pakai kode lain."}}`)
	up := `{"modelId":"HD785-7","year":2025,"hmStart":10,"gpsImei":null,"fuelFlowMeter":null,"dashcam":null,"tablet":null,"isActive":true}`
	w.expect(t, req{method: http.MethodPatch, path: "/api/master/units/dt-990", token: a, body: up}, http.StatusOK, `{"data":{"id":"DT-990"}}`)
	w.expect(t, req{method: http.MethodDelete, path: "/api/master/units/DT-990", token: a}, http.StatusOK, `{"data":{"id":"DT-990"}}`)
	w.expect(t, req{method: http.MethodDelete, path: "/api/master/units/DT-990", token: a}, http.StatusNotFound,
		`{"error":{"code":"NOT_FOUND","message":"DT-990 tidak ditemukan. Muat ulang halaman lalu coba lagi."}}`)
	w.expect(t, req{method: http.MethodDelete, path: "/api/master/units/DT-101", token: a, lang: "en"}, http.StatusConflict,
		`{"error":{"code":"MASTER_BUILT_IN","message":"DT-101 is built-in site data used by the simulator and demo scenarios. It cannot be deleted, deactivate it instead."}}`)

	w.expect(t, req{
		method: http.MethodPost, path: "/api/master/delay-codes", token: a,
		body: `{"code":"s99","category":"delay","name":"Tes","isActive":true}`,
	}, http.StatusCreated, `{"data":{"code":"S99"}}`)
	w.expect(t, req{
		method: http.MethodPatch, path: "/api/master/delay-codes/s99", token: a,
		body: `{"category":"delay","name":"Tes ubah","pinned":true,"isActive":true}`,
	}, http.StatusOK, `{"data":{"code":"S99"}}`)
	w.expect(t, req{method: http.MethodDelete, path: "/api/master/delay-codes/S99", token: a}, http.StatusOK, `{"data":{"code":"S99"}}`)

	w.expect(t, req{
		method: http.MethodPost, path: "/api/master/quick-messages", token: a,
		body: `{"code":"q99","kind":"broadcast","text":"Tes","sort":9,"isActive":true}`,
	}, http.StatusCreated, `{"data":{"code":"Q99"}}`)
	w.expect(t, req{method: http.MethodDelete, path: "/api/master/quick-messages/Q99", token: a}, http.StatusOK, `{"data":{"code":"Q99"}}`)

	op := `{"id":"opr-9901","name":"Tes","employeeNo":null,"crew":"A","role":"operator","title":null,"simperNumber":null,"simperPermits":null,"simperExpiry":null,"isActive":true,"pin":"4321"}`
	w.expect(t, req{method: http.MethodPost, path: "/api/master/operators", token: a, body: op}, http.StatusCreated, `{"data":{"id":"OPR-9901"}}`)
	w.expect(t, req{method: http.MethodDelete, path: "/api/master/operators/OPR-9901", token: a}, http.StatusOK, `{"data":{"id":"OPR-9901"}}`)
}

// The old controllers parse the key of the URL before the body, and a body that is not JSON before any zod issue.
func TestMasterHTTPValidation(t *testing.T) {
	w := newWeb(t)
	const keyBad = `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid: String tidak valid: harus sesuai pola /^[A-Za-z0-9-]+(?: [A-Za-z0-9-]+){0,3}$/."}}`
	for _, c := range []struct {
		r      req
		status int
		want   string
	}{
		{req{method: http.MethodPatch, path: "/api/master/units/a_b", body: `{`}, 400, keyBad},
		{req{method: http.MethodDelete, path: "/api/master/delay-codes/a_b"}, 400, keyBad},
		{
			req{method: http.MethodDelete, path: "/api/master/operators/a", lang: "en"},
			400,
			`{"error":{"code":"VALIDATION","message":"The submitted data is not valid: Too small: expected string to have >=2 characters."}}`,
		},
		{req{method: http.MethodPatch, path: "/api/master/units/DT-101", body: `{`}, 400, notJSON},
		{req{method: http.MethodPost, path: "/api/master/operators"}, 400, notJSON},
		{
			req{method: http.MethodPost, path: "/api/master/units", body: `{}`},
			400,
			`{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid (id): Input tidak valid: diharapkan string, diterima undefined."}}`,
		},
		{
			req{method: http.MethodPost, path: "/api/master/delay-codes", body: `[]`},
			400,
			`{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid: Input tidak valid: diharapkan object, diterima array."}}`,
		},
		{
			req{method: http.MethodPost, path: "/api/master/quick-messages", body: `{"code":"x"}`, lang: "en"},
			400,
			`{"error":{"code":"VALIDATION","message":"The submitted data is not valid (code): Code format like Q10 or BC07: 1 to 3 letters then 2 to 3 digits."}}`,
		},
		{
			req{method: http.MethodPatch, path: "/api/master/delay-codes/S01", body: `{"category":"x"}`},
			400,
			`{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid (category): Pilih kategori."}}`,
		},
	} {
		c.r.token = w.admin
		w.expect(t, c.r, c.status, c.want)
	}
	w.env.lines(t)
}

func TestMasterDTOCheckTypes(t *testing.T) {
	for _, typ := range []reflect.Type{
		reflect.TypeFor[MasterOverviewDTO](), reflect.TypeFor[[]DelayCode](), reflect.TypeFor[[]OperatorRow](),
	} {
		jsjson.CheckType(t, typ)
	}
}
