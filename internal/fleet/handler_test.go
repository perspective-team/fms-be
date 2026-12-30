package fleet

// The six routes through the real handler stack (cmd/api wiring) with a real Postgres and Redis.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/auth/authtest"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/sitestate"
)

const (
	unauthorized = `{"error":{"code":"UNAUTHORIZED","message":"Sesi berakhir. Silakan masuk lagi."}}`
	forbidden    = `{"error":{"code":"FORBIDDEN","message":"Akun ini tidak punya akses ke fitur tersebut. Minta admin menambah akses."}}`
	notJSON      = `{"error":{"code":"BAD_REQUEST","message":"Body permintaan bukan JSON yang valid."}}`
	fleetGone    = `{"error":{"code":"NOT_FOUND","message":"Fleet tidak ditemukan. Muat ulang halaman lalu coba lagi."}}`
)

type web struct {
	h      http.Handler
	disp   string // bearer tokens
	safety string
	env    *env
}

func newWeb(t *testing.T) *web {
	t.Helper()
	e := newEnv(t)
	e.exec(t, `INSERT INTO test_account (id, full_name, role, password_hash) VALUES ('uji_safety', 'Dewi', 'safety', 'x')`)
	store := authtest.Store(t, e.pool, e.rdb)
	mux := http.NewServeMux()
	api := httpx.NewAPI(mux)
	api.UseMiddleware(sitestate.Middleware(sitestate.NewProvider(e.pool, e.rdb)))
	RegisterRoutes(api, NewHandler(e.svc), auth.RequireAccess(store), auth.RequireAccess(store, access.KeyDispatch))
	w := &web{h: httpx.Wrap(mux), env: e}
	var err error
	if w.disp, err = authtest.IssueControl(t.Context(), store, dispatcher); err != nil {
		t.Fatal(err)
	}
	if w.safety, err = authtest.IssueControl(t.Context(), store, "uji_safety"); err != nil {
		t.Fatal(err)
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
		rq.AddCookie(&http.Cookie{Name: "fms_lang", Value: r.lang})
	}
	rec := httptest.NewRecorder()
	w.h.ServeHTTP(rec, rq)
	return rec.Code, rec.Header(), strings.TrimSpace(rec.Body.String())
}

func (w *web) as(t *testing.T, method, path, body string) (int, string) {
	t.Helper()
	code, _, b := w.do(t, req{method: method, path: path, body: body, token: w.disp})
	return code, b
}

func (w *web) expect(t *testing.T, r req, status int, body string) {
	t.Helper()
	if code, _, got := w.do(t, r); code != status || got != body {
		t.Errorf("%s %s\n got  %d %s\n want %d %s", r.method, r.path, code, got, status, body)
	}
}

// Old requireAccess ran before the id and the body were read: no session is 401, a role without `dispatch` is 403, both
// with an id and a body that would be a 400, and never the 400.
func TestAccessFleets(t *testing.T) {
	w := newWeb(t)
	routes := []req{
		{method: http.MethodGet, path: "/api/fleets/setting"},
		{method: http.MethodPost, path: "/api/fleets/preview", body: `{`},
		{method: http.MethodPost, path: "/api/fleets", body: `{`},
		{method: http.MethodPatch, path: "/api/fleets/F2", body: `{`},
		{method: http.MethodPatch, path: "/api/fleets/x1", body: `{`},
		{method: http.MethodDelete, path: "/api/fleets/F2"},
		{method: http.MethodDelete, path: "/api/fleets/x1"},
	}
	for _, r := range routes {
		w.expect(t, r, http.StatusUnauthorized, unauthorized)
		r.token = "not-a-session"
		w.expect(t, r, http.StatusUnauthorized, unauthorized)
		r.token = w.safety
		w.expect(t, r, http.StatusForbidden, forbidden)
		r.lang = "en"
		w.expect(t, r, http.StatusForbidden,
			`{"error":{"code":"FORBIDDEN","message":"This account has no access to that feature. Ask an admin to add access."}}`)
	}
	w.expect(t, req{method: http.MethodGet, path: "/api/fleets"}, http.StatusUnauthorized, unauthorized)
	// the plain list needs a login only (requireAccess() without a key)
	for _, token := range []string{w.safety, w.disp} {
		if code, _, _ := w.do(t, req{method: http.MethodGet, path: "/api/fleets", token: token}); code != http.StatusOK {
			t.Errorf("GET /api/fleets: %d", code)
		}
	}
	w.env.lines(t) // nothing was written
	if w.env.count(t, `SELECT count(*)::int FROM fleet`) != 5 || w.env.count(t, `SELECT count(*)::int FROM audit_log WHERE entity = 'fleet'`) != 0 {
		t.Error("a refused call wrote to the database")
	}
}

func TestFleetsHTTPReads(t *testing.T) {
	w := newWeb(t)
	code, h, list := w.do(t, req{method: http.MethodGet, path: "/api/fleets", token: w.disp})
	ensure(t, code == 200 && h.Get("Cache-Control") == "" &&
		strings.HasPrefix(list, `{"data":[{"id":"F1","name":"Fleet EX-01","loaderUnitId":null,"materialCode":"OB","materialName":"`) &&
		strings.Contains(list, `"haulRouteId":"R-F1-HAUL","returnRouteId":"R-F1-RETURN"}`), "list %d %q %s", code, h.Get("Cache-Control"), list)
	code, h, setting := w.do(t, req{method: http.MethodGet, path: "/api/fleets/setting", token: w.disp})
	ensure(t, code == 200 && h.Get("Cache-Control") == "no-store" && strings.HasPrefix(setting, `{"data":{"maxTrucks":60,"moves":[`) && strings.Contains(setting, `],"fleets":[{"id":"F1",`) &&
		strings.HasSuffix(setting, `]}}`), "setting %d %q %.300s", code, h.Get("Cache-Control"), setting)
	ensure(t, containsAll(setting, `],"fronts":[{"id":"GF-`, `],"dumps":[{"id":`, `],"trucks":[{"unitId":"DT-`), "setting parts %.300s", setting)
	code, pv := w.as(t, http.MethodPost, "/api/fleets/preview",
		`{"loadGeofenceId":"GF-LZ-05","materialCode":"COAL","dumpGeofenceId":"GF-DZ-ROM","truckIds":["DT-305","DT-306"],"extra":1}`)
	ensure(t, code == 200 && strings.HasPrefix(pv, `{"data":{"routeChanged":true,"haul":{"edges":[{"edge":"`), "preview %d %.400s", code, pv)
	ensure(t, containsAll(pv, `"geometry":{"type":"LineString","coordinates":[[`, `"base":{"passes":0,"loadMin":`, `"truckModel":"FMX440-8x4","mixedModels":false}}`), "preview parts %.400s", pv)
	ensure(t, w.env.count(t, `SELECT count(*)::int FROM fleet`) == 5, "a preview wrote a fleet")
}

func containsAll(s string, parts ...string) bool {
	for _, p := range parts {
		if !strings.Contains(s, p) {
			return false
		}
	}
	return true
}

type saved struct {
	Data struct {
		ID     string `json:"id"`
		Orders []struct {
			ID     int64  `json:"id"`
			UnitID string `json:"unitId"`
		} `json:"orders"`
		Skipped []struct{ UnitID, Reason string } `json:"skipped"`
	} `json:"data"`
}

func TestFleetsHTTPWrites(t *testing.T) {
	w := newWeb(t)
	code, body := w.as(t, http.MethodPost, "/api/fleets",
		`{"name":"  Fleet Uji ","loadGeofenceId":"GF-LZ-05","materialCode":"COAL","dumpGeofenceId":"GF-DZ-ROM","truckIds":["DT-305","DT-306"]}`)
	var s saved
	if err := json.Unmarshal([]byte(body), &s); err != nil || code != http.StatusCreated || s.Data.ID != "F6" || len(s.Data.Orders) != 2 ||
		s.Data.Orders[0].UnitID != "DT-305" || len(s.Data.Skipped) != 0 || !strings.Contains(body, `"skipped":[]`) {
		t.Fatalf("create %d %s %v", code, body, err)
	}
	if w.env.text(t, `SELECT name FROM fleet WHERE id = 'F6'`) != "Fleet Uji" {
		t.Error("name not trimmed")
	}
	// the dispatch order of the trucks is accepted: they join F6
	f6 := ptr("F6")
	w.env.assigned(t, "DT-305", f6)
	w.env.assigned(t, "DT-306", f6)
	code, body = w.as(t, http.MethodPatch, "/api/fleets/F6", `{"name":"Fleet Uji 2","truckIds":["DT-305","DT-306"],"isActive":true}`)
	if code != 200 || !strings.HasPrefix(body, `{"data":{"id":"F6","orders":[],"skipped":[]}}`) {
		t.Errorf("patch %d %s", code, body)
	}
	if w.env.text(t, `SELECT title FROM conversation WHERE id = 'broadcast:F6'`) != "Fleet Uji 2" ||
		w.env.text(t, `SELECT data::text FROM audit_log WHERE action = 'fleet_update' AND entity_id = 'F6'`) !=
			`{"name": "Fleet Uji 2", "isActive": true, "truckIds": ["DT-305", "DT-306"], "loadChanged": false, "routeChanged": false, "confirmRouteChange": false}` {
		t.Errorf("conversation title or update audit: %s", w.env.text(t, `SELECT data::text FROM audit_log WHERE action = 'fleet_update' AND entity_id = 'F6'`))
	}
	// an active fleet cannot be deleted; switch it off with its trucks gone first
	code, body = w.as(t, http.MethodDelete, "/api/fleets/F6", "")
	if code != 409 || !strings.Contains(body, `"code":"FLEET_IN_USE"`) {
		t.Errorf("delete active %d %s", code, body)
	}
}

// A rename changes the name only: the trucks stay without a new order, a fleet that is off stays off.
func TestPatchNameOnly(t *testing.T) {
	w := newWeb(t)
	for _, id := range []string{"F2", "F5"} {
		code, body := w.as(t, http.MethodPatch, "/api/fleets/"+id, `{"name":"Fleet Baru `+id+`"}`)
		ensure(t, code == 200 && body == `{"data":{"id":"`+id+`","orders":[],"skipped":[]}}`, "patch %d %s", code, body)
	}
	ensure(t, len(*w.env.openTrucks(t, "F2")) == 9 && w.env.count(t, `SELECT count(*)::int FROM dispatch_order WHERE status = 'sent'
		AND kind = 'assign_fleet' AND fleet_id IS NULL`) == 0, "the rename took trucks out")
	ensure(t, w.env.text(t, `SELECT name || is_active::text FROM fleet WHERE id = 'F5'`) == "Fleet Baru F5false", "the rename switched F5 on")
	code, body := w.as(t, http.MethodPatch, "/api/fleets/F2", `{"confirmRouteChange":true}`)
	ensure(t, code == 400 && body == `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid: Tidak ada yang diubah.."}}`, "empty patch %d %s", code, body)
}

func TestFleetHaulGroup(t *testing.T) {
	w := newWeb(t)
	const read = `SELECT coalesce(haul_group, '-') FROM fleet WHERE id = $1`
	for _, c := range [][2]string{
		{`{"haulGroup":"internal"}`, "internal"},
		{`{"name":"Fleet Dua"}`, "internal"},
		{`{"haulGroup":null}`, "-"},
		{`{"haulGroup":"external"}`, "external"},
	} {
		code, body := w.as(t, http.MethodPatch, "/api/fleets/F2", c[0])
		got := w.env.text(t, read, "F2")
		ensure(t, code == 200 && got == c[1], "%s: %d %s, stored %s", c[0], code, body, got)
	}
	_, setting := w.as(t, http.MethodGet, "/api/fleets/setting", "")
	ensure(t, strings.Contains(setting, `"name":"Fleet Dua","isActive":true,"haulGroup":"external","materialCode":`), "setting %.600s", setting)
	code, body := w.as(t, http.MethodPost, "/api/fleets",
		`{"name":"Fleet Uji","loadGeofenceId":"GF-LZ-05","materialCode":"COAL","dumpGeofenceId":"GF-DZ-ROM","haulGroup":"internal"}`)
	ensure(t, code == 201 && w.env.text(t, read, "F6") == "internal", "create %d %s", code, body)
}

func TestFleetsHTTPErrors(t *testing.T) {
	w := newWeb(t)
	cases := []struct {
		r      req
		status int
		body   string
	}{
		{req{method: http.MethodPost, path: "/api/fleets"}, 400, notJSON},
		{req{method: http.MethodPost, path: "/api/fleets", body: `{`}, 400, notJSON},
		{req{method: http.MethodPost, path: "/api/fleets/preview"}, 400, notJSON},
		{req{method: http.MethodPatch, path: "/api/fleets/F2", body: `{`}, 400, notJSON},
		{
			req{method: http.MethodPost, path: "/api/fleets", body: `{"name":"ab"}`},
			400,
			`{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid (name): Isi nama fleet minimal 3 huruf.."}}`,
		}, // the message ends with a period and the old template adds one
		{
			req{method: http.MethodPost, path: "/api/fleets", body: `{"name":"abc","loadGeofenceId":"GF-LZ-05","materialCode":"COAL","dumpGeofenceId":"x"}`, lang: "en"},
			400,
			`{"error":{"code":"VALIDATION","message":"The submitted data is not valid (dumpGeofenceId): Invalid geofence ID."}}`,
		},
		{
			req{method: http.MethodPatch, path: "/api/fleets/x1", body: `{}`},
			400,
			`{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid: Fleet tidak valid."}}`,
		},
		{
			req{method: http.MethodDelete, path: "/api/fleets/x1"},
			400,
			`{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid: Fleet tidak valid."}}`,
		},
		{req{method: http.MethodPatch, path: "/api/fleets/F9", body: `{"name":"Fleet Baru"}`}, 404, fleetGone},
		{req{method: http.MethodDelete, path: "/api/fleets/F9"}, 404, fleetGone},
		{req{
			method: http.MethodPost, path: "/api/fleets/preview",
			body: `{"loadGeofenceId":"GF-LZ-05","materialCode":"COAL","dumpGeofenceId":"GF-DZ-ROM","fleetId":"F9"}`,
		}, 404, fleetGone},
		{
			req{
				method: http.MethodPost, path: "/api/fleets/preview",
				body: `{"loadGeofenceId":"GF-LZ-05","materialCode":"COAL","dumpGeofenceId":"GF-DZ-ROM","fleetId":"x"}`,
			},
			400,
			`{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid (fleetId): Fleet tidak valid."}}`,
		},
	}
	for _, c := range cases {
		c.r.token = w.disp
		w.expect(t, c.r, c.status, c.body)
	}
}

// Types the handlers send. Passes and payloads are plain Object[float64] (positive finite numbers from jsonb, the
// alias the api already has), which CheckType does not accept, so FleetTruckDTO and FleetSettingDTO are
// checked through their other fields.
func TestFleetTypesCheckType(t *testing.T) {
	for _, v := range []any{
		FleetCardDTO{},
		FleetFrontDTO{},
		FleetUsedByDTO{},
		FleetDumpDTO{},
		FleetMaterialDTO{},
		FleetPreviewDTO{},
		FleetRouteGeoDTO{},
		FleetBaseDTO{},
		FleetPlanFiguresDTO{},
		FleetSaveResultDTO{},
		FleetIDDTO{},
		FleetPlainDTO{},
		simFleetsChangedCmd{},
		siteChanged{},
		AreaFleet{},
		RefreshResult{},
	} {
		jsjson.CheckType(t, reflect.TypeOf(v))
	}
}
