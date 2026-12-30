package unit

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/auth/authtest"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/sitestate"
	"github.com/perspective-team/fms-be/internal/xlsx"
)

const (
	wantUnauthorized = `{"error":{"code":"UNAUTHORIZED","message":"Sesi berakhir. Silakan masuk lagi."}}`
	wantForbidden    = `{"error":{"code":"FORBIDDEN","message":"Akun ini tidak punya akses ke fitur tersebut. Minta admin menambah akses."}}`
	// clock is the site clock of the HTTP tests: 13.00 WITA on 2 Mar 2020, inside the day shift of 2020-03-02.
	clock = "2020-03-02T05:00:00.000Z"
)

// httpEnv serves the unit routes behind the real access middleware and the site state, like cmd/api.
type httpEnv struct {
	*fixture
	h      http.Handler
	tokens map[string]string // user id to control session token
}

func newHTTP(t *testing.T) *httpEnv {
	t.Helper()
	f := newFixture(t)
	store := authtest.Store(t, f.pool, f.rdb)
	mux := http.NewServeMux()
	api := httpx.NewAPI(mux)
	api.UseMiddleware(sitestate.Middleware(sitestate.NewProvider(f.pool, f.rdb)))
	RegisterRoutes(api, NewHandler(f.svc, store, f.rdb), store)
	e := &httpEnv{fixture: f, h: httpx.Wrap(mux), tokens: map[string]string{}}
	// The access map has the six built-in roles only (a role outside them has no access, like the old ROLES): nokeys is
	// such a role, and four built-in roles are cut down to one or two keys to prove which key a route asks for.
	for _, q := range []string{
		`INSERT INTO test_role (id, name, sort, full_access, home_key) VALUES ('nokeys', 'Tanpa akses', 7, false, 'live')`,
		`DELETE FROM test_role_access WHERE role_id IN ('maintenance', 'safety', 'manager', 'admin')`,
		`INSERT INTO test_role_access (role_id, access_key) VALUES ('maintenance', 'units'), ('safety', 'units'), ('safety', 'fuel'),
		  ('manager', 'live'), ('admin', 'playback')`,
		`INSERT INTO test_account (id, full_name, role, password_hash) VALUES
		  ('dispatcher', 'Rizky', 'dispatcher', 'x'), ('nokeys', 'Tamu', 'nokeys', 'x'), ('onlyunits', 'U', 'maintenance', 'x'),
		  ('unitsfuel', 'UF', 'safety', 'x'), ('onlylive', 'L', 'manager', 'x'), ('onlyplay', 'P', 'admin', 'x')`,
	} {
		f.exec(t, q)
	}
	for _, id := range []string{"dispatcher", "nokeys", "onlyunits", "unitsfuel", "onlylive", "onlyplay"} {
		tok, err := authtest.IssueControl(t.Context(), store, id)
		if err != nil {
			t.Fatal(err)
		}
		e.tokens[id] = tok
	}
	if err := f.rdb.HSet(t.Context(), realtime.KeySimClock, "simTime", clock).Err(); err != nil {
		t.Fatal(err)
	}
	return e
}

// get sends a GET as user ("" is no session); lang "en" sets the language cookie.
func (e *httpEnv) get(t *testing.T, path, user, lang string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
	if user != "" {
		req.Header.Set("Authorization", "Bearer "+e.tokens[user])
	}
	if lang != "" {
		req.Header.Set("Cookie", "fms_lang="+lang)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func expect(t *testing.T, rec *httptest.ResponseRecorder, status int, body string) {
	t.Helper()
	if got := strings.TrimSpace(rec.Body.String()); rec.Code != status || got != body {
		t.Fatalf("got %d %s\nwant %d %s", rec.Code, got, status, body)
	}
}

// valid is the old VALIDATION answer: the text of zod in Indonesian (en: English) behind the fixed lead.
func valid(where, text string) string {
	return `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid` + where + `: ` + text + `."}}`
}

func validEN(where, text string) string {
	return `{"error":{"code":"VALIDATION","message":"The submitted data is not valid` + where + `: ` + text + `."}}`
}

// Every route: no session is 401, a role without the key is 403 even with an invalid query (requireAccess ran before the
// input was read), and a role with the key reaches the handler. A tab needs `units` and the key of the tab.
func TestAccessUnits(t *testing.T) {
	e := newHTTP(t)
	routes := []struct {
		path, bad string
		ok        int
		key       string // key of the route besides `units`; "" for any session
		only      string // a role that has exactly the key of the route ("" when the route needs two keys)
	}{
		{"/api/units/summary", "/api/units/summary", 200, access.KeyUnits, "onlyunits"},
		{"/api/units/export?ids=DT-101", "/api/units/export?ids=x", 200, access.KeyUnits, "onlyunits"},
		{"/api/units/DT-101/performance", "/api/units/x/performance?period=bogus", 200, access.KeyProduction, ""},
		{"/api/units/DT-101/fuel", "/api/units/x/fuel?period=bogus", 200, access.KeyFuel, ""},
		{"/api/units/DT-101/safety", "/api/units/x/safety?period=bogus", 200, access.KeySafety, ""},
		{"/api/units/DT-101/maintenance", "/api/units/x/maintenance?period=bogus", 200, access.KeyMaintenance, ""},
		{"/api/units/DT-101/history", "/api/units/x/history?period=bogus", 200, access.KeyLive, "onlylive"},
		{"/api/units/DT-101/track", "/api/units/x/track?hours=0", 200, access.KeyPlayback, "onlyplay"},
	}
	for _, r := range routes {
		t.Run(r.path, func(t *testing.T) {
			expect(t, e.get(t, r.bad, "", ""), http.StatusUnauthorized, wantUnauthorized)
			expect(t, e.get(t, r.bad, "nokeys", ""), http.StatusForbidden, wantForbidden)
			if got := e.get(t, r.path, "dispatcher", "").Code; got != r.ok {
				t.Errorf("dispatcher got %d, want %d", got, r.ok)
			}
			if r.only != "" {
				if got := e.get(t, r.path, r.only, "").Code; got != r.ok {
					t.Errorf("%s got %d, want %d", r.only, got, r.ok)
				}
			}
		})
	}
	// the tabs ask for two keys: `units` alone is not enough, and neither is the key of the tab alone
	expect(t, e.get(t, "/api/units/DT-101/performance", "onlyunits", ""), http.StatusForbidden, wantForbidden)
	expect(t, e.get(t, "/api/units/DT-101/fuel", "onlyunits", ""), http.StatusForbidden, wantForbidden)
	if got := e.get(t, "/api/units/DT-101/fuel", "unitsfuel", "").Code; got != http.StatusOK {
		t.Errorf("units and fuel on the fuel tab: %d", got)
	}
	expect(t, e.get(t, "/api/units/DT-101/performance", "unitsfuel", ""), http.StatusForbidden, wantForbidden)
	// the track takes `playback` or `live`; the history only `live`
	expect(t, e.get(t, "/api/units/DT-101/history", "onlyplay", ""), http.StatusForbidden, wantForbidden)
	// the list and the stats of one unit need a session only, even for a role without keys
	expect(t, e.get(t, "/api/units", "", ""), http.StatusUnauthorized, wantUnauthorized)
	expect(t, e.get(t, "/api/units/DT-101", "", ""), http.StatusUnauthorized, wantUnauthorized)
	for _, p := range []string{"/api/units", "/api/units/DT-101"} {
		if got := e.get(t, p, "nokeys", "").Code; got != http.StatusOK {
			t.Errorf("%s as a role without keys: %d", p, got)
		}
	}
}

func TestUnitNotFound(t *testing.T) {
	e := newHTTP(t)
	for _, p := range []string{
		"/api/units/DT-999", "/api/units/DT-999/performance", "/api/units/DT-999/fuel", "/api/units/DT-999/safety",
		"/api/units/DT-999/maintenance", "/api/units/DT-999/history",
	} {
		expect(t, e.get(t, p, "dispatcher", ""), http.StatusNotFound,
			`{"error":{"code":"NOT_FOUND","message":"Unit DT-999 tidak ditemukan. Muat ulang halaman lalu coba lagi."}}`)
		expect(t, e.get(t, p, "dispatcher", "en"), http.StatusNotFound,
			`{"error":{"code":"NOT_FOUND","message":"Unit DT-999 not found. Reload the page, then try again."}}`)
	}
	// the track has no existence check: an unknown unit has no points
	rec := e.get(t, "/api/units/XX-99/track", "dispatcher", "")
	if rec.Code != http.StatusOK || !strings.HasSuffix(strings.TrimSpace(rec.Body.String()), `"points":[],"events":[],"activity":[]}}`) {
		t.Errorf("track of an unknown unit: %d %s", rec.Code, rec.Body)
	}
}

// The zod texts of the inputs in the order the old controllers parsed them: the unit, then the rest. The expected texts
// are what zod 4 (id and en) says for the same input.
func TestInputs(t *testing.T) {
	e := newHTTP(t)
	ids101 := strings.TrimSuffix(strings.Repeat("DT-101,", 101), ",")
	for _, c := range []struct{ path, want string }{
		{"/api/units/dt-101", valid("", "Kode unit tidak valid")},
		{"/api/units/dt-101/fuel?period=bogus", valid("", "Kode unit tidak valid")},
		{"/api/units/DT-101/fuel?period=bogus", valid("", "Input tidak valid")},
		{"/api/units/DT-101/fuel?period=", valid("", "Input tidak valid")},
		{"/api/units/dt-101/history?period=bogus", valid("", "Kode unit tidak valid")},
		{"/api/units/DT-101/history?period=bogus", valid("", "Input tidak valid")},
		{"/api/units/DT-101/history?period=custom&fromAt=2020-03-01T00:00:00Z", valid(" (toAt)", "Waktu akhir harus setelah waktu awal, maksimal 92 hari")},
		{"/api/units/DT-101/track?period=7d", valid(" (period)", `Pilihan tidak valid: diharapkan salah satu dari \"shift\"|\"today\"|\"custom\"`)},
		{"/api/units/DT-101/track?period=custom", valid(" (toAt)", "Rentang playback harus diisi, akhir setelah awal, maksimal 24 jam")},
		{"/api/units/DT-101/track?hours=", valid(" (hours)", "Terlalu kecil: diharapkan number menjadi >=0.25")},
		{"/api/units/DT-101/track?hours=0.2", valid(" (hours)", "Terlalu kecil: diharapkan number menjadi >=0.25")},
		{"/api/units/DT-101/track?hours=24.1", valid(" (hours)", "Terlalu besar: diharapkan number menjadi <=24")},
		{"/api/units/DT-101/track?hours=abc", valid(" (hours)", "Input tidak valid: diharapkan number, diterima NaN")},
		{"/api/units/DT-101/track?hours=-Infinity", valid(" (hours)", "Input tidak valid: diharapkan number, diterima number")},
		{"/api/units/dt-101/track?hours=abc", valid("", "Kode unit tidak valid")},
		{"/api/units/export?ids=", valid(" (0)", "Kode unit tidak valid")},
		{"/api/units/export", valid(" (0)", "Kode unit tidak valid")},
		{"/api/units/export?ids=dt-1", valid(" (0)", "Kode unit tidak valid")},
		{"/api/units/export?ids=DT-101,x", valid(" (1)", "Kode unit tidak valid")},
		{"/api/units/export?ids=DT-101,", valid(" (1)", "Kode unit tidak valid")},
		{"/api/units/export?ids=" + ids101, valid("", "Terlalu besar: diharapkan array memiliki <=100 item")},
		{"/api/units/export?ids=x," + ids101, valid(" (0)", "Kode unit tidak valid")},
	} {
		expect(t, e.get(t, c.path, "dispatcher", ""), http.StatusBadRequest, c.want)
	}
	for _, c := range []struct{ path, want string }{
		{"/api/units/dt-101", validEN("", "Invalid unit code")},
		{"/api/units/DT-101/fuel?period=bogus", validEN("", "Invalid input")},
		{"/api/units/DT-101/track?period=custom", validEN(" (toAt)", "Playback range is required, end after start, at most 24 hours")},
		{"/api/units/DT-101/track?hours=24.1", validEN(" (hours)", "Too big: expected number to be <=24")},
		{"/api/units/export?ids=" + ids101, validEN("", "Too big: expected array to have <=100 items")},
		{"/api/units/export?ids=DT-101,x", validEN(" (1)", "Invalid unit code")},
	} {
		expect(t, e.get(t, c.path, "dispatcher", "en"), http.StatusBadRequest, c.want)
	}
	// the values that look odd but are numbers for JS Number: padded, hex, an exponent, a leading dot
	for _, p := range []string{
		"/api/units/DT-101/track?hours=.5", "/api/units/DT-101/track?hours=%202%20", "/api/units/DT-101/track?hours=0x5", "/api/units/DT-101/track?hours=1e1",
		// the last value of a repeated key counts, but the first period of a unit page
		"/api/units/DT-101/track?hours=99&hours=5", "/api/units/DT-101/fuel?period=7d&period=bogus",
		// the history had days and offset once: they are not read now
		"/api/units/DT-101/history?days=0&offset=abc",
	} {
		if got := e.get(t, p, "dispatcher", "").Code; got != http.StatusOK {
			t.Errorf("%s: %d", p, got)
		}
	}
}

// A tab without `period` is the running shift; yesterday is the whole production day before it.
func TestTabPeriods(t *testing.T) {
	e := newHTTP(t)
	for path, want := range map[string]string{
		"/api/units/DT-101/fuel":                         `"period":{"key":"shift","label":"Shift Siang, 2 Mar 2020","from":"2020-03-01T22:00:00.000Z","to":"2020-03-02T05:00:00.000Z"}`,
		"/api/units/DT-101/maintenance?period=yesterday": `"period":{"key":"yesterday","label":"Kemarin, 1 Mar 2020","from":"2020-02-29T22:00:00.000Z","to":"2020-03-01T22:00:00.000Z"}`,
		"/api/units/DT-101/safety?period=7d":             `"period":{"key":"7d","label":"7 hari terakhir","from":"2020-02-24T22:00:00.000Z","to":"2020-03-02T05:00:00.000Z"}`,
		"/api/units/DT-101/performance?period=30d":       `"period":{"key":"30d","label":"30 hari terakhir","from":"2020-02-01T22:00:00.000Z","to":"2020-03-02T05:00:00.000Z"}`,
		"/api/units/DT-101/fuel?period=mtd":              `"period":{"key":"mtd","label":"Bulan ini (MTD)","from":"2020-02-29T22:00:00.000Z","to":"2020-03-02T05:00:00.000Z"}`,
		"/api/units/DT-101/safety?period=custom&fromAt=2020-03-01T01:00:00Z&toAt=2020-03-01T03:30:00Z": `"period":{"key":"custom","label":"1 Mar 2020 09.00 sampai 1 Mar 2020 11.30","from":"2020-03-01T01:00:00.000Z","to":"2020-03-01T03:30:00.000Z"}`,
		// the history follows the same period: a night shift touches two calendar days, begin and end cut the day
		"/api/units/DT-101/history": `"from":"2020-03-01T22:00:00.000Z","to":"2020-03-02T05:00:00.000Z","days":[{"date":"2020-03-02","start":"2020-03-01T16:00:00.000Z","begin":"2020-03-01T22:00:00.000Z","end":"2020-03-02T05:00:00.000Z",`,
		"/api/units/DT-101/history?period=custom&fromAt=2020-03-01T10:00:00Z&toAt=2020-03-01T18:00:00Z": `"days":[{"date":"2020-03-01","start":"2020-02-29T16:00:00.000Z","begin":"2020-03-01T10:00:00.000Z","end":"2020-03-01T16:00:00.000Z","ritase":0,"segments":[]},` +
			`{"date":"2020-03-02","start":"2020-03-01T16:00:00.000Z","begin":"2020-03-01T16:00:00.000Z","end":"2020-03-01T18:00:00.000Z","ritase":0,"segments":[]}]`,
	} {
		if got := e.get(t, path, "dispatcher", "").Body.String(); !strings.Contains(got, want) {
			t.Errorf("%s: %s\nwant it to contain %s", path, got, want)
		}
	}
}

func TestListAndStatsShape(t *testing.T) {
	e := newHTTP(t)
	expect(t, e.get(t, "/api/units", "dispatcher", ""), http.StatusOK, `{"data":[`+
		`{"id":"DT-101","cls":"dump_truck","modelId":"M-DT","brand":"Komatsu","model":"HD785","icon":"truck","year":2020,"role":null,"fleetId":"F1","hasTablet":true,"hasDashcam":true,"payloadSource":"plm","ratedPayloadT":91,"crewAId":"OPR-1001","crewAName":"Agus","crewBId":"OPR-1002","crewBName":"Budi"},`+
		`{"id":"DT-102","cls":"dump_truck","modelId":"M-DT","brand":"Komatsu","model":"HD785","icon":"truck","year":null,"role":null,"fleetId":null,"hasTablet":false,"hasDashcam":false,"payloadSource":"plm","ratedPayloadT":91,"crewAId":null,"crewAName":null,"crewBId":null,"crewBName":null},`+
		`{"id":"EX-01","cls":"excavator","modelId":"M-EX","brand":"Komatsu","model":"PC1250","icon":"excavator","year":null,"role":null,"fleetId":null,"hasTablet":false,"hasDashcam":false,"payloadSource":null,"ratedPayloadT":null,"crewAId":null,"crewAName":null,"crewBId":null,"crewBName":null},`+
		`{"id":"LV-01","cls":"light_vehicle","modelId":"M-LV","brand":"Toyota","model":"Hilux","icon":"car","year":null,"role":null,"fleetId":null,"hasTablet":false,"hasDashcam":false,"payloadSource":null,"ratedPayloadT":null,"crewAId":null,"crewAName":null,"crewBId":null,"crewBName":null}]}`)
	// an inactive unit is not listed
	e.exec(t, `UPDATE unit SET is_active = false WHERE id = 'LV-01'`)
	if got := e.get(t, "/api/units", "dispatcher", "").Body.String(); strings.Contains(got, "LV-01") {
		t.Errorf("inactive unit listed: %s", got)
	}

	e.cycle(t, "2020-03-02T01:00:00Z", 20, "valid")
	expect(t, e.get(t, "/api/units/DT-101", "dispatcher", ""), http.StatusOK,
		`{"data":{"shiftDate":"2020-03-02","shiftCode":"DS","ritase":0,"volume":0,"avgCycleS":null,"avgQueueS":null,"fuelUsedL":0,"overspeed":0,"hmLast":100,"hmBreakdown":null,"hmBreakdownAt":null,"hmBreakdownEngineSeconds":null,"loginAt":null,"expectedOperatorId":null,"live":null}}`)

	// the operator picked in the control room and the live data of the worker
	for k, v := range map[string]string{
		realtime.KeyTabletExpected("DT-101"): "OPR-1002",
		realtime.KeyLiveUnit("DT-101"):       `{"id":"DT-101","st":"operating","fuelLph":51.5,"hm":101,"ts":"2020-03-02T04:59:58.000Z"}`,
		realtime.KeyLiveUnit("DT-102"):       `{"id":"DT-102","st":"operating","fuelLph":null,"ts":"2020-03-02T04:59:59.000Z"}`,
	} {
		if err := e.rdb.Set(t.Context(), k, v, 0).Err(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { e.rdb.Del(context.WithoutCancel(t.Context()), k) })
	}
	if got := e.get(t, "/api/units/DT-101", "dispatcher", "").Body.String(); !strings.Contains(got, `"expectedOperatorId":"OPR-1002","live":{"fuelLph":51.5,"ts":"2020-03-02T04:59:58.000Z"}}}`) {
		t.Errorf("DT-101 = %s", got)
	}
	if got := e.get(t, "/api/units/DT-102", "dispatcher", "").Body.String(); !strings.Contains(got, `"expectedOperatorId":null,"live":{"fuelLph":null,"ts":"2020-03-02T04:59:59.000Z"}}}`) {
		t.Errorf("DT-102 = %s", got)
	}
}

// The summary of a role without the production and fuel keys has the volume, the unit and the liters null.
func TestSummaryByKeys(t *testing.T) {
	e := newHTTP(t)
	e.cycle(t, "2020-03-02T01:00:00Z", 100, "valid")
	e.fuelHour(t, "2020-03-02T01:00:00Z", 50, 0)
	body := func(user string) string { return e.get(t, "/api/units/summary", user, "").Body.String() }
	head := `{"data":{"period":{"label":"Shift Siang, 2 Mar 2020","from":"2020-03-01T22:00:00.000Z","to":"2020-03-02T05:00:00.000Z"},"rows":[`
	if got := body("dispatcher"); !strings.HasPrefix(got, head) ||
		!strings.Contains(got, `{"unitId":"DT-101","volume":100,"materialUnit":"BCM","fuelUsedL":50,"hmLast":100}`) ||
		!strings.Contains(got, `{"unitId":"EX-01","volume":0,"materialUnit":null,"fuelUsedL":0,"hmLast":5000}`) {
		t.Errorf("dispatcher summary: %s", got)
	}
	if got := body("onlyunits"); !strings.Contains(got, `{"unitId":"DT-101","volume":null,"materialUnit":null,"fuelUsedL":null,"hmLast":100}`) {
		t.Errorf("summary without keys: %s", got)
	}
	if got := body("unitsfuel"); !strings.Contains(got, `{"unitId":"DT-101","volume":null,"materialUnit":null,"fuelUsedL":50,"hmLast":100}`) {
		t.Errorf("summary with the fuel key only: %s", got)
	}
}

func openXLSX(t *testing.T, rec *httptest.ResponseRecorder, sheets string) *excelize.File {
	t.Helper()
	f, err := excelize.OpenReader(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("%d %s: %v", rec.Code, rec.Body, err)
	}
	t.Cleanup(func() { _ = f.Close() })
	if got := strings.Join(f.GetSheetList(), "|"); got != sheets {
		t.Fatalf("sheets %s, want %s", got, sheets)
	}
	return f
}

func checkCells(t *testing.T, f *excelize.File, sheet string, want map[string]string) {
	t.Helper()
	for ref, w := range want {
		got, err := f.GetCellValue(sheet, ref, excelize.Options{RawCellValue: true})
		if err != nil {
			t.Fatal(err)
		}
		if got != w {
			t.Errorf("%s!%s = %q, want %q", sheet, ref, got, w)
		}
	}
}

// Ported from units-export.test.ts through the route: the order follows ids (an unknown id is skipped), the cells of a
// truck and a loader, the columns lost without a key, the headers of the response and the English file.
func TestExportXLSX(t *testing.T) {
	e := newHTTP(t)
	e.cycle(t, "2020-03-02T01:00:00Z", 100, "valid")
	e.fuelHour(t, "2020-03-02T01:00:00Z", 50, 0)
	live := `[{"id":"DT-101","st":"standby","rs":"S06","operatorId":"OPR-1001","loggedIn":true,"rit":4,"hm":1201.5},
	  {"id":"EX-01","st":"operating","rs":null,"operatorId":"OPR-9","loggedIn":false,"rit":9,"hm":null}]`
	if err := e.rdb.Set(t.Context(), realtime.KeyLiveSnapshot, live, 0).Err(); err != nil {
		t.Fatal(err)
	}
	rec := e.get(t, "/api/units/export?ids=EX-01,XX-99,DT-101", "dispatcher", "")
	for k, want := range map[string]string{
		"Content-Type":        xlsx.ContentType,
		"Content-Disposition": `attachment; filename="unit-2020-03-02-DS.xlsx"`,
		"Cache-Control":       "no-store",
	} {
		if got := rec.Header().Get(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	f := openXLSX(t, rec, "Unit")
	checkCells(t, f, "Unit", map[string]string{
		"A1": "Daftar unit: Unit", "A2": "Site Bukit Arang, periode Shift Siang, 2 Mar 2020",
		"A4": "Unit", "B4": "Model", "C4": "Status", "D4": "Alasan", "E4": "Operator", "F4": "Fleet", "G4": "Rit", "H4": "Produksi", "I4": "Satuan", "J4": "HM", "K4": "Fuel shift (L)",
		// EX-01 first (the order of ids), XX-99 skipped: a loader has no ritase, no production, no operator logged in, no reason
		"A5": "EX-01", "B5": "Komatsu PC1250", "C5": "Operasi", "D5": "", "E5": "", "F5": "", "G5": "", "H5": "0", "I5": "", "J5": "5000", "K5": "0",
		"A6": "DT-101", "B6": "Komatsu HD785", "C6": "Standby", "D6": "S06 Menunggu perintah", "E6": "Agus", "F6": "F1", "G6": "4", "H6": "100", "I6": "BCM", "J6": "1201.5", "K6": "50",
		"A7": "",
	})

	// a role with the unit key only: Produksi, Satuan and Fuel are not in the file
	f = openXLSX(t, e.get(t, "/api/units/export?ids=DT-101", "onlyunits", ""), "Unit")
	checkCells(t, f, "Unit", map[string]string{"G4": "Rit", "H4": "HM", "I4": "", "J4": "", "H5": "1201.5", "I5": ""})

	// English: sheet name, headers, status and reason follow the language, the file name does not
	rec = e.get(t, "/api/units/export?ids=DT-101", "dispatcher", "en")
	f = openXLSX(t, rec, "Unit")
	checkCells(t, f, "Unit", map[string]string{"A1": "Unit list: Unit", "D4": "Reason", "G4": "Trips", "K4": "Shift fuel (L)", "C5": "Standby"})
	if got := rec.Header().Get("Content-Disposition"); got != `attachment; filename="unit-2020-03-02-DS.xlsx"` {
		t.Errorf("EN disposition %q", got)
	}
	// without a live snapshot every unit is offline, nobody is logged in and the hour meter comes from the shift summary
	if err := e.rdb.Del(t.Context(), realtime.KeyLiveSnapshot).Err(); err != nil {
		t.Fatal(err)
	}
	f = openXLSX(t, e.get(t, "/api/units/export?ids=DT-101", "dispatcher", ""), "Unit")
	checkCells(t, f, "Unit", map[string]string{"C5": "Offline", "D5": "", "E5": "", "G5": "", "J5": "100"})
}

func TestExportColumns(t *testing.T) {
	keys := func(can Access) string {
		var out []string
		for _, c := range exportColumns(t.Context(), can) {
			out = append(out, c.Key)
		}
		return strings.Join(out, ",")
	}
	if got, want := keys(Access{}), "unit,model,status,reason,operator,fleet,rit,hm"; got != want {
		t.Errorf("columns without keys = %s, want %s", got, want)
	}
	if got := keys(Access{Production: true, Fuel: true}); !strings.Contains(got, "fuelUsedL") || !strings.Contains(got, "volume,materialUnit,hm") {
		t.Errorf("columns with keys = %s", got)
	}
}

func TestTrackJSON(t *testing.T) {
	e := newHTTP(t)
	pt := func(ts string, hdg any, speed float64) {
		e.exec(t, `INSERT INTO telemetry (unit_id, ts, geom, speed_kmh, heading_deg) VALUES ('DT-101', $1, ST_SetSRID(ST_MakePoint(117.5001, 0.5001), 4326), $2, $3)`, at(ts), speed, hdg)
	}
	pt("2020-03-02T04:10:00Z", 90, 12.3)
	pt("2020-03-02T04:10:05Z", nil, 0)
	pt("2020-03-02T03:00:00Z", 10, 5) // before the window of the last hour
	e.exec(t, `INSERT INTO overspeed_event (unit_id, started_at, max_speed_kmh, speed_limit_kmh, severity, geom)
	  VALUES ('DT-101', '2020-03-02T04:20:00Z', 45.4, 40, 'minor', ST_SetSRID(ST_MakePoint(117.5, 0.5), 4326))`)
	e.exec(t, `INSERT INTO breakdown (unit_id, category_code, source, status, reported_at) VALUES ('DT-101', 'B01', 'dispatcher', 'reported', '2020-03-02T04:30:00Z')`)
	e.exec(t, `INSERT INTO cycle (unit_id, material_code, shift_date, shift_code, load_end_at, dump_end_at, payload, status)
	  VALUES ('DT-101', 'OB', '2020-03-02', 'DS', '2020-03-02T04:35:00Z', '2020-03-02T04:40:00Z', 20, 'valid'), ('DT-101', 'OB', '2020-03-02', 'DS', '2020-03-02T04:36:00Z', '2020-03-02T04:41:00Z', 20, 'suspect')`)
	e.exec(t, `INSERT INTO unit_state_log (unit_id, status, activity, started_at, ended_at, shift_date, shift_code)
	  VALUES ('DT-101', 'operating', 'loading', '2020-03-02T03:30:00Z', '2020-03-02T04:30:00Z', '2020-03-02', 'DS')`)
	e.exec(t, `INSERT INTO unit_state_log (unit_id, status, reason_code, started_at, shift_date, shift_code)
	  VALUES ('DT-101', 'standby', 'S06', '2020-03-02T04:30:00Z', '2020-03-02', 'DS')`)
	ms := func(s string) int64 { return at(s).UnixMilli() }
	want := fmt.Sprintf(`{"data":{"unitId":"DT-101","from":"2020-03-02T04:00:00.000Z","to":"2020-03-02T05:00:00.000Z",`+
		`"points":[{"t":%d,"lon":117.5001,"lat":0.5001,"spd":12.3,"hdg":90},{"t":%d,"lon":117.5001,"lat":0.5001,"spd":0,"hdg":null}],`+
		`"events":[{"ts":"2020-03-02T04:20:00.000Z","kind":"overspeed","label":"Overspeed 45 km/jam"},{"ts":"2020-03-02T04:30:00.000Z","kind":"breakdown","label":"Breakdown"},{"ts":"2020-03-02T04:40:00.000Z","kind":"cycle","label":"Ritase selesai"}],`+
		`"activity":[{"from":%d,"to":%d,"st":"operating","act":"loading","rs":null,"rsName":null},{"from":%d,"to":%d,"st":"standby","act":null,"rs":"S06","rsName":"Menunggu perintah"}]}}`,
		ms("2020-03-02T04:10:00Z"), ms("2020-03-02T04:10:05Z"), ms("2020-03-02T04:00:00Z"), ms("2020-03-02T04:30:00Z"), ms("2020-03-02T04:30:00Z"), ms("2020-03-02T05:00:00Z"))
	expect(t, e.get(t, "/api/units/DT-101/track?hours=1&period=shift", "dispatcher", ""), http.StatusOK, want)
	// the point at 03:00 is in the last 2 hours, in today (the default) and in the running shift, not in a range after it
	for q, r := range map[string]struct {
		from string
		has  bool
	}{
		"?hours=2":      {"2020-03-02T03:00:00.000Z", true},
		"":              {"2020-03-01T22:00:00.000Z", true},
		"?period=shift": {"2020-03-01T22:00:00.000Z", true},
		"?period=custom&fromAt=2020-03-02T03:30:00Z&toAt=2020-03-02T06:00:00Z": {"2020-03-02T03:30:00.000Z", false},
	} {
		got := e.get(t, "/api/units/DT-101/track"+q, "dispatcher", "").Body.String()
		if !strings.Contains(got, `"from":"`+r.from+`","to":"2020-03-02T05:00:00.000Z"`) || strings.Contains(got, `"hdg":10`) != r.has {
			t.Errorf("track%s: %s", q, got)
		}
	}
}
