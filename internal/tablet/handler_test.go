package tablet

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/sitestate"
)

func (e *env) server() http.Handler {
	mux := http.NewServeMux()
	api := httpx.NewAPI(mux)
	api.UseMiddleware(sitestate.Middleware(sitestate.NewProvider(e.pool, e.rdb)))
	RegisterRoutes(api, NewHandler(e.svc, e.store), auth.RequireTablet(e.store))
	return httpx.Wrap(mux)
}

type call struct {
	method, path, body string
	header             map[string]string
}

func do(t *testing.T, h http.Handler, c call) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), c.method, c.path, strings.NewReader(c.body))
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

func body(rec *httptest.ResponseRecorder) string { return strings.TrimSpace(rec.Body.String()) }

func check(t *testing.T, rec *httptest.ResponseRecorder, status int, want string) {
	t.Helper()
	if rec.Code != status || body(rec) != want {
		t.Errorf("got %d %s\nwant %d %s", rec.Code, body(rec), status, want)
	}
}

const loginBudi = `{"unitId":"DT-101","operatorId":"OPR-1001","pin":"1234"}`

// cookieToken is the fms_tablet value of the response.
func cookieToken(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	for _, c := range rec.Result().Cookies() {
		if c.Name == auth.CookieTablet {
			return c.Value
		}
	}
	t.Fatalf("no %s cookie in %v", auth.CookieTablet, rec.Header().Values("Set-Cookie"))
	return ""
}

// D-P4-3: without X-FMS-Client the body is the old one; with `android` it adds the token, which also works as Bearer.
func TestLoginAndroidToken(t *testing.T) {
	e := newEnv(t, noon)
	h := e.server()
	rec := do(t, h, call{method: http.MethodPost, path: "/api/tablet/login", body: loginBudi})
	check(t, rec, http.StatusOK, `{"data":{"unitId":"DT-101","operator":{"id":"OPR-1001","name":"Budi"},"sessionId":1}}`)
	if c := rec.Header().Get("Set-Cookie"); !strings.HasPrefix(c, "fms_tablet=") || !strings.Contains(c, "; Path=/; Expires=") ||
		!strings.HasSuffix(c, "; Max-Age=46740; HttpOnly; SameSite=lax") {
		t.Errorf("Set-Cookie %q", c)
	}
	cookieToken(t, rec)

	rec = do(t, h, call{
		method: http.MethodPost, path: "/api/tablet/login", body: loginBudi,
		header: map[string]string{"X-FMS-Client": "android"},
	})
	token := cookieToken(t, rec)
	check(t, rec, http.StatusOK, `{"data":{"unitId":"DT-101","operator":{"id":"OPR-1001","name":"Budi"},"sessionId":2,"token":"`+token+`"}}`)
	// the Bearer token is a valid tablet session (404: the operator has no photo, not 401)
	rec = do(t, h, call{method: http.MethodGet, path: "/api/tablet/photo", header: map[string]string{"Authorization": "Bearer " + token}})
	check(t, rec, http.StatusNotFound, `{"error":{"code":"NOT_FOUND","message":"Foto operator OPR-1001 tidak ditemukan. Muat ulang halaman lalu coba lagi."}}`)
}

// Logout closes the session `logout`, holds the unit like Shift end, revokes the token and deletes the cookie; a
// second logout (no session) only deletes the cookie.
func TestLogoutRevokesAndHolds(t *testing.T) {
	e := newEnv(t, noon)
	h := e.server()
	token := cookieToken(t, do(t, h, call{method: http.MethodPost, path: "/api/tablet/login", body: loginBudi}))
	e.rec.Reset()
	cookie := map[string]string{"Cookie": auth.CookieTablet + "=" + token}
	rec := do(t, h, call{method: http.MethodPost, path: "/api/tablet/logout", header: cookie})
	check(t, rec, http.StatusOK, `{"data":{"loggedOut":true}}`)
	if c := rec.Header().Get("Set-Cookie"); c != "fms_tablet=; Path=/; Max-Age=0; HttpOnly; SameSite=lax" {
		t.Errorf("Set-Cookie %q", c)
	}
	if got := e.endReason(t, 1); got != "logout" {
		t.Errorf("end_reason %q", got)
	}
	e.lines(t, hold(noon, budi, dt101, false)...)
	if s, err := e.store.TabletOwner(t.Context(), token); err != nil || s != nil {
		t.Errorf("token still valid (session present %t): %v", s != nil, err) // not %+v: it holds the token
	}
	var revoked bool
	if err := e.pool.QueryRow(t.Context(), `SELECT revoked_at IS NOT NULL FROM auth_session`).Scan(&revoked); err != nil || !revoked {
		t.Errorf("auth_session not revoked: %v", err)
	}

	e.rec.Reset()
	rec = do(t, h, call{method: http.MethodPost, path: "/api/tablet/logout", header: cookie})
	check(t, rec, http.StatusOK, `{"data":{"loggedOut":true}}`)
	e.lines(t)
	rec = do(t, h, call{method: http.MethodPost, path: "/api/tablet/logout"})
	check(t, rec, http.StatusOK, `{"data":{"loggedOut":true}}`)
}

// "logout di WBN dengan cookie MBMA": a token that is not one of this site touches no session and the cookie stays.
func TestLogoutOtherSiteToken(t *testing.T) {
	e := newEnv(t, noon)
	h := e.server()
	r := e.login(t, dt101, budi)
	e.rec.Reset()
	rec := do(t, h, call{method: http.MethodPost, path: "/api/tablet/logout", header: map[string]string{
		"Cookie": auth.CookieTablet + "=" + strings.Repeat("A", 43),
	}})
	check(t, rec, http.StatusOK, `{"data":{"loggedOut":true}}`)
	if c := rec.Header().Values("Set-Cookie"); len(c) != 0 {
		t.Errorf("Set-Cookie %q", c)
	}
	if got := e.endReason(t, r.SessionID); got != "" {
		t.Errorf("session closed: %s", got)
	}
	e.lines(t)
}

// The operator the control room picked (tablet:expected) is first in the roster, of any crew, until someone logs in.
func TestRosterExpectedOperator(t *testing.T) {
	e := newEnv(t, noon)
	key := realtime.KeyTabletExpected(dt101)
	e.rdb.Set(t.Context(), key, nina, 0)
	r, err := e.svc.RosterFor(t.Context(), e.cal, dt101)
	if err != nil || r.Expected == nil || *r.Expected != nina {
		t.Fatalf("%+v %v", r, err)
	}
	got := ids(r.Operators, func(o RosterRow) string { return o.ID })
	if !reflect.DeepEqual(got, []string{nina, budi, spare}) {
		t.Errorf("operators %v", got)
	}
	e.rdb.Set(t.Context(), key, spare, 0) // already on the list: moved, not doubled
	if r, err = e.svc.RosterFor(t.Context(), e.cal, dt101); err != nil || len(r.Operators) != 2 || r.Operators[0].ID != spare {
		t.Errorf("%+v %v", r, err)
	}
	e.login(t, dt101, budi)
	if e.rdb.Exists(t.Context(), key).Val() != 0 {
		t.Error("the pick is still there after a login")
	}
	e.rdb.Set(t.Context(), key, "OPR-9999", 0) // no such operator (any more)
	if r, err = e.svc.RosterFor(t.Context(), e.cal, dt101); err != nil || r.Expected != nil {
		t.Errorf("unknown pick: %+v %v", r, err)
	}
}

// D-P4-4: logout revokes the Bearer token the request used.
func TestLogoutBearer(t *testing.T) {
	e := newEnv(t, noon)
	h := e.server()
	r := e.login(t, dt101, budi)
	rec := do(t, h, call{method: http.MethodPost, path: "/api/tablet/logout", header: map[string]string{"Authorization": "Bearer " + r.Token}})
	check(t, rec, http.StatusOK, `{"data":{"loggedOut":true}}`)
	if e.endReason(t, r.SessionID) != "logout" {
		t.Errorf("session not closed")
	}
	var revoked bool
	if err := e.pool.QueryRow(t.Context(), `SELECT revoked_at IS NOT NULL FROM auth_session`).Scan(&revoked); err != nil || !revoked {
		t.Errorf("Bearer auth_session not revoked: %v", err)
	}
}

func TestLoginErrorsOverHTTP(t *testing.T) {
	e := newEnv(t, noon)
	h := e.server()
	en := map[string]string{"Cookie": i18n.LocaleCookie + "=en"}
	for _, c := range []struct {
		name   string
		call   call
		status int
		want   string
	}{
		{
			"missing operatorId",
			call{body: `{"unitId":"DT-101"}`},
			400,
			`{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid (operatorId): Input tidak valid: diharapkan string, diterima undefined."}}`,
		},
		{
			"bad unit id",
			call{body: `{"unitId":"dt 101","operatorId":"OPR-1001","pin":"1234"}`},
			400,
			`{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid (unitId): Kode unit tidak valid."}}`,
		},
		{
			"bad operator id",
			call{body: `{"unitId":"DT-101","operatorId":"1001","pin":"1234"}`},
			400,
			`{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid (operatorId): Operator tidak valid."}}`,
		},
		{
			"bad pin",
			call{body: `{"unitId":"DT-101","operatorId":"OPR-1001","pin":"12a4"}`},
			400,
			`{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid (pin): PIN berupa 4 sampai 6 angka."}}`,
		},
		{
			"pin is a number",
			call{body: `{"unitId":"DT-101","operatorId":"OPR-1001","pin":1234}`},
			400,
			`{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid (pin): Input tidak valid: diharapkan string, diterima number."}}`,
		},
		{
			"missing pin en",
			call{body: `{"unitId":"DT-101","operatorId":"OPR-1001"}`, header: en},
			400,
			`{"error":{"code":"VALIDATION","message":"The submitted data is not valid (pin): Invalid input: expected string, received undefined."}}`,
		},
		{
			"bad pin en",
			call{body: `{"unitId":"DT-101","operatorId":"OPR-1001","pin":"1"}`, header: en},
			400,
			`{"error":{"code":"VALIDATION","message":"The submitted data is not valid (pin): PIN must be 4 to 6 digits."}}`,
		},
		{
			"not json",
			call{body: `{`},
			400,
			`{"error":{"code":"BAD_REQUEST","message":"Body permintaan bukan JSON yang valid."}}`,
		},
		{
			"unit without tablet",
			call{body: `{"unitId":"LV-01","operatorId":"OPR-1001","pin":"1234"}`},
			404,
			`{"error":{"code":"NOT_FOUND","message":"Tablet unit LV-01 tidak ditemukan. Muat ulang halaman lalu coba lagi."}}`,
		},
		{
			"wrong pin en",
			call{body: `{"unitId":"DT-101","operatorId":"OPR-1002","pin":"9999"}`, header: en},
			401,
			`{"error":{"code":"INVALID_PIN","message":"Wrong PIN, 4 tries left."}}`,
		},
	} {
		c.call.method, c.call.path = http.MethodPost, "/api/tablet/login"
		rec := do(t, h, c.call)
		if rec.Code != c.status || body(rec) != c.want {
			t.Errorf("%s: %d %s\nwant %d %s", c.name, rec.Code, body(rec), c.status, c.want)
		}
	}
}

// Q-P4-4: the Android login has no Bearer yet, so `X-FMS-Client: android` makes Accept-Language count; a web login
// with the same Accept-Language and no cookie stays Indonesian.
func TestLoginErrorLanguageAndroid(t *testing.T) {
	e := newEnv(t, noon)
	h := e.server()
	const badPin = `{"unitId":"DT-101","operatorId":"OPR-1001","pin":"1"}`
	const wantEN = `{"error":{"code":"VALIDATION","message":"The submitted data is not valid (pin): PIN must be 4 to 6 digits."}}`
	const wantID = `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid (pin): PIN berupa 4 sampai 6 angka."}}`
	for _, c := range []struct {
		name   string
		header map[string]string
		want   string
	}{
		{"android en", map[string]string{"X-FMS-Client": "android", "Accept-Language": "en"}, wantEN},
		{"android en-US", map[string]string{"X-FMS-Client": "Android", "Accept-Language": "en-US,id;q=0.8"}, wantEN},
		{"android id", map[string]string{"X-FMS-Client": "android", "Accept-Language": "id"}, wantID},
		{"web en without cookie", map[string]string{"Accept-Language": "en"}, wantID},
		{"web en with cookie id", map[string]string{"Accept-Language": "en", "Cookie": i18n.LocaleCookie + "=id"}, wantID},
	} {
		rec := do(t, h, call{method: http.MethodPost, path: "/api/tablet/login", body: badPin, header: c.header})
		if rec.Code != http.StatusBadRequest || body(rec) != c.want {
			t.Errorf("%s: %d %s\nwant 400 %s", c.name, rec.Code, body(rec), c.want)
		}
	}
}

func TestQueryErrorsOverHTTP(t *testing.T) {
	e := newEnv(t, noon)
	h := e.server()
	en := map[string]string{"Cookie": i18n.LocaleCookie + "=en"}
	for _, c := range []struct {
		name, path string
		header     map[string]string
		status     int
		want       string
	}{
		{
			"roster without unit", "/api/tablet/roster", nil, 400,
			`{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid: Input tidak valid: diharapkan string, diterima null."}}`,
		},
		{
			"roster without unit en", "/api/tablet/roster", en, 400,
			// old zodMessage re-rendered the English text from an issue without its input
			`{"error":{"code":"VALIDATION","message":"The submitted data is not valid: Invalid input: expected string, received undefined."}}`,
		},
		{
			"roster bad unit", "/api/tablet/roster?unit=dt%20101", nil, 400,
			`{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid: Kode unit tidak valid."}}`,
		},
		{
			"roster empty unit", "/api/tablet/roster?unit=", nil, 400,
			`{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid: Kode unit tidak valid."}}`,
		},
		{
			"roster unknown unit en", "/api/tablet/roster?unit=ZZ-999", en, 404,
			`{"error":{"code":"NOT_FOUND","message":"Tablet of unit ZZ-999 not found. Reload the page, then try again."}}`,
		},
		{
			"photo both bad: unit first", "/api/tablet/operators/abc/photo", nil, 400,
			`{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid: Input tidak valid: diharapkan string, diterima null."}}`,
		},
		{
			"photo bad operator", "/api/tablet/operators/abc/photo?unit=DT-101", nil, 400,
			`{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid: Operator tidak valid."}}`,
		},
		{
			"photo not listed", "/api/tablet/operators/OPR-1002/photo?unit=DT-101", nil, 404,
			`{"error":{"code":"NOT_FOUND","message":"Foto operator OPR-1002 tidak ditemukan. Muat ulang halaman lalu coba lagi."}}`,
		},
		{
			"photo without session", "/api/tablet/photo", nil, 401,
			`{"error":{"code":"TABLET_LOGIN_REQUIRED","message":"Operator belum masuk di tablet ini. Pilih nama dan masukkan PIN."}}`,
		},
	} {
		rec := do(t, h, call{method: http.MethodGet, path: c.path, header: c.header})
		if rec.Code != c.status || body(rec) != c.want {
			t.Errorf("%s: %d %s\nwant %d %s", c.name, rec.Code, body(rec), c.status, c.want)
		}
	}
}

// OPERATOR_ID_RE of S:domain-enums.ts takes one site letter after OPR- (OPR-W0001 WBN, OPR-M0001 MBMA), any capital.
func TestOperatorIDPattern(t *testing.T) {
	for id, want := range map[string]bool{
		"OPR-1001": true, "OPR-W0001": true, "OPR-M0001": true, "OPR-M0382": true, "STF-01": true,
		"OPR-m0001": false, "OPR-MB0001": false, "OPR-001": false, "STF-1": false,
		"OPR-m0382": false, "OPR-MM382": false, "OPR-M382": false, "STF-M01": false, "OPR-10011": false,
	} {
		if got := operatorIDRe.MatchString(id); got != want {
			t.Errorf("%s = %v, want %v", id, got, want)
		}
	}
}

func TestUnitsAndRosterShape(t *testing.T) {
	e := newEnv(t, noon)
	exec(t, e.pool,
		`INSERT INTO material (code, name, unit, kind) VALUES ('OB', 'Overburden', 'BCM', 'waste')`,
		`INSERT INTO unit (id, model_id, class, devices, is_active) VALUES ('DT-109', 'M-DT', 'dump_truck', '{"tablet":"x"}', false)`,
		fleetF1[0], fleetF1[1],
		`INSERT INTO fleet_assignment (unit_id, fleet_id, started_at) VALUES ('DT-102', 'F1', now())`,
		`UPDATE operator SET photo_updated_at = '2026-12-01T00:00:00.5Z' WHERE id = 'OPR-1001'`)
	h := e.server()
	check(t, do(t, h, call{method: http.MethodGet, path: "/api/tablet/units"}), http.StatusOK,
		`{"data":[{"id":"DT-101","cls":"dump_truck","model":"FM 260","fleetId":null},`+
			`{"id":"DT-102","cls":"dump_truck","model":"FM 260","fleetId":"F1"},`+
			`{"id":"DT-105","cls":"dump_truck","model":"FM 260","fleetId":null}]}`)
	check(t, do(t, h, call{method: http.MethodGet, path: "/api/tablet/roster?unit=DT-101"}), http.StatusOK,
		`{"data":{"shiftName":"Shift Siang","crew":"A","expected":null,"operators":[`+
			`{"id":"OPR-1001","name":"Budi","employeeNo":"K-1001","photoUpdatedAt":"2026-12-01T00:00:00.500Z","isRoster":true},`+
			`{"id":"OPR-1003","name":"Adi","employeeNo":null,"photoUpdatedAt":null,"isRoster":false}],"others":[`+
			`{"id":"OPR-1007","name":"Cici","employeeNo":"K-1007","photoUpdatedAt":null,"unitId":"DT-105"},`+
			`{"id":"OPR-1009","name":"Dedi","employeeNo":null,"photoUpdatedAt":null,"unitId":"DT-102"}],"timeZone":"Asia/Makassar","tzLabel":"WITA"}}`)
}

// The roster photo and the session photo answer the image with the headers of operator.WritePhoto.
func TestPhotoOK(t *testing.T) {
	e := newEnv(t, noon)
	exec(t, e.pool, `UPDATE operator SET photo = '\x89504e47', photo_mime = 'image/png', photo_updated_at = '2026-12-01T00:00:00Z'
		WHERE id IN ('OPR-1007', 'OPR-1001')`)
	h := e.server()
	r := e.login(t, dt101, budi)
	for _, c := range []call{
		{method: http.MethodGet, path: "/api/tablet/operators/OPR-1007/photo?unit=DT-101&v=x"},
		{method: http.MethodGet, path: "/api/tablet/photo", header: map[string]string{"Cookie": auth.CookieTablet + "=" + r.Token}},
	} {
		rec := do(t, h, c)
		if rec.Code != http.StatusOK || rec.Body.String() != "\x89PNG" || rec.Header().Get("Content-Type") != "image/png" ||
			rec.Header().Get("Cache-Control") != "private, max-age=86400" ||
			rec.Header().Get("Last-Modified") != "Tue, 01 Dec 2026 00:00:00 GMT" {
			t.Errorf("%s: %d %q %v", c.path, rec.Code, rec.Body.String(), rec.Header())
		}
	}
}

func TestResponseTypesEncodeLikeJS(t *testing.T) {
	for _, typ := range []reflect.Type{
		reflect.TypeFor[UnitsOutput](), reflect.TypeFor[RosterOutput](), reflect.TypeFor[TabletLoginOutput](), reflect.TypeFor[TabletLogoutOutput](),
	} {
		jsjson.CheckType(t, typ)
	}
}
