package overlay

// The five overlay routes through Huma: access before input, the two Content-Length guards, the form of the preview,
// the PATCH order (body before id) and the exact answers of the flow.

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/platform/config"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/sitestate"
)

const (
	unauthorized = `{"error":{"code":"UNAUTHORIZED","message":"Sesi berakhir. Silakan masuk lagi."}}`
	forbidden    = `{"error":{"code":"FORBIDDEN","message":"Akun ini tidak punya akses ke fitur tersebut. Minta admin menambah akses."}}`
	tooBigBody   = `{"error":{"code":"DXF_TOO_BIG","message":"File lebih dari 20 MB. Sederhanakan filenya dulu."}}`
	tooBigEN     = `{"error":{"code":"DXF_TOO_BIG","message":"The file is larger than 20 MB. Simplify it first."}}`
	pickFile     = `{"error":{"code":"BAD_REQUEST","message":"Pilih file DXF dulu."}}`
	badID        = `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid: ID overlay tidak valid."}}`
	notJSON      = `{"error":{"code":"BAD_REQUEST","message":"Body permintaan bukan JSON yang valid."}}`

	pathPreview = overlaysPath + "/preview"
)

type web struct {
	h                  http.Handler
	env                *env
	dispatcher, safety string
}

func newWeb(t *testing.T) *web {
	t.Helper()
	e := newEnv(t)
	if _, err := e.svc.pool.Exec(t.Context(), `INSERT INTO test_account (id, full_name, role, password_hash) VALUES
		('dispatcher', 'Rizky', 'dispatcher', 'x'), ('safety', 'Safety', 'safety', 'x')`); err != nil {
		t.Fatal(err)
	}
	store := auth.NewStore(e.svc.pool, e.svc.rdb, config.Config{})
	mux := http.NewServeMux()
	api := httpx.NewAPI(mux)
	api.UseMiddleware(sitestate.Middleware(sitestate.NewProvider(e.svc.pool, e.svc.rdb)))
	RegisterRoutes(api, NewHandler(e.svc), store)
	w := &web{h: httpx.Wrap(mux), env: e}
	var err error
	if w.dispatcher, err = store.IssueControl(t.Context(), "dispatcher"); err != nil {
		t.Fatal(err)
	}
	if w.safety, err = store.IssueControl(t.Context(), "safety"); err != nil {
		t.Fatal(err)
	}
	return w
}

type req struct {
	method, path, token, body, lang, contentType string
	length                                       int64 // a declared Content-Length, 0 for the real one
}

func (w *web) do(t *testing.T, r req) (int, string) {
	t.Helper()
	rq := httptest.NewRequestWithContext(t.Context(), r.method, r.path, strings.NewReader(r.body))
	if r.contentType != "" {
		rq.Header.Set("Content-Type", r.contentType)
	} else if r.body != "" {
		rq.Header.Set("Content-Type", "application/json")
	}
	if r.length > 0 {
		rq.ContentLength = r.length
		rq.Header.Set("Content-Length", strconv.FormatInt(r.length, 10))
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
		t.Errorf("%s %s\n got  %d %.300s\n want %d %s", r.method, r.path, code, got, status, body)
	}
}

type part struct{ name, filename, data string }

func multipartBody(t *testing.T, parts ...part) (contentType, body string) {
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

func (w *web) preview(t *testing.T, lang string, parts ...part) (int, string) {
	t.Helper()
	ct, body := multipartBody(t, parts...)
	return w.do(t, req{method: http.MethodPost, path: pathPreview, token: w.dispatcher, body: body, contentType: ct, lang: lang})
}

func (w *web) count(t *testing.T) int {
	t.Helper()
	var n int
	if err := w.env.svc.pool.QueryRow(t.Context(), `SELECT count(*)::int FROM site_overlay`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// overlay.controller.ts: every route starts with requireAccess('site_editor'), before the guard, the form, the body or
// the id. No session is 401, a role without the key is 403, both with an input that would be a 400 or a 413.
func TestAccessOverlays(t *testing.T) {
	w := newWeb(t)
	ct, form := multipartBody(t, part{"epsg", "", "4326"})
	for _, r := range []req{
		{method: http.MethodGet, path: overlaysPath},
		{method: http.MethodPost, path: overlaysPath, body: `{`},
		{method: http.MethodPost, path: overlaysPath, body: `{}`, length: MaxBytes + 1},
		{method: http.MethodPost, path: pathPreview, body: form, contentType: ct},
		{method: http.MethodPost, path: pathPreview},
		{method: http.MethodPost, path: pathPreview, body: form, contentType: ct, length: MaxBytes + multipartSlack + 1},
		{method: http.MethodPatch, path: overlaysPath + "/nope", body: `{`},
		{method: http.MethodDelete, path: overlaysPath + "/nope"},
		{method: http.MethodDelete, path: overlaysPath + "/OV-0001"},
	} {
		w.expect(t, r, http.StatusUnauthorized, unauthorized)
		r.token = w.safety
		w.expect(t, r, http.StatusForbidden, forbidden)
	}
}

// TestOverlaysHTTP: the guards, the form and the flow on one env.
func TestOverlaysHTTP(t *testing.T) {
	w := newWeb(t)
	for _, c := range []struct {
		name string
		fn   func(*testing.T, *web)
	}{
		{"LengthGuards", testLengthGuards},
		{"PreviewForm", testPreviewForm},
		{"Flow", testFlow},
		{"CreateTooMany", testCreateTooMany},
	} {
		t.Run(c.name, func(t *testing.T) {
			w.env.reset(t)
			c.fn(t, w)
		})
	}
}

// checkLength: a declared length over the limit is 413 before the body is read (the body here is tiny); at the limit
// the body is read and answered on its own.
func testLengthGuards(t *testing.T, w *web) {
	ct, form := multipartBody(t, part{"epsg", "", "32750"})
	for _, c := range []struct {
		r      req
		status int
		want   string
	}{
		{req{method: http.MethodPost, path: pathPreview, body: form, contentType: ct, length: MaxBytes + multipartSlack + 1}, 413, tooBigBody},
		{req{method: http.MethodPost, path: pathPreview, body: form, contentType: ct, length: MaxBytes + multipartSlack + 1, lang: "en"}, 413, tooBigEN},
		{req{method: http.MethodPost, path: overlaysPath, body: `{}`, length: MaxBytes + 1}, 413, tooBigBody},
	} {
		c.r.token = w.dispatcher
		w.expect(t, c.r, c.status, c.want)
	}
	// a file part over 20 MB under the multipart limit: the second guard, before the epsg
	big := strings.Repeat("x", MaxBytes+1)
	if code, got := w.preview(t, "", part{"file", "a.dxf", big}, part{"epsg", "", "4326"}); code != 413 || got != tooBigBody {
		t.Errorf("big file: %d %s", code, got)
	}
}

func testPreviewForm(t *testing.T, w *web) {
	post := func(r req) (int, string) {
		r.method, r.path, r.token = http.MethodPost, pathPreview, w.dispatcher
		return w.do(t, r)
	}
	for _, r := range []req{{}, {body: `{"file":"x"}`}, {body: "x", contentType: "multipart/form-data"}} {
		if code, got := post(r); code != 400 || got != pickFile {
			t.Errorf("%q: %d %s", r.body, code, got)
		}
	}
	for _, c := range []struct {
		parts  []part
		status int
		want   string
	}{
		{[]part{{"epsg", "", "32750"}}, 400, pickFile},
		{[]part{{"file", "", "x"}}, 400, pickFile},
		{[]part{{"file", "a.dxf", "x"}, {"epsg", "", "4326"}}, 400, `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid: Sistem koordinat tidak didukung."}}`},
		{[]part{{"file", "a.dxf", "x"}}, 400, `{"error":{"code":"DXF_INVALID","message":"File bukan DXF teks yang bisa dibaca. Simpan ulang dari CAD sebagai DXF ASCII."}}`},
	} {
		if code, got := w.preview(t, "", c.parts...); code != c.status || got != c.want {
			t.Errorf("%v\n got  %d %s\n want %d %s", c.parts, code, got, c.status, c.want)
		}
	}
	// 50N: the zone that fits rides in the error body
	code, got := w.preview(t, "", part{"file", "design-sample.dxf", sample(t)}, part{"epsg", "", "32650"})
	if code != 400 || got != `{"error":{"suggestedEpsg":32750,"code":"OUT_OF_REGION","message":"Koordinat di luar Indonesia. Cek zona UTM (mis. 52S) lalu pratinjau lagi."}}` {
		t.Errorf("50N: %d %s", code, got)
	}
}

func testFlow(t *testing.T, w *web) {
	// preview with a BOM and CRLF: 200, the key order of OverlayPreview
	text := "\xef\xbb\xbf" + strings.ReplaceAll(sample(t), "\n", "\r\n")
	code, got := w.preview(t, "", part{"epsg", "", "32750"}, part{"file", "design-sample.dxf", text})
	head := regexp.MustCompile(`^\{"data":\{"name":"design-sample","epsg":32750,"lineCount":6,"pointCount":5,"elevMin":260,"elevMax":305\.2,` +
		`"bounds":\[116\.\d+,-0\.\d+,116\.\d+,-0\.\d+\],"layers":\[[^\]]*"BENCH_300"[^\]]*\],"outsideSite":false,"suggestedEpsg":null,` +
		`"data":\{"type":"FeatureCollection","features":\[\{"type":"Feature","properties":\{"elev":300\},"geometry":\{"type":"LineString","coordinates":\[\[116\.`)
	if code != 200 || !head.MatchString(got) {
		t.Fatalf("preview: %d %.500s", code, got)
	}
	data := got[strings.Index(got, `"data":{"type"`)+len(`"data":`) : len(got)-2]
	if n := w.count(t); n != 0 {
		t.Errorf("preview wrote %d rows", n)
	}
	// save: 201 with the row in the order of COLS
	body := `{"name":"Desain pit","epsg":32750,"fileName":"design-sample.dxf","data":` + data + `}`
	code, got = w.do(t, req{method: http.MethodPost, path: overlaysPath, token: w.dispatcher, body: body})
	row := regexp.MustCompile(`^\{"data":\{"id":"(OV-\d{4,})","name":"Desain pit","sourceName":"design-sample.dxf","epsg":32750,"lineCount":6,"pointCount":5,` +
		`"elevMin":260,"elevMax":305\.2,"bounds":\[116\.\d+,-0\.\d+,116\.\d+,-0\.\d+\],"isVisible":true,"createdBy":"[^"]+","createdAt":"\d{4}-\d\d-\d\dT[\d:.]+Z"\}\}$`)
	m := row.FindStringSubmatch(got)
	if code != 201 || m == nil {
		t.Fatalf("create: %d %.500s", code, got)
	}
	id := m[1]
	code, got = w.do(t, req{method: http.MethodGet, path: overlaysPath, token: w.dispatcher})
	if code != 200 || !strings.HasPrefix(got, `{"data":[{"id":"`+id+`","name":"Desain pit",`) || strings.Contains(got, "features") {
		t.Errorf("list: %d %.300s", code, got)
	}
	patch := func(path, body string) req {
		return req{method: http.MethodPatch, path: path, token: w.dispatcher, body: body}
	}
	w.expect(t, patch(overlaysPath+"/"+id, `{"isVisible":false}`), 200, `{"data":{"id":"`+id+`"}}`)
	shown, err := w.env.svc.Visible(t.Context())
	if err != nil || len(shown) != 0 {
		t.Errorf("hidden still shown: %d %v", len(shown), err)
	}
	w.expect(t, patch(overlaysPath+"/"+id, `{"isVisible":true}`), 200, `{"data":{"id":"`+id+`"}}`)
	// body before id: a bad body on a bad id answers for the body
	w.expect(t, patch(overlaysPath+"/nope", `{`), 400, notJSON)
	w.expect(t, patch(overlaysPath+"/nope", `{"isVisible":true}`), 400, badID)
	w.expect(t, patch(overlaysPath+"/OV-9999", `{"isVisible":true}`), 404,
		`{"error":{"code":"NOT_FOUND","message":"Overlay desain tidak ditemukan. Muat ulang halaman lalu coba lagi."}}`)
	del := req{method: http.MethodDelete, path: overlaysPath + "/" + id, token: w.dispatcher}
	w.expect(t, del, 200, `{"data":{"id":"`+id+`"}}`)
	w.expect(t, del, 404, `{"error":{"code":"NOT_FOUND","message":"Overlay desain tidak ditemukan. Muat ulang halaman lalu coba lagi."}}`)
	w.expect(t, req{method: http.MethodDelete, path: overlaysPath + "/nope", token: w.dispatcher}, 400, badID)
	if a := w.env.actions(t, id); strings.Join(a, ",") != "overlay.create,overlay.hide,overlay.show,overlay.delete" {
		t.Errorf("audit %v", a)
	}
}

// The data files of parity/cases/site-overlays give the statuses and codes the cases expect.
func TestParityInputs(t *testing.T) {
	w := newWeb(t)
	read := func(name string) string {
		b, err := os.ReadFile("../../parity/cases/data/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	const raw = "multipart/form-data; boundary=parityb"
	for _, c := range []struct {
		r      req
		status int
		code   string
	}{
		{req{body: read("overlay-form-epsg-32750.multipart"), contentType: raw}, 200, `"outsideSite":false,"suggestedEpsg":null`},
		{req{body: read("overlay-form-epsg-32650.multipart"), contentType: raw}, 400, `{"error":{"suggestedEpsg":32750,"code":"OUT_OF_REGION"`},
		{req{body: read("dxf-form-no-file.multipart"), contentType: raw}, 400, `"code":"BAD_REQUEST"`},
		{req{body: read("dxf-form-file-plain.multipart"), contentType: raw}, 400, `"code":"BAD_REQUEST"`},
		{req{body: read("dxf-form-epsg-abc.multipart"), contentType: raw}, 400, `"code":"VALIDATION"`},
		{req{body: read("dxf-form-epsg-32700.multipart"), contentType: raw}, 400, `"code":"VALIDATION"`},
		{req{body: read("dxf-form-epsg-decimal.multipart"), contentType: raw}, 400, `"code":"VALIDATION"`},
	} {
		c.r.method, c.r.path, c.r.token = http.MethodPost, pathPreview, w.dispatcher
		if code, got := w.do(t, c.r); code != c.status || !strings.Contains(got, c.code) {
			t.Errorf("%.40q: %d %.300s", c.r.body, code, got)
		}
	}
	for _, c := range []struct {
		file   string
		status int
		code   string
	}{
		{"overlay-design-sample.dxf", 200, `"outsideSite":true,"suggestedEpsg":32750`},
		{"not-a-dxf.dxf", 400, `"code":"DXF_INVALID"`},
		{"overlay-empty.dxf", 400, `"code":"DXF_EMPTY"`},
		{"dxf-no-entities.dxf", 400, `{"error":{"suggestedEpsg":null,"code":"OUT_OF_REGION"`},
		{"overlay-too-many.dxf", 400, `"code":"DXF_TOO_MANY"`},
	} {
		if code, got := w.preview(t, "", part{"file", c.file, read(c.file)}); code != c.status || !strings.Contains(got, c.code) {
			t.Errorf("%s: %d %.300s", c.file, code, got)
		}
	}
	feat := func(g string) string {
		return `{"name":"Desain","fileName":"a.dxf","data":{"type":"FeatureCollection","features":[{"type":"Feature","properties":{"elev":null},"geometry":` + g + `}]}}`
	}
	for _, c := range []struct{ body, code string }{
		{`{"name":"","fileName":"a.dxf","data":{"type":"FeatureCollection","features":[]}}`, `"code":"VALIDATION"`},
		{`{"name":"Desain","epsg":4326,"fileName":"a.dxf","data":{"type":"FeatureCollection","features":[]}}`, `"code":"VALIDATION"`},
		{feat(`{"type":"Polygon","coordinates":[]}`), `"code":"VALIDATION"`},
		{`{"name":"Desain","fileName":"a.dxf","data":{"type":"FeatureCollection","features":[]}}`, `"code":"DXF_EMPTY"`},
		{feat(`{"type":"Point","coordinates":[10,10]}`), `"code":"OUT_OF_REGION"`},
	} {
		if code, got := w.do(t, req{method: http.MethodPost, path: overlaysPath, token: w.dispatcher, body: c.body}); code != 400 || !strings.Contains(got, c.code) {
			t.Errorf("%s: %d %s", c.body, code, got)
		}
	}
	w.expect(t, req{method: http.MethodPatch, path: overlaysPath + "/OV-0001", token: w.dispatcher, body: `{"isVisible":"ya"}`}, 400,
		`{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid (isVisible): Input tidak valid: diharapkan boolean, diterima string."}}`)
	w.expect(t, req{method: http.MethodDelete, path: overlaysPath + "/ov-0001", token: w.dispatcher}, 400, badID)
	if n := w.count(t); n != 0 {
		t.Errorf("%d rows", n)
	}
}

// 100002 vertices in two lines: each line passes the zod max (100000), the service counts them all and refuses.
func testCreateTooMany(t *testing.T, w *web) {
	line := `{"type":"Feature","properties":{"elev":null},"geometry":{"type":"LineString","coordinates":[` +
		strings.TrimSuffix(strings.Repeat(`[116.85,-0.62],`, 50_001), ",") + `]}}`
	var b strings.Builder
	b.WriteString(`{"name":"x","fileName":"x.dxf","data":{"type":"FeatureCollection","features":[` + line + "," + line + `]}}`)
	code, got := w.do(t, req{method: http.MethodPost, path: overlaysPath, token: w.dispatcher, body: b.String()})
	if code != 400 || !strings.Contains(got, `"code":"DXF_TOO_MANY"`) {
		t.Errorf("%d %.300s", code, got)
	}
	if n := w.count(t); n != 0 {
		t.Errorf("%d rows", n)
	}
}
