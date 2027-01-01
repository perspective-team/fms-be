package breakdown

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/auth/authtest"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
)

// httpEnv serves the four routes behind the real session store and role access map.
type httpEnv struct {
	*boardEnv
	h     http.Handler
	store *auth.Store
}

func newHTTPEnv(t *testing.T) *httpEnv {
	t.Helper()
	return serve(t, newBoardEnv(t))
}

// serve puts the routes on a new session store (and so a new role access cache).
func serve(t *testing.T, e *boardEnv) *httpEnv {
	t.Helper()
	store := authtest.Store(t, e.pool, e.rdb)
	mux := http.NewServeMux()
	RegisterRoutes(httpx.NewAPI(mux), NewHandler(e.svc), store)
	return &httpEnv{boardEnv: e, h: httpx.Wrap(mux), store: store}
}

type req struct {
	method, path, body string
	user               string // app_user id with a session, "" for none
	en                 bool
}

func (e *httpEnv) call(t *testing.T, r req) *httptest.ResponseRecorder {
	t.Helper()
	hr := httptest.NewRequestWithContext(t.Context(), r.method, r.path, strings.NewReader(r.body))
	if r.body != "" {
		hr.Header.Set("Content-Type", "application/json")
	}
	var cookies []string
	if r.user != "" {
		tok, err := authtest.IssueControl(t.Context(), e.store, r.user)
		if err != nil {
			t.Fatal(err)
		}
		cookies = append(cookies, auth.CookieControl+"="+tok)
	}
	if r.en {
		cookies = append(cookies, i18n.LocaleCookie+"=en")
	}
	if len(cookies) > 0 {
		hr.Header.Set("Cookie", strings.Join(cookies, "; "))
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, hr)
	return rec
}

func (e *httpEnv) expect(t *testing.T, r req, status int, body string) {
	t.Helper()
	rec := e.call(t, r)
	if got := strings.TrimSpace(rec.Body.String()); rec.Code != status || got != body {
		t.Errorf("%s %s %s\n got %d %s\nwant %d %s", r.method, r.path, r.body, rec.Code, got, status, body)
	}
}

func errBody(code, msg string) string {
	return `{"error":{"code":"` + code + `","message":"` + msg + `"}}`
}

const (
	wantUnauthorized = `{"error":{"code":"UNAUTHORIZED","message":"Sesi berakhir. Silakan masuk lagi."}}`
	wantForbidden    = `{"error":{"code":"FORBIDDEN","message":"Akun ini tidak punya akses ke fitur tersebut. Minta admin menambah akses."}}`
	bad              = "Data yang dikirim tidak valid"
	badEN            = "The submitted data is not valid"
	notJSON          = "Body permintaan bukan JSON yang valid."
)

// The dispatcher reports a breakdown for a unit: 201 and the DTO, source dispatcher, actor the user, the worker is told
// through evt:ops and the simulator stops the unit.
func TestCreateFromControlRoom(t *testing.T) {
	e := newHTTPEnv(t)
	e.setLive(t, unitC, liveJSON)
	rec := e.call(t, req{
		method: http.MethodPost, path: "/api/breakdowns", user: actorDisp,
		body: `{"unitId":"DT-103","categoryCode":"B01","note":"  ditelepon operator  ","extra":1}`,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var created struct{ Data struct{ ID int64 } }
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	id1 := created.Data.ID
	b := e.get(t, id1)
	want := fmt.Sprintf(`{"data":%s}`, jsonOf(t, b))
	if got := strings.TrimSpace(rec.Body.String()); got != want {
		t.Errorf("body\n got %s\nwant %s", got, want)
	}
	if b.Source != "dispatcher" || b.OperatorID != nil || b.UnitID != unitC || b.CategoryCode != "B01" || b.Description == nil ||
		*b.Description != "ditelepon operator" || b.LocationLabel == nil || *b.LocationLabel != "HR-01 KM 3,2" {
		t.Errorf("row = %+v", b)
	}
	wantOps := fmt.Sprintf(`{"ts":"2026-12-05T02:00:00.000Z","actor":"dispatcher","type":"breakdown_reported","unitId":"DT-103","breakdownId":%d,"categoryCode":"B01","note":"ditelepon operator","lon":117.5,"lat":-1.25}`, id1)
	if got := opsData(t, e.rdb); len(got) != 1 || got[0] != wantOps {
		t.Errorf("evt:ops = %v, want [%s]", got, wantOps)
	}
	if got := e.feed.take(t, 1); got[0] != `cmd:sim {"cmd":"breakdown","unitId":"DT-103","categoryCode":"B01"}` {
		t.Errorf("cmd:sim = %q", got)
	}
}

// The refusals of create and the empty note.
func TestCreateFromControlRoomRefusals(t *testing.T) {
	e := newHTTPEnv(t)
	rec := e.call(t, req{method: http.MethodPost, path: "/api/breakdowns", user: actorDisp, body: `{"unitId":"DT-103","categoryCode":"B01"}`})
	if rec.Code != http.StatusCreated {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var created struct{ Data struct{ ID int64 } }
	// a second report for the open unit: 409 with the old text
	e.expect(t, req{method: http.MethodPost, path: "/api/breakdowns", user: actorDisp, body: `{"unitId":"DT-103","categoryCode":"B01"}`},
		http.StatusConflict, errBody("CONFLICT", "DT-103 masih punya breakdown yang belum selesai. Perbarui laporan yang ada."))
	// an unknown category passes the format check and fails the lookup
	e.expect(t, req{method: http.MethodPost, path: "/api/breakdowns", user: actorDisp, body: `{"unitId":"DT-107","categoryCode":"B77"}`},
		http.StatusBadRequest, errBody("BAD_REQUEST", "Kategori breakdown tidak dikenal."))
	// an empty note is kept as an empty description, not null (`input.note ?? null`)
	rec = e.call(t, req{method: http.MethodPost, path: "/api/breakdowns", user: "maintenance", body: `{"unitId":"DT-107","categoryCode":"B02","note":"   "}`})
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || rec.Code != http.StatusCreated {
		t.Fatalf("status %d: %s (%v)", rec.Code, rec.Body, err)
	}
	if d := e.get(t, created.Data.ID).Description; d == nil || *d != "" {
		t.Errorf("description = %v, want an empty string", d)
	}
}

// requireAccess runs before the id and the body are read: no session is 401 and a role without the keys is 403, even
// with a body or id that would fail (never a 400). The board is open to roles with maintenance, live or alerts.
func TestAccessBreakdowns(t *testing.T) {
	e := newHTTPEnv(t)
	id := e.seed(t, unitD, "B01", "reported")
	for _, r := range []req{
		{method: http.MethodGet, path: "/api/breakdowns"},
		{method: http.MethodPost, path: "/api/breakdowns", body: `nope`},
		{method: http.MethodPatch, path: "/api/breakdowns/abc", body: `nope`},
		{method: http.MethodGet, path: "/api/breakdowns/abc/suggestion"},
	} {
		e.expect(t, r, http.StatusUnauthorized, wantUnauthorized)
	}
	// safety has live and alerts (the board) but neither maintenance nor dispatch (every write and the suggestion)
	for _, r := range []req{
		{method: http.MethodPost, path: "/api/breakdowns", body: `nope`, user: "safety"},
		{method: http.MethodPatch, path: "/api/breakdowns/abc", body: `nope`, user: "safety"},
		{method: http.MethodPatch, path: fmt.Sprintf("/api/breakdowns/%d", id), body: `{"action":"acknowledge"}`, user: "safety"},
		{method: http.MethodGet, path: "/api/breakdowns/abc/suggestion", user: "safety"},
	} {
		e.expect(t, r, http.StatusForbidden, wantForbidden)
	}
	if rec := e.call(t, req{method: http.MethodGet, path: "/api/breakdowns", user: "safety"}); rec.Code != http.StatusOK {
		t.Errorf("board for safety = %d: %s", rec.Code, rec.Body)
	}
	if s := e.get(t, id).Status; s != "reported" {
		t.Errorf("status = %s: a refused call changed the row", s)
	}
	// without live and alerts (and no maintenance) the board is 403 too
	if _, err := e.pool.Exec(t.Context(), `DELETE FROM test_role_access WHERE role_id = 'safety' AND access_key IN ('live', 'alerts')`); err != nil {
		t.Fatal(err)
	}
	// a new store: the old one cached the role map
	again := serve(t, e.boardEnv)
	again.expect(t, req{method: http.MethodGet, path: "/api/breakdowns", user: "safety"}, http.StatusForbidden, wantForbidden)
}

// The first issue of zod, in zod's words, in both languages; the id is read before the body.
func TestCreateValidation(t *testing.T) {
	e := newHTTPEnv(t)
	long := strings.Repeat("x", 501)
	for _, c := range []struct{ name, body, id, en string }{
		{"empty object", `{}`, bad + " (unitId): Input tidak valid: diharapkan string, diterima undefined.", badEN + " (unitId): Invalid input: expected string, received undefined."},
		{"unit pattern", `{"unitId":"x","categoryCode":"B01"}`, bad + " (unitId): Kode unit tidak valid.", badEN + " (unitId): Invalid unit code."},
		{"unit type", `{"unitId":5,"categoryCode":"B01"}`, bad + " (unitId): Input tidak valid: diharapkan string, diterima number.", badEN + " (unitId): Invalid input: expected string, received undefined."},
		{"category missing", `{"unitId":"DT-103"}`, bad + " (categoryCode): Input tidak valid: diharapkan string, diterima undefined.", badEN + " (categoryCode): Invalid input: expected string, received undefined."},
		{"category pattern", `{"unitId":"DT-103","categoryCode":"B1"}`, bad + " (categoryCode): Kategori breakdown tidak valid.", badEN + " (categoryCode): Invalid breakdown category."},
		{"unit before category", `{"unitId":"x","categoryCode":"y"}`, bad + " (unitId): Kode unit tidak valid.", badEN + " (unitId): Invalid unit code."},
		{"note type", `{"unitId":"DT-103","categoryCode":"B01","note":5}`, bad + " (note): Input tidak valid: diharapkan string, diterima number.", badEN + " (note): Invalid input: expected string, received undefined."},
		{"note null", `{"unitId":"DT-103","categoryCode":"B01","note":null}`, bad + " (note): Input tidak valid: diharapkan string, diterima null.", badEN + " (note): Invalid input: expected string, received undefined."},
		{"note long", `{"unitId":"DT-103","categoryCode":"B01","note":" ` + long + `"}`, bad + " (note): Terlalu besar: diharapkan string memiliki <=500 karakter.", badEN + " (note): Too big: expected string to have <=500 characters."},
		{"null body", `null`, bad + ": Input tidak valid: diharapkan object, diterima null.", badEN + ": Invalid input: expected object, received undefined."},
		{"array body", `[]`, bad + ": Input tidak valid: diharapkan object, diterima array.", badEN + ": Invalid input: expected object, received undefined."},
		{"string body", `"x"`, bad + ": Input tidak valid: diharapkan object, diterima string.", badEN + ": Invalid input: expected object, received undefined."},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := req{method: http.MethodPost, path: "/api/breakdowns", user: actorDisp, body: c.body}
			e.expect(t, r, http.StatusBadRequest, errBody("VALIDATION", c.id))
			r.en = true
			e.expect(t, r, http.StatusBadRequest, errBody("VALIDATION", c.en))
		})
	}
	for _, body := range []string{`{`, `nope`} {
		e.expect(t, req{method: http.MethodPost, path: "/api/breakdowns", user: actorDisp, body: body}, http.StatusBadRequest, errBody("BAD_REQUEST", notJSON))
	}
	e.expect(t, req{method: http.MethodPost, path: "/api/breakdowns", user: actorDisp}, http.StatusBadRequest, errBody("BAD_REQUEST", notJSON))
	if n := len(opsData(t, e.rdb)); n != 0 {
		t.Errorf("%d evt:ops entries after refused bodies", n)
	}
}

func TestUpdateValidation(t *testing.T) {
	e := newHTTPEnv(t)
	long := strings.Repeat("x", 81)
	discriminator := "Invalid discriminator value. Expected 'acknowledge' | 'dispatch' | 'start_repair' | 'resolve' | 'set_eta' | 'set_category' | 'set_hm'"
	number := func(s string) string { return "Input tidak valid: diharapkan number, diterima " + s }
	str := func(s string) string { return "Input tidak valid: diharapkan string, diterima " + s }
	const enStr = "Invalid input: expected string, received undefined"
	const enNum = "Invalid input: expected number, received undefined"
	for _, c := range []struct{ name, body, id, en string }{
		{"no action", `{}`, " (action): Input tidak valid", " (action): " + discriminator},
		{"action type", `{"action":5}`, " (action): Input tidak valid", " (action): " + discriminator},
		{"action null", `{"action":null}`, " (action): Input tidak valid", " (action): " + discriminator},
		{"unknown action", `{"action":"foo"}`, " (action): Input tidak valid", " (action): " + discriminator},
		{"null body", `null`, ": Input tidak valid: diharapkan object, diterima null", ": Invalid input: expected object, received undefined"},
		{"dispatch no assignee", `{"action":"dispatch"}`, " (assignee): " + str("undefined"), " (assignee): " + enStr},
		{"dispatch blank", `{"action":"dispatch","assignee":"   "}`, " (assignee): Terlalu kecil: diharapkan string memiliki >=1 karakter", " (assignee): Too small: expected string to have >=1 characters"},
		{"dispatch type", `{"action":"dispatch","assignee":5}`, " (assignee): " + str("number"), " (assignee): " + enStr},
		{"dispatch long", `{"action":"dispatch","assignee":"` + long + `"}`, " (assignee): Terlalu besar: diharapkan string memiliki <=80 karakter", " (assignee): Too big: expected string to have <=80 characters"},
		{"resolve note long", `{"action":"resolve","note":"` + strings.Repeat("x", 501) + `"}`, " (note): Terlalu besar: diharapkan string memiliki <=500 karakter", " (note): Too big: expected string to have <=500 characters"},
		{"resolve note type", `{"action":"resolve","note":5}`, " (note): " + str("number"), " (note): " + enStr},
		{"resolve note null", `{"action":"resolve","note":null}`, " (note): " + str("null"), " (note): " + enStr},
		{"eta missing", `{"action":"set_eta"}`, " (etaAt): " + str("undefined"), " (etaAt): " + enStr},
		{"eta text", `{"action":"set_eta","etaAt":"besok"}`, " (etaAt): tanggal dan waktu format ISO tidak valid", " (etaAt): Invalid ISO datetime"},
		{"eta no offset", `{"action":"set_eta","etaAt":"2026-12-05T10:00:00"}`, " (etaAt): tanggal dan waktu format ISO tidak valid", " (etaAt): Invalid ISO datetime"},
		{"eta bad day", `{"action":"set_eta","etaAt":"2026-02-30T10:00:00Z"}`, " (etaAt): tanggal dan waktu format ISO tidak valid", " (etaAt): Invalid ISO datetime"},
		{"eta type", `{"action":"set_eta","etaAt":5}`, " (etaAt): " + str("number"), " (etaAt): " + enStr},
		{"category missing", `{"action":"set_category"}`, " (categoryCode): " + str("undefined"), " (categoryCode): " + enStr},
		{"category pattern", `{"action":"set_category","categoryCode":"X1"}`, " (categoryCode): Kategori breakdown tidak valid", " (categoryCode): Invalid breakdown category"},
		{"hm missing", `{"action":"set_hm"}`, " (hmAtReport): " + number("undefined"), " (hmAtReport): " + enNum},
		{"hm negative", `{"action":"set_hm","hmAtReport":-1}`, " (hmAtReport): Terlalu kecil: diharapkan number menjadi >=0", " (hmAtReport): Too small: expected number to be >=0"},
		{"hm too big", `{"action":"set_hm","hmAtReport":10000000}`, " (hmAtReport): Terlalu besar: diharapkan number menjadi <=999999.9", " (hmAtReport): Too big: expected number to be <=999999.9"},
		{"hm text", `{"action":"set_hm","hmAtReport":"5"}`, " (hmAtReport): " + number("string"), " (hmAtReport): " + enNum},
		{"hm resolve negative", `{"action":"set_hm","hmAtReport":1,"hmAtResolve":-2}`, " (hmAtResolve): Terlalu kecil: diharapkan number menjadi >=0", " (hmAtResolve): Too small: expected number to be >=0"},
		{"hm resolve text", `{"action":"set_hm","hmAtReport":1,"hmAtResolve":"a"}`, " (hmAtResolve): " + number("string"), " (hmAtResolve): " + enNum},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := req{method: http.MethodPatch, path: "/api/breakdowns/1", user: actorDisp, body: c.body}
			e.expect(t, r, http.StatusBadRequest, errBody("VALIDATION", bad+c.id+"."))
			r.en = true
			e.expect(t, r, http.StatusBadRequest, errBody("VALIDATION", badEN+c.en+"."))
		})
	}
	// valid shapes pass the parse (the breakdown does not exist: the next error is the 404, not a 400)
	for _, body := range []string{
		`{"action":"acknowledge"}`, `{"action":"dispatch","assignee":" LV-01 "}`, `{"action":"start_repair"}`, `{"action":"resolve"}`,
		`{"action":"set_eta","etaAt":"2026-12-05T10:00:00+08:00"}`, `{"action":"set_eta","etaAt":"2026-12-05T10:00:00.123456Z"}`,
		`{"action":"set_category","categoryCode":"B03"}`, `{"action":"set_hm","hmAtReport":null}`,
		`{"action":"set_hm","hmAtReport":0,"hmAtResolve":null}`, `{"action":"set_hm","hmAtReport":999999.9}`,
	} {
		e.expect(t, req{method: http.MethodPatch, path: "/api/breakdowns/987654", user: actorDisp, body: body},
			http.StatusNotFound, errBody("NOT_FOUND", "Breakdown tidak ditemukan. Muat ulang halaman lalu coba lagi."))
	}
}

// breakdownIdSchema = z.coerce.number().int().positive(): Number() of the segment, parsed before the body.
func TestBreakdownIDParse(t *testing.T) {
	e := newHTTPEnv(t)
	for _, c := range []struct{ id, idText, enText string }{
		{"abc", "Input tidak valid: diharapkan number, diterima NaN", "Invalid input: expected number, received undefined"},
		{"1.5", "Input tidak valid: diharapkan int, diterima number", "Invalid input: expected int, received undefined"},
		{"0", "Terlalu kecil: diharapkan number menjadi >0", "Too small: expected number to be >0"},
		{"-1", "Terlalu kecil: diharapkan number menjadi >0", "Too small: expected number to be >0"},
		{"9007199254740993", "Terlalu besar: diharapkan int menjadi <=9007199254740991", "Too big: expected int to be <=9007199254740991"},
		{"-99999999999999999999", "Terlalu kecil: diharapkan int menjadi >=-9007199254740991", "Too small: expected int to be >=-9007199254740991"},
		{"Infinity", "Input tidak valid: diharapkan number, diterima number", "Invalid input: expected number, received undefined"},
		{"1e400", "Input tidak valid: diharapkan number, diterima number", "Invalid input: expected number, received undefined"},
		{"1_0", "Input tidak valid: diharapkan number, diterima NaN", "Invalid input: expected number, received undefined"},
	} {
		for _, r := range []req{
			{method: http.MethodPatch, path: "/api/breakdowns/" + c.id, body: `nope`}, // the id is read before the body
			{method: http.MethodGet, path: "/api/breakdowns/" + c.id + "/suggestion"},
		} {
			r.user = actorDisp
			e.expect(t, r, http.StatusBadRequest, errBody("VALIDATION", bad+": "+c.idText+"."))
			r.en = true
			e.expect(t, r, http.StatusBadRequest, errBody("VALIDATION", badEN+": "+c.enText+"."))
		}
	}
	// what Number() reads as a positive integer: spaces around, an exponent, hex, leading zeros
	for _, id := range []string{"%207%20", "1e3", "0x10", "007", "+5", "5."} {
		e.expect(t, req{method: http.MethodGet, path: "/api/breakdowns/" + id + "/suggestion", user: actorDisp}, http.StatusOK, `{"data":null}`)
	}
	// a valid id and a body that is not JSON: the 400 of parseJson
	e.expect(t, req{method: http.MethodPatch, path: "/api/breakdowns/5", user: actorDisp, body: `nope`}, http.StatusBadRequest, errBody("BAD_REQUEST", notJSON))
	e.expect(t, req{method: http.MethodPatch, path: "/api/breakdowns/5", user: actorDisp}, http.StatusBadRequest, errBody("BAD_REQUEST", notJSON))
}

// The routes end to end: update result bodies, the suggestion data and the board.
func TestBreakdownRoutes(t *testing.T) {
	e := newHTTPEnv(t)
	id := e.seed(t, unitD, "B01", "reported", "geom=ST_SetSRID(ST_MakePoint(117.1, -0.5), 4326)")
	path := fmt.Sprintf("/api/breakdowns/%d", id)
	e.expect(t, req{method: http.MethodPatch, path: path, user: actorDisp, body: `{"action":"acknowledge"}`}, http.StatusOK,
		fmt.Sprintf(`{"data":{"id":%d,"status":"acknowledged"}}`, id))
	e.feed.take(t, 2)
	e.expect(t, req{method: http.MethodPatch, path: path, user: actorDisp, body: `{"action":"set_category","categoryCode":"B03"}`}, http.StatusOK,
		fmt.Sprintf(`{"data":{"id":%d,"status":"acknowledged","categoryCode":"B03"}}`, id))
	e.feed.take(t, 2)
	e.expect(t, req{method: http.MethodPatch, path: path, user: actorDisp, body: `{"action":"set_hm","hmAtReport":15780.2,"hmAtResolve":null}`}, http.StatusOK,
		fmt.Sprintf(`{"data":{"id":%d,"status":"acknowledged","hmAtReport":15780.2,"hmAtResolve":null,"hmSource":"manual"}}`, id))
	e.feed.take(t, 2)
	// 11.00 at +08:00 is 03.00Z, an hour after the clock
	e.expect(t, req{method: http.MethodPatch, path: path, user: actorDisp, body: `{"action":"set_eta","etaAt":"2026-12-05T11:00:00+08:00"}`}, http.StatusOK,
		fmt.Sprintf(`{"data":{"id":%d,"status":"acknowledged","readyEtaAt":"2026-12-05T03:00:00.000Z"}}`, id))
	e.feed.take(t, 2)
}

func TestBreakdownResponsesSmoke(t *testing.T) {
	e := newHTTPEnv(t)
	id := e.seed(t, unitD, "B01", "reported", "geom=ST_SetSRID(ST_MakePoint(117.1, -0.5), 4326)")
	e.expect(t, req{method: http.MethodGet, path: fmt.Sprintf("/api/breakdowns/%d/suggestion", id), user: actorMaint}, http.StatusOK,
		`{"data":{"assignee":"LV-02","distanceM":null}}`)
	rec := e.call(t, req{method: http.MethodGet, path: "/api/breakdowns", user: actorMaint})
	b := e.get(t, id)
	want := fmt.Sprintf(`{"data":{"items":[%s],"categories":[{"code":"B01","name":"Mesin","icon":null},{"code":"B02","name":"Transmisi","icon":null},{"code":"B03","name":"Hidrolik","icon":null},{"code":"B09","name":"Lainnya","icon":null},{"code":"ENGINE","name":"Mesin","icon":null}],"now":"2026-12-05T02:00:00.000Z"}}`, jsonOf(t, b))
	if got := strings.TrimSpace(rec.Body.String()); rec.Code != http.StatusOK || got != want {
		t.Errorf("board\n got %d %s\nwant 200 %s", rec.Code, got, want)
	}
}
