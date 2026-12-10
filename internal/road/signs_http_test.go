package road

// The five sign routes through Huma: access before input, the bodies and uploads of the old controller, the exact
// answers. The service is the one of signs_test.go.

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/platform/config"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/sitestate"
)

const (
	signUnauthorized = `{"error":{"code":"UNAUTHORIZED","message":"Sesi berakhir. Silakan masuk lagi."}}`
	signForbidden    = `{"error":{"code":"FORBIDDEN","message":"Akun ini tidak punya akses ke fitur tersebut. Minta admin menambah akses."}}`
	signForbiddenEN  = `{"error":{"code":"FORBIDDEN","message":"This account has no access to that feature. Ask an admin to add access."}}`
	signNotJSON      = `{"error":{"code":"BAD_REQUEST","message":"Body permintaan bukan JSON yang valid."}}`
)

type signWeb struct {
	h          http.Handler
	env        *signEnv
	dispatcher string
	safety     string
}

func newSignWeb(t *testing.T) *signWeb {
	t.Helper()
	e := newSignEnv(t)
	store := auth.NewStore(e.pool, e.rdb, config.Config{})
	mux := http.NewServeMux()
	api := httpx.NewAPI(mux)
	api.UseMiddleware(sitestate.Middleware(sitestate.NewProvider(e.pool, e.rdb)))
	RegisterSignRoutes(api, NewSignHandler(e.svc), store)
	w := &signWeb{h: httpx.Wrap(mux), env: e}
	var err error
	if w.dispatcher, err = store.IssueControl(t.Context(), "dispatcher"); err != nil {
		t.Fatal(err)
	}
	if w.safety, err = store.IssueControl(t.Context(), "safety"); err != nil {
		t.Fatal(err)
	}
	return w
}

// TestSignsHTTP: the flow, the upload over the route limit, the preview and the import over HTTP on one env.
func TestSignsHTTP(t *testing.T) {
	w := newSignWeb(t)
	signGroup[*signWeb]{
		{"SignsHTTPFlow", testSignsHTTPFlow},
		{"DxfOverTheRouteLimit", testDxfOverTheRouteLimit},
		{"DxfPreviewHTTP", testDxfPreviewHTTP},
		{"DxfImportHTTP", testDxfImportHTTP},
	}.run(t, w, w.env.reset)
}

type signReq struct {
	method, path, token, body, lang, contentType string
}

func (w *signWeb) do(t *testing.T, r signReq) (int, string) {
	t.Helper()
	rq := httptest.NewRequestWithContext(t.Context(), r.method, r.path, strings.NewReader(r.body))
	if r.contentType != "" {
		rq.Header.Set("Content-Type", r.contentType)
	} else if r.body != "" {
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

func (w *signWeb) expect(t *testing.T, r signReq, status int, body string) {
	t.Helper()
	if code, got := w.do(t, r); code != status || got != body {
		t.Errorf("%s %s\n got  %d %s\n want %d %s", r.method, r.path, code, got, status, body)
	}
}

// multipartBody builds a form with the given parts: a part with a file name is a file, one without is a plain field.
type formPart struct{ name, filename, data string }

func multipartBody(t *testing.T, parts ...formPart) (contentType, body string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for _, p := range parts {
		h := textproto.MIMEHeader{}
		disp := `form-data; name="` + p.name + `"`
		if p.filename != "" {
			disp += `; filename="` + p.filename + `"`
			h.Set("Content-Type", "application/dxf")
		}
		h.Set("Content-Disposition", disp)
		pw, err := mw.CreatePart(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pw.Write([]byte(p.data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	return mw.FormDataContentType(), buf.String()
}

const (
	pathSigns   = "/api/site/road-signs"
	pathPreview = "/api/site/road-signs/import/preview"
	pathImport  = "/api/site/road-signs/import"
)

// roads.controller.ts: every sign route starts with requireAccess('site_editor'), before the id, the body or the form is
// read. No session is 401, a role without the key is 403, both with an input that would be a 400, and never the 400.
func TestAccessRoadSigns(t *testing.T) {
	w := newSignWeb(t)
	form, body := multipartBody(t, formPart{"epsg", "", "abc"})
	routes := []signReq{
		{method: http.MethodPost, path: pathSigns, body: `{`},
		{method: http.MethodPatch, path: pathSigns + "/RS-0001", body: `{`},
		{method: http.MethodPatch, path: pathSigns + "/nope", body: `{}`},
		{method: http.MethodDelete, path: pathSigns + "/nope"},
		{method: http.MethodDelete, path: pathSigns + "/RS-0001"},
		{method: http.MethodPost, path: pathPreview, body: body, contentType: form},
		{method: http.MethodPost, path: pathPreview},
		{method: http.MethodPost, path: pathImport, body: `{"items":[]}`},
		{method: http.MethodPost, path: pathImport, body: `x`},
	}
	for _, r := range routes {
		w.expect(t, r, http.StatusUnauthorized, signUnauthorized)
		r.token = "not-a-session"
		w.expect(t, r, http.StatusUnauthorized, signUnauthorized)
		r.token = w.safety
		w.expect(t, r, http.StatusForbidden, signForbidden)
		r.lang = "en"
		w.expect(t, r, http.StatusForbidden, signForbiddenEN)
	}
	if n := w.env.count(t, `SELECT count(*)::int FROM road_point`); n != 0 {
		t.Errorf("%d points written by refused requests", n)
	}
	w.env.lines(t)
}

// The create, change and delete of a sign over HTTP: status, body, key order and the Indonesian and English errors.
func testSignsHTTPFlow(t *testing.T, w *signWeb) {
	e := w.env
	lon, lat := e.along(t, segE03, 0.5, 5)
	body := `{"lon":` + fmtFloat(lon) + `,"lat":` + fmtFloat(lat) + `,"signType":"speed_limit","speedLimitKmh":30,"label":" Batas "}`
	code, got := w.do(t, signReq{method: http.MethodPost, path: pathSigns, token: w.dispatcher, body: body})
	if !regexp.MustCompile(`^\{"data":\{"id":"RS-0001","segmentId":"E03","offsetM":\d+(\.\d)?\}\}$`).MatchString(got) || code != http.StatusCreated {
		t.Fatalf("create: %d %s", code, got)
	}
	var label string
	if err := e.pool.QueryRow(t.Context(), `SELECT label FROM road_point WHERE id = 'RS-0001'`).Scan(&label); err != nil || label != "Batas" {
		t.Errorf("label %q err %v, want the trimmed text", label, err)
	}
	e.lines(t, signAnnounced(`["E03"]`)...)
	patch := func(path, body, lang string) (int, string) {
		return w.do(t, signReq{method: http.MethodPatch, path: path, token: w.dispatcher, body: body, lang: lang})
	}
	w.expect(t, signReq{method: http.MethodPatch, path: pathSigns + "/RS-0001", token: w.dispatcher, body: `{"speedLimitKmh":40,"direction":"forward"}`},
		http.StatusOK, `{"data":{"id":"RS-0001"}}`)
	for _, c := range []struct {
		path, body, lang string
		status           int
		want             string
	}{
		{pathSigns + "/RS-0001", `{}`, "", 400, `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid: Tidak ada yang diubah."}}`},
		{pathSigns + "/RS-0001", `{}`, "en", 400, `{"error":{"code":"VALIDATION","message":"The submitted data is not valid: Nothing was changed."}}`},
		{pathSigns + "/RS-1", `{`, "", 400, `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid: ID rambu tidak valid."}}`},
		{pathSigns + "/RS-0001", `{`, "", 400, signNotJSON},
		{pathSigns + "/RS-0001", `{"speedLimitKmh":4}`, "", 400, `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid (speedLimitKmh): Terlalu kecil: diharapkan number menjadi >=5."}}`},
		{pathSigns + "/RS-0001", `{"speedLimitKmh":null}`, "", 400, `{"error":{"code":"SIGN_LIMIT_REQUIRED","message":"Rambu batas speed butuh angka batas (5 sampai 80 km/jam)."}}`},
		{pathSigns + "/RS-0001", `{"speedLimitKmh":null}`, "en", 400, `{"error":{"code":"SIGN_LIMIT_REQUIRED","message":"A speed limit sign needs a limit (5 to 80 km/h)."}}`},
		{pathSigns + "/RS-0009", `{"isActive":false}`, "", 404, `{"error":{"code":"NOT_FOUND","message":"Rambu tidak ditemukan. Muat ulang halaman lalu coba lagi."}}`},
		{pathSigns + "/RS-0009", `{"isActive":false}`, "en", 404, `{"error":{"code":"NOT_FOUND","message":"Road sign not found. Reload the page, then try again."}}`},
	} {
		if code, got := patch(c.path, c.body, c.lang); code != c.status || got != c.want {
			t.Errorf("PATCH %s %s (%s)\n got  %d %s\n want %d %s", c.path, c.body, c.lang, code, got, c.status, c.want)
		}
	}
	w.expect(t, signReq{method: http.MethodDelete, path: pathSigns + "/RS-0001", token: w.dispatcher}, http.StatusOK, `{"data":{"id":"RS-0001"}}`)
	w.expect(t, signReq{method: http.MethodDelete, path: pathSigns + "/RS-0001", token: w.dispatcher}, http.StatusNotFound,
		`{"error":{"code":"NOT_FOUND","message":"Rambu tidak ditemukan. Muat ulang halaman lalu coba lagi."}}`)
	w.expect(t, signReq{method: http.MethodDelete, path: pathSigns + "/rs-0001", token: w.dispatcher}, http.StatusBadRequest,
		`{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid: ID rambu tidak valid."}}`)
	// create: errors of the body, in the order of the old controller (rule errors after the zod parse)
	for _, c := range []struct{ body, want string }{
		{`{`, signNotJSON},
		{`{"lon":116.85,"lat":-0.62}`, `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid (signType): Pilihan tidak valid: diharapkan salah satu dari \"speed_limit\"|\"uphill\"|\"downhill\"|\"sharp_curve\"|\"intersection\"|\"stop\"|\"equipment_area\"|\"dust\"|\"no_overtaking\"|\"text\"."}}`},
		{`{"lon":117,"lat":-0.62,"signType":"stop"}`, `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid (lon): Terlalu besar: diharapkan number menjadi <=116.89."}}`},
		{`{"lon":116.85,"lat":-0.62,"signType":"speed_limit"}`, `{"error":{"code":"SIGN_LIMIT_REQUIRED","message":"Rambu batas speed butuh angka batas (5 sampai 80 km/jam)."}}`},
		{`{"lon":116.85,"lat":-0.62,"signType":"text"}`, `{"error":{"code":"SIGN_TEXT_REQUIRED","message":"Rambu teks bebas butuh isi teks."}}`},
	} {
		w.expect(t, signReq{method: http.MethodPost, path: pathSigns, token: w.dispatcher, body: c.body}, http.StatusBadRequest, c.want)
	}
	// 116.85, -0.62 is in the box but 200 m or more from the roads of E03; a far point has no road
	w.expect(t, signReq{method: http.MethodPost, path: pathSigns, token: w.dispatcher, body: `{"lon":116.8899,"lat":-0.5901,"signType":"stop"}`},
		http.StatusBadRequest, `{"error":{"code":"SIGN_NO_ROAD","message":"Rambu lebih dari 30 m dari road. Klik lebih dekat ke road."}}`)
}

func fmtFloat(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

// TestDxfBadFiles: every bad upload keeps the old code and text, never a panic, a Huma 413 or a 422.
func TestDxfBadFiles(t *testing.T) {
	w := newSignWeb(t)
	post := func(r signReq) (int, string) {
		r.method, r.path, r.token = http.MethodPost, pathPreview, w.dispatcher
		return w.do(t, r)
	}
	form := func(parts ...formPart) signReq {
		ct, body := multipartBody(t, parts...)
		return signReq{contentType: ct, body: body}
	}
	const (
		pickID  = `{"error":{"code":"BAD_REQUEST","message":"Pilih file DXF dulu."}}`
		pickEN  = `{"error":{"code":"BAD_REQUEST","message":"Choose a DXF file first."}}`
		invalid = `{"error":{"code":"DXF_INVALID","message":"File bukan DXF teks yang bisa dibaca. Simpan ulang dari CAD sebagai DXF ASCII."}}`
		empty   = `{"error":{"code":"DXF_EMPTY","message":"Tidak ada blok rambu (INSERT) atau titik (POINT) di file ini."}}`
		many    = `{"error":{"code":"DXF_TOO_MANY","message":"File berisi lebih dari 500 rambu/titik. Pecah filenya dulu."}}`
		big     = `{"error":{"code":"DXF_TOO_BIG","message":"File lebih dari 5 MB."}}`
		epsgNaN = `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid: Input tidak valid: diharapkan number, diterima NaN."}}`
		epsgBad = `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid: Sistem koordinat tidak didukung."}}`
		epsgInt = `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid: Input tidak valid: diharapkan int, diterima number."}}`
	)
	noEntities, notDxf, tooMany := readDxf(t, "dxf-no-entities.dxf"), readDxf(t, "not-a-dxf.dxf"), readDxf(t, "dxf-too-many.dxf")
	for _, c := range []struct {
		name   string
		r      signReq
		status int
		want   string
	}{
		{"no body", signReq{}, 400, pickID},
		{"json body", signReq{body: `{"file":"x"}`}, 400, pickID},
		{"multipart without a boundary", signReq{body: "x", contentType: "multipart/form-data"}, 400, pickID},
		{"broken multipart", signReq{body: "--b\r\nnot a part", contentType: "multipart/form-data; boundary=b"}, 400, pickID},
		{"another field name", form(formPart{"dxf", "a.dxf", notDxf}), 400, pickID},
		{"file is a plain field", form(formPart{"file", "", notDxf}), 400, pickID},
		{"only epsg", form(formPart{"epsg", "", "32750"}), 400, pickID},
		{"file is not a dxf", form(formPart{"file", "a.dxf", notDxf}), 400, invalid},
		{"empty file", form(formPart{"file", "a.dxf", ""}), 400, invalid},
		{"empty file name", form(formPart{"file", "a.dxf", "   \n\n"}), 400, invalid},
		{"no INSERT or POINT", form(formPart{"file", "a.dxf", noEntities}), 400, empty},
		{"501 candidates", form(formPart{"file", "a.dxf", tooMany}), 400, many},
		{"over 5 MB", form(formPart{"file", "a.dxf", strings.Repeat("x", dxfMaxBytes+1)}), 413, big},
		{"exactly 5 MB is read", form(formPart{"file", "a.dxf", strings.Repeat("x", dxfMaxBytes)}), 400, invalid},
		{"too big before the epsg", form(formPart{"file", "a.dxf", strings.Repeat("x", dxfMaxBytes+1)}, formPart{"epsg", "", "abc"}), 413, big},
		{"file missing before the epsg", form(formPart{"epsg", "", "abc"}), 400, pickID},
		{"epsg before the dxf is read", form(formPart{"file", "a.dxf", notDxf}, formPart{"epsg", "", "abc"}), 400, epsgNaN},
		{"epsg not supported", form(formPart{"file", "a.dxf", notDxf}, formPart{"epsg", "", "32700"}), 400, epsgBad},
		{"epsg empty", form(formPart{"file", "a.dxf", notDxf}, formPart{"epsg", "", ""}), 400, epsgBad},
		{"epsg decimal", form(formPart{"file", "a.dxf", notDxf}, formPart{"epsg", "", "32750.5"}), 400, epsgInt},
		{"epsg is a file", form(formPart{"file", "a.dxf", notDxf}, formPart{"epsg", "e.txt", "32750"}), 400, epsgNaN},
		{"second file field is ignored", form(formPart{"file", "a.dxf", notDxf}, formPart{"file", "b.dxf", noEntities}), 400, invalid},
		{"first epsg wins", form(formPart{"file", "a.dxf", notDxf}, formPart{"epsg", "", "32749"}, formPart{"epsg", "", "abc"}), 400, invalid},
	} {
		if code, got := post(c.r); code != c.status || got != c.want {
			t.Errorf("%s\n got  %d %s\n want %d %s", c.name, code, got, c.status, c.want)
		}
	}
	// English
	r := form(formPart{"epsg", "", "32750"})
	r.lang = "en"
	if code, got := post(r); code != 400 || got != pickEN {
		t.Errorf("en: %d %s", code, got)
	}
	r = form(formPart{"file", "a.dxf", notDxf})
	r.lang = "en"
	if code, got := post(r); code != 400 || !strings.Contains(got, "This is not a readable text DXF file") {
		t.Errorf("en invalid: %d %s", code, got)
	}
	w.env.lines(t)
}

// A body over the 8 MiB route limit is refused by Huma before the handler (the old controller read the file and answered
// DXF_TOO_BIG): the known difference, pinned here so a change of the limit is noticed.
func testDxfOverTheRouteLimit(t *testing.T, w *signWeb) {
	ct, body := multipartBody(t, formPart{"file", "a.dxf", strings.Repeat("x", signUploadMaxBytes)})
	code, got := w.do(t, signReq{method: http.MethodPost, path: pathPreview, token: w.dispatcher, body: body, contentType: ct})
	if code != http.StatusBadRequest || !strings.Contains(got, `"code":"BAD_REQUEST"`) {
		t.Errorf("%d %s", code, got)
	}
}

// The preview over HTTP: the key order of a row (the TS object literal), the 200 status and the default coordinate system.
func testDxfPreviewHTTP(t *testing.T, w *signWeb) {
	sample := readDxf(t, "dxf-near-site.dxf")
	for _, parts := range [][]formPart{
		{{"file", "a.dxf", sample}},
		{{"file", "a.dxf", sample}, {"epsg", "", "32750"}},
		{{"epsg", "", " 32750 "}, {"file", "a.dxf", "\xef\xbb\xbf" + strings.ReplaceAll(sample, "\n", "\r\n")}},
	} {
		ct, body := multipartBody(t, parts...)
		code, got := w.do(t, signReq{method: http.MethodPost, path: pathPreview, token: w.dispatcher, body: body, contentType: ct})
		re := regexp.MustCompile(`^\{"data":\{"rows":\[\{"n":1,"kind":"sign","block":"RAMBU_BATAS_KECEPATAN","signType":"speed_limit","speedLimitKmh":30,"label":null,"text":"30",` +
			`"lon":116\.\d{1,7},"lat":-0\.\d{1,7},"segmentId":"E\d\d","road":"HR-01","distM":\d+(\.\d)?,"status":"ok"\},`)
		if code != http.StatusOK || !re.MatchString(got) || !strings.HasSuffix(got, `],"skipped":1,"outside":false}}`) {
			t.Errorf("preview: %d %.400s ... %.60s", code, got, got[max(0, len(got)-60):])
		}
	}
	// another coordinate system: everything is outside
	ct, body := multipartBody(t, formPart{"file", "a.dxf", sample}, formPart{"epsg", "", "32650"})
	code, got := w.do(t, signReq{method: http.MethodPost, path: pathPreview, token: w.dispatcher, body: body, contentType: ct})
	if code != http.StatusOK || !strings.HasSuffix(got, `"outside":true}}`) {
		t.Errorf("wrong epsg: %d %.100s", code, got)
	}
	w.env.lines(t)
}

// The import over HTTP: the zod errors, 201 with the batch named from the site zone, and the second import of the same rows.
func testDxfImportHTTP(t *testing.T, w *signWeb) {
	w.env.svc.now = func() time.Time { return time.Date(2026, 12, 3, 2, 0, 0, 0, time.UTC) } // 10:00:00 in WITA
	ct, body := multipartBody(t, formPart{"file", "a.dxf", readDxf(t, "dxf-near-site.dxf")})
	_, preview := w.do(t, signReq{method: http.MethodPost, path: pathPreview, token: w.dispatcher, body: body, contentType: ct})
	if !strings.Contains(preview, `"status":"ok"`) {
		t.Fatalf("preview: %.200s", preview)
	}
	for _, c := range []struct{ body, want string }{
		{`x`, signNotJSON},
		{`{}`, `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid (items): Input tidak valid: diharapkan array, diterima undefined."}}`},
		{`{"items":[]}`, `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid (items): Terlalu kecil: diharapkan array memiliki >=1 item."}}`},
		{`{"items":[{"kind":"x"}]}`, `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid (items.0.kind): Pilihan tidak valid: diharapkan salah satu dari \"sign\"|\"sta\"."}}`},
		{`{"items":[{"kind":"sta","lon":116.85,"lat":-0.62}]}`, `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid (items.0.block): Input tidak valid: diharapkan string, diterima undefined."}}`},
		{`{"items":[{"kind":"sta","block":null,"lon":116.85,"lat":-0.62}]}`, `{"error":{"code":"DXF_ROW_INVALID","message":"Baris 1 tidak valid: lebih dari 30 m dari road. Pratinjau ulang lalu simpan."}}`},
	} {
		w.expect(t, signReq{method: http.MethodPost, path: pathImport, token: w.dispatcher, body: c.body}, http.StatusBadRequest, c.want)
	}
	if n := w.env.count(t, `SELECT count(*)::int FROM road_point`); n != 0 {
		t.Errorf("%d points written by refused imports", n)
	}
	rowsBody := importJSON(importItems(w.env.preview(t, "dxf-near-site.dxf", signEpsgSite)))
	want := `{"data":{"batch":"DXF-20261203100000","ids":["RS-0001",`
	code, got := w.do(t, signReq{method: http.MethodPost, path: pathImport, token: w.dispatcher, body: rowsBody})
	if code != http.StatusCreated || !strings.HasPrefix(got, want) || !strings.HasSuffix(got, `"STA-0002"]}}`) {
		t.Fatalf("import: %d %s", code, got)
	}
	if n := w.env.count(t, `SELECT count(*)::int FROM road_point WHERE source = 'dxf'`); n != 12 {
		t.Errorf("%d points, want 12", n)
	}
	// the same rows again: the same ids, nothing new
	code2, again := w.do(t, signReq{method: http.MethodPost, path: pathImport, token: w.dispatcher, body: rowsBody})
	if code2 != http.StatusCreated || again != got {
		t.Errorf("second import: %d %s", code2, again)
	}
}

// importJSON is the body of POST /api/site/road-signs/import for these rows, as the client sends them back.
func importJSON(items []importItem) string {
	var sb strings.Builder
	sb.WriteString(`{"items":[`)
	for i, it := range items {
		if i > 0 {
			sb.WriteString(",")
		}
		sb.WriteString(`{"kind":"` + it.Kind + `","block":`)
		if it.Block == nil {
			sb.WriteString("null")
		} else {
			sb.WriteString(`"` + *it.Block + `"`)
		}
		if it.SignType != nil {
			sb.WriteString(`,"signType":"` + *it.SignType + `"`)
		}
		if it.SpeedLimitKmh != nil {
			sb.WriteString(`,"speedLimitKmh":` + strconv.Itoa(*it.SpeedLimitKmh))
		}
		if it.Label != nil {
			sb.WriteString(`,"label":"` + *it.Label + `"`)
		}
		sb.WriteString(`,"lon":` + fmtFloat(it.Lon) + `,"lat":` + fmtFloat(it.Lat) + `}`)
	}
	sb.WriteString(`]}`)
	return sb.String()
}
