package fleet

// The three import routes through the real handler stack with a real Postgres and Redis.

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// form is a multipart body with one part; isFile false makes it a plain text field (no filename).
func form(t *testing.T, field string, file []byte, isFile bool) (contentType, body string) {
	t.Helper()
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	var err error
	if isFile {
		var p interface{ Write([]byte) (int, error) }
		p, err = mw.CreateFormFile(field, "fleet.xlsx")
		if err == nil {
			_, err = p.Write(file)
		}
	} else {
		err = mw.WriteField(field, string(file))
	}
	mustOK(t, err)
	mustOK(t, mw.Close())
	return mw.FormDataContentType(), b.String()
}

// upload posts a body with its own Content-Type.
func (w *web) upload(t *testing.T, token, path, contentType, body string) (int, http.Header, string) {
	t.Helper()
	rq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader(body))
	if contentType != "" {
		rq.Header.Set("Content-Type", contentType)
	}
	if token != "" {
		rq.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	w.h.ServeHTTP(rec, rq)
	return rec.Code, rec.Header(), strings.TrimSpace(rec.Body.String())
}

const previewPath = "/api/fleets/import/preview"

// Old requireAccess ran before the form or the body was read: no session is 401, a role without `dispatch` is 403, even
// with a body that would be a 400.
func TestAccessFleetImport(t *testing.T) {
	w := newWeb(t)
	routes := []req{
		{method: http.MethodGet, path: "/api/fleets/import/template"},
		{method: http.MethodPost, path: previewPath, body: `{`},
		{method: http.MethodPost, path: "/api/fleets/import", body: `{`},
	}
	for _, r := range routes {
		w.expect(t, r, http.StatusUnauthorized, unauthorized)
		r.token = w.safety
		w.expect(t, r, http.StatusForbidden, forbidden)
	}
	// a file over the limit from a role without access is still 403
	ct, body := form(t, "file", bytes.Repeat([]byte("x"), importMaxBytes+1), true)
	if code, _, got := w.upload(t, w.safety, previewPath, ct, body); code != http.StatusForbidden || got != forbidden {
		t.Errorf("big file, safety: %d %s", code, got)
	}
	w.env.lines(t)
}

// Bad uploads answer the old code and text, never a panic, a Huma 413 or a 422.
func TestImportBadFiles(t *testing.T) {
	w := newWeb(t)
	noFile := `{"error":{"code":"BAD_REQUEST","message":"Pilih file Excel dulu."}}`
	fileErr := func(msg string) string { return `{"error":{"code":"FLEET_IMPORT_FILE","message":"` + msg + `"}}` }
	notExcel := fileErr("File bukan Excel (.xlsx) yang valid. Unduh template lalu isi ulang.")
	fx := fixtures(t)
	type tc struct {
		name, ct, body string
		status         int
		want           string
	}
	part := func(name, field string, file []byte, isFile bool, status int, want string) tc {
		ct, body := form(t, field, file, isFile)
		return tc{name, ct, body, status, want}
	}
	cases := []tc{
		{"no body", "", "", 400, noFile},
		{"json body", "application/json", `{"file":"x"}`, 400, noFile},
		{"multipart without boundary", "multipart/form-data", "--x--", 400, noFile},
		{"broken multipart", "multipart/form-data; boundary=b", "--b\r\nContent-Disposition: form-data; name=\"file\"; filename=\"a.xlsx\"\r\n\r\nabc", 400, noFile},
		part("missing field", "upload", fx["fleet-import-ok.xlsx"], true, 400, noFile),
		part("text field", "file", fx["fleet-import-ok.xlsx"], false, 400, noFile),
		part("empty file", "file", nil, true, 400, notExcel),
		part("text file", "file", []byte("Nama fleet,Front loading\n"), true, 400, notExcel),
		part("not a zip", "file", fx["fleet-import-not-zip.xlsx"], true, 400, notExcel),
		part("too big", "file", fx["fleet-import-big.xlsx"], true, 413, `{"error":{"code":"FLEET_IMPORT_TOO_BIG","message":"File lebih dari 2 MB."}}`),
		part("51 rows", "file", fx["fleet-import-51.xlsx"], true, 400, fileErr("Maksimal 50 fleet per file. Pecah jadi beberapa file.")),
		part("headers", "file", fx["fleet-import-headers.xlsx"], true, 400,
			fileErr("Judul kolom tidak cocok dengan template (Nama fleet, Front loading, Material, ...). Unduh template lalu isi ulang.")),
		part("missing column", "file", fx["fleet-import-missing.xlsx"], true, 400, fileErr("Kolom Dumping point tidak ada. Unduh template lalu isi ulang.")),
		part("no rows", "file", fx["fleet-import-empty.xlsx"], true, 400, fileErr("Belum ada baris fleet di sheet Fleet. Isi mulai baris 2.")),
	}
	for _, c := range cases {
		if code, _, got := w.upload(t, w.disp, previewPath, c.ct, c.body); code != c.status || got != c.want {
			t.Errorf("%s: %d %s\n want %d %s", c.name, code, got, c.status, c.want)
		}
	}
	w.env.lines(t)
}

type previewBody struct {
	Data struct {
		Rows []struct {
			N      int      `json:"n"`
			Status string   `json:"status"`
			Errors []string `json:"errors"`
		} `json:"rows"`
		Summary map[string]int `json:"summary"`
	} `json:"data"`
}

func TestFleetImportHTTP(t *testing.T) {
	w := newWeb(t)
	code, h, body := w.do(t, req{method: http.MethodGet, path: "/api/fleets/import/template", token: w.disp})
	if code != 200 || h.Get("Content-Type") != "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet" ||
		h.Get("Content-Disposition") != `attachment; filename="template-import-fleet.xlsx"` || h.Get("Cache-Control") != "no-store" ||
		!strings.HasPrefix(body, "PK") {
		t.Errorf("template %d %v", code, h)
	}
	fx := fixtures(t)
	ct, form1 := form(t, "file", fx["fleet-import-rows.xlsx"], true)
	code, _, body = w.upload(t, w.disp, previewPath, ct, form1)
	var p previewBody
	if err := json.Unmarshal([]byte(body), &p); err != nil || code != 200 {
		t.Fatalf("preview %d %s %v", code, body, err)
	}
	status := []string{}
	for _, r := range p.Data.Rows {
		status = append(status, r.Status)
	}
	ensure(t, slices.Equal(status, []string{"new", "error", "error", "error", "error", "skip", "error"}), "status %v", status)
	ensure(t, p.Data.Summary["new"] == 1 && p.Data.Summary["skip"] == 1 && p.Data.Summary["error"] == 5, "summary %v", p.Data.Summary)
	ensure(t, strings.HasPrefix(body, `{"data":{"rows":[{"n":2,"name":"Fleet Impor A","loadGeofenceId":"GF-LZ-05","materialCode":"COAL",`+
		`"dumpGeofenceId":"GF-DZ-ROM","truckIds":["DT-305","DT-306"],"isActive":true,"dumpName":"`), "row order %.300s", body)
	ensure(t, strings.HasSuffix(body, `],"summary":{"new":1,"skip":1,"error":5}}}`), "summary order %s", body[max(0, len(body)-80):])
	ensure(t, len(p.Data.Rows[2].Errors) == 5 && len(p.Data.Rows[5].Errors) == 0, "errors %v / %v", p.Data.Rows[2].Errors, p.Data.Rows[5].Errors)
	ensure(t, slices.Equal(p.Data.Rows[6].Errors, []string{"Truk 305 tidak dikenal. Pakai kode dari sheet Petunjuk."}), "row 8 %v", p.Data.Rows[6].Errors)
	ensure(t, w.env.count(t, `SELECT count(*)::int FROM fleet`) == 5, "a preview wrote a fleet")
	testImportPost(t, w)
}

func testImportPost(t *testing.T, w *web) {
	t.Helper()
	items := `{"items":[{"name":"Fleet Impor Parity","loadGeofenceId":"GF-LZ-04","materialCode":"OB","dumpGeofenceId":"GF-DZ-T2","truckIds":[],"isActive":false,"n":3},` +
		`{"name":"fleet ex-01","loadGeofenceId":"GF-LZ-01","materialCode":"OB","dumpGeofenceId":"GF-DZ-T1","n":5}]}`
	code, body := w.as(t, http.MethodPost, "/api/fleets/import", items)
	if want := `{"data":{"created":[{"id":"F6","name":"Fleet Impor Parity"}],"existing":["fleet ex-01"],"orders":[],"skipped":[]}}`; code != 201 || body != want {
		t.Errorf("import %d %s", code, body)
	}
	code, body = w.as(t, http.MethodPost, "/api/fleets/import", items)
	if want := `{"data":{"created":[],"existing":["Fleet Impor Parity","fleet ex-01"],"orders":[],"skipped":[]}}`; code != 201 || body != want {
		t.Errorf("import again %d %s", code, body)
	}
	cases := []struct{ body, want string }{
		{"", notJSON},
		{`{"items":[]}`, `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid (items): Tidak ada fleet untuk diimport.."}}`},
		{
			`{"items":[{"name":"Fleet X","loadGeofenceId":"GF-LZ-04","materialCode":"OB","dumpGeofenceId":"GF-DZ-T2","n":0}]}`,
			`{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid (items.0.n): Terlalu kecil: diharapkan number menjadi >=1."}}`,
		},
		{`{"items":[{"name":"Fleet X","loadGeofenceId":"GF-LZ-02","materialCode":"OB","dumpGeofenceId":"GF-DZ-B1","n":7}]}`, ""},
	}
	for _, c := range cases {
		code, got := w.as(t, http.MethodPost, "/api/fleets/import", c.body)
		if c.want == "" {
			ensure(t, code == 400 && strings.HasPrefix(got, `{"error":{"code":"FLEET_IMPORT_INVALID","message":"Baris 7 tidak valid: `), "invalid row %d %s", code, got)
			continue
		}
		ensure(t, code == 400 && got == c.want, "%s: %d %s", c.body, code, got)
	}
}
