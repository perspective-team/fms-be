package httpx_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
)

type empty struct{}

type okOut struct {
	Body struct {
		OK bool `json:"ok"`
	}
}

type unitIn struct {
	ID int `path:"id"`
}

type itemIn struct {
	Body struct {
		Name string `json:"name" minLength:"1"`
	}
}

func newHandler() http.Handler {
	mux := http.NewServeMux()
	api := httpx.NewAPI(mux)
	huma.Get(api, "/ok", func(context.Context, *empty) (*okOut, error) {
		out := &okOut{}
		out.Body.OK = true
		return out, nil
	})
	huma.Get(api, "/forbidden", func(ctx context.Context, _ *empty) (*okOut, error) {
		return nil, apperr.Forbidden(ctx)
	})
	huma.Get(api, "/missing", func(ctx context.Context, _ *empty) (*okOut, error) {
		return nil, apperr.NotFound(ctx, "Unit")
	})
	huma.Get(api, "/panic", func(context.Context, *empty) (*okOut, error) {
		panic("boom secret")
	})
	huma.Get(api, "/db", func(context.Context, *empty) (*okOut, error) {
		return nil, errors.New("pq: password authentication failed for user fms")
	})
	huma.Get(api, "/units/{id}", func(context.Context, *unitIn) (*okOut, error) { return &okOut{}, nil })
	huma.Post(api, "/items", func(context.Context, *itemIn) (*okOut, error) { return &okOut{}, nil })
	huma.Post(api, "/echo", func(_ context.Context, in *itemIn) (*itemIn, error) {
		return in, nil
	})
	huma.Post(api, "/d/{id}", func(context.Context, *richIn) (*okOut, error) { return &okOut{}, nil })
	for path, mk := range map[string]func() error{
		"/h400": func() error { return huma.Error400BadRequest("Pesan khusus 400") },
		"/h401": func() error { return huma.Error401Unauthorized("Pesan khusus 401") },
		"/h403": func() error { return huma.Error403Forbidden("Pesan khusus 403") },
		"/h404": func() error { return huma.Error404NotFound("Pesan khusus 404") },
		"/h409": func() error { return huma.Error409Conflict("Pesan khusus 409") },
		"/h500": func() error { return huma.Error500InternalServerError("detail rahasia") },
		"/dot": func() error {
			return huma.Error422UnprocessableEntity("validation failed", &huma.ErrorDetail{Location: "body.name", Message: "Isi nama."})
		},
		"/direct500": func() error {
			return apperr.New(apperr.CodeInternal, apperr.InternalMessage, errors.New("cause rahasia"))
		},
	} {
		huma.Get(api, path, func(context.Context, *empty) (*okOut, error) { return nil, mk() })
	}
	mux.HandleFunc("/partial", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("partial"))
		panic("after write")
	})
	return httpx.Wrap(mux)
}

type richIn struct {
	ID    int  `path:"id"`
	Flag  bool `query:"flag"`
	Limit int  `query:"limit" minimum:"1" maximum:"10"`
	Body  struct {
		Name  string   `json:"name" minLength:"2" maxLength:"4"`
		Age   int      `json:"age" minimum:"1" maximum:"9"`
		Kind  string   `json:"kind" enum:"a,b"`
		Code  string   `json:"code" pattern:"^[0-9]+$"`
		Mail  string   `json:"mail,omitempty" format:"email"`
		When  string   `json:"when,omitempty" format:"date-time"`
		On    bool     `json:"on"`
		Price float64  `json:"price"`
		Step  int      `json:"step,omitempty" multipleOf:"5"`
		Tags  []string `json:"tags" minItems:"1" maxItems:"2"`
	}
}

func do(t *testing.T, h http.Handler, method, path, body string, hdr map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(context.Background(), method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func assertJSON(t *testing.T, rec *httptest.ResponseRecorder, status int, want string) {
	t.Helper()
	if rec.Code != status {
		t.Errorf("status = %d, want %d (body %s)", rec.Code, status, rec.Body)
	}
	if got := strings.TrimSpace(rec.Body.String()); got != want {
		t.Errorf("body = %s\nwant   %s", got, want)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("Content-Type = %q", ct)
	}
}

const internalBody = `{"error":{"code":"INTERNAL","message":"Terjadi kesalahan di server. Coba lagi sebentar lagi, kalau masih gagal hubungi admin."}}`

// The old backend returns the bare body: no "$schema" property and no Link header.
func TestSuccessBodyHasNoSchemaLink(t *testing.T) {
	rec := do(t, newHandler(), "GET", "/ok", "", nil)
	assertJSON(t, rec, 200, `{"ok":true}`)
	if link := rec.Header().Get("Link"); link != "" {
		t.Errorf("Link header = %q, want none", link)
	}
}

func TestApperrIsWrittenAsContract(t *testing.T) {
	h := newHandler()
	assertJSON(t, do(t, h, "GET", "/forbidden", "", nil), 403,
		`{"error":{"code":"FORBIDDEN","message":"Akun ini tidak punya akses ke fitur tersebut. Minta admin menambah akses."}}`)
	assertJSON(t, do(t, h, "GET", "/missing", "", nil), 404,
		`{"error":{"code":"NOT_FOUND","message":"Unit tidak ditemukan. Muat ulang halaman lalu coba lagi."}}`)
}

func TestPanicBecomesInternalAndServerSurvives(t *testing.T) {
	h := newHandler()
	rec := do(t, h, "GET", "/panic", "", nil)
	assertJSON(t, rec, 500, internalBody)
	if strings.Contains(rec.Body.String(), "boom") {
		t.Error("panic value leaked to the client")
	}
	if rec2 := do(t, h, "GET", "/ok", "", nil); rec2.Code != 200 {
		t.Errorf("next request status = %d, want 200", rec2.Code)
	}
}

// An issue text that ends with a dot gets no second one, and the 500 text follows the language of the request (http.ts).
func TestErrorTexts(t *testing.T) {
	h := newHandler()
	if rec := do(t, h, "GET", "/dot", "", nil); rec.Code != 400 || !strings.HasSuffix(strings.TrimSpace(rec.Body.String()), `Isi nama."}}`) {
		t.Errorf("dot: %d %s", rec.Code, rec.Body)
	}
	en := map[string]string{"Cookie": i18n.LocaleCookie + "=en"}
	for _, path := range []string{"/panic", "/db"} {
		if rec := do(t, h, "GET", path, "", en); rec.Code != 500 || !strings.Contains(rec.Body.String(), "Something went wrong on the server.") {
			t.Errorf("%s: %d %s", path, rec.Code, rec.Body)
		}
	}
}

func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	return &buf
}

// nonAccessLines drops the per-request access line, so error-log tests can count their own lines.
func nonAccessLines(logs *bytes.Buffer) []string {
	var out []string
	for _, l := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		if !strings.Contains(l, "msg=request ") {
			out = append(out, l)
		}
	}
	return out
}

func TestUnknownErrorIsHiddenAndLoggedOnceWithRequestID(t *testing.T) {
	logs := captureLogs(t)
	rec := do(t, newHandler(), "GET", "/db", "", nil)
	assertJSON(t, rec, 500, internalBody)
	if strings.Contains(rec.Body.String(), "password") {
		t.Error("cause leaked to the client")
	}
	id := rec.Header().Get("X-Request-ID")
	if id == "" {
		t.Fatal("missing X-Request-ID")
	}
	lines := nonAccessLines(logs)
	if len(lines) != 1 {
		t.Fatalf("want exactly 1 log line, got %d: %s", len(lines), logs)
	}
	if !strings.Contains(lines[0], "request_id="+id) || !strings.Contains(lines[0], "password authentication failed") {
		t.Errorf("log line lacks request id or cause: %s", lines[0])
	}
}

func TestHumaHelpersKeepMessageUnderMatchingCode(t *testing.T) {
	h := newHandler()
	cases := []struct {
		path   string
		status int
		code   string
	}{
		{"/h400", 400, "BAD_REQUEST"},
		{"/h401", 401, "UNAUTHORIZED"},
		{"/h403", 403, "FORBIDDEN"},
		{"/h404", 404, "NOT_FOUND"},
		{"/h409", 409, "CONFLICT"},
	}
	for _, c := range cases {
		msg := "Pesan khusus " + c.path[2:]
		assertJSON(t, do(t, h, "GET", c.path, "", nil), c.status, `{"error":{"code":"`+c.code+`","message":"`+msg+`"}}`)
	}
}

func TestServerErrorsAreLoggedOnceWhateverThePath(t *testing.T) {
	for _, path := range []string{"/h500", "/direct500", "/db"} {
		t.Run(path, func(t *testing.T) {
			logs := captureLogs(t)
			rec := do(t, newHandler(), "GET", path, "", nil)
			assertJSON(t, rec, 500, internalBody)
			if strings.Contains(rec.Body.String(), "rahasia") {
				t.Error("cause leaked to the client")
			}
			lines := nonAccessLines(logs)
			if len(lines) != 1 || !strings.Contains(lines[0], "request_id="+rec.Header().Get("X-Request-ID")) {
				t.Errorf("want 1 log line with the request id, got: %s", logs)
			}
		})
	}
}

func TestPanicAfterResponseStartedAbortsInsteadOfAppendingJSON(t *testing.T) {
	logs := captureLogs(t)
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), "GET", "/partial", nil)
	var recovered any
	func() {
		defer func() { recovered = recover() }()
		newHandler().ServeHTTP(rec, req)
	}()
	if recovered != http.ErrAbortHandler {
		t.Errorf("recovered %v, want http.ErrAbortHandler", recovered)
	}
	if rec.Body.String() != "partial" {
		t.Errorf("body = %q, JSON must not be appended", rec.Body)
	}
	if !strings.Contains(logs.String(), "after write") || !strings.Contains(logs.String(), "response_started=true") {
		t.Errorf("panic not logged: %s", logs)
	}
}

func TestPanicIsLoggedWithRequestID(t *testing.T) {
	logs := captureLogs(t)
	rec := do(t, newHandler(), "GET", "/panic", "", nil)
	if !strings.Contains(logs.String(), "request_id="+rec.Header().Get("X-Request-ID")) || !strings.Contains(logs.String(), "boom secret") {
		t.Errorf("panic log incomplete: %s", logs)
	}
}

func TestRequestIDIsFreshPerRequest(t *testing.T) {
	h := newHandler()
	a := do(t, h, "GET", "/ok", "", map[string]string{"X-Request-ID": "client-supplied"}).Header().Get("X-Request-ID")
	b := do(t, h, "GET", "/ok", "", nil).Header().Get("X-Request-ID")
	if a == "" || a == b || a == "client-supplied" {
		t.Errorf("ids a=%q b=%q", a, b)
	}
}

func TestInvalidPathParamIsValidation400(t *testing.T) {
	rec := do(t, newHandler(), "GET", "/units/abc", "", nil)
	if rec.Code != 400 {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	body := rec.Body.String()
	if !strings.HasPrefix(body, `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid (id): `) {
		t.Errorf("body = %s", body)
	}
}

func TestInvalidBodyFieldIsValidation400(t *testing.T) {
	rec := do(t, newHandler(), "POST", "/items", `{"name":""}`, nil)
	if rec.Code != 400 || !strings.HasPrefix(rec.Body.String(), `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid (name): `) {
		t.Errorf("status %d body %s", rec.Code, rec.Body)
	}
}

func TestUnknownBodyPropertiesAreIgnored(t *testing.T) {
	rec := do(t, newHandler(), "POST", "/echo", `{"name":"abc","extra":{"x":1}}`, nil)
	if rec.Code != 200 {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	if got := strings.TrimSpace(rec.Body.String()); got != `{"name":"abc"}` {
		t.Errorf("handler saw more than the declared fields: %s", got)
	}
}

func TestMalformedJSONIsBadRequest(t *testing.T) {
	assertJSON(t, do(t, newHandler(), "POST", "/items", `{`, nil), 400,
		`{"error":{"code":"BAD_REQUEST","message":"Body permintaan bukan JSON yang valid."}}`)
}

func TestLocalePrecedence(t *testing.T) {
	h := newHandler()
	const enNotFound = `{"error":{"code":"NOT_FOUND","message":"Unit not found. Reload the page, then try again."}}`
	const idNotFound = `{"error":{"code":"NOT_FOUND","message":"Unit tidak ditemukan. Muat ulang halaman lalu coba lagi."}}`
	cases := []struct {
		name string
		hdr  map[string]string
		want string
	}{
		{"cookie en", map[string]string{"Cookie": i18n.LocaleCookie + "=en"}, enNotFound},
		{"accept-language is ignored, the old backend reads only the cookie", map[string]string{"Accept-Language": "en-US,en;q=0.9"}, idNotFound},
		{"cookie id beats accept-language en", map[string]string{"Cookie": i18n.LocaleCookie + "=id", "Accept-Language": "en"}, idNotFound},
		{"unknown cookie value means id, header ignored", map[string]string{"Cookie": i18n.LocaleCookie + "=fr", "Accept-Language": "en"}, idNotFound},
		{"nothing means id", nil, idNotFound},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assertJSON(t, do(t, h, "GET", "/missing", "", c.hdr), 404, c.want)
		})
	}
}

// D-P4-5: on Bearer requests without the cookie the primary Accept-Language tag decides; the cookie still wins.
func TestLocaleBearerAcceptLanguage(t *testing.T) {
	h := newHandler()
	const enNotFound = `{"error":{"code":"NOT_FOUND","message":"Unit not found. Reload the page, then try again."}}`
	const idNotFound = `{"error":{"code":"NOT_FOUND","message":"Unit tidak ditemukan. Muat ulang halaman lalu coba lagi."}}`
	const bearer = "Bearer abc"
	cases := []struct {
		name string
		hdr  map[string]string
		want string
	}{
		{"bearer en-US", map[string]string{"Authorization": bearer, "Accept-Language": "en-US,id;q=0.9"}, enNotFound},
		{"bearer EN upper case", map[string]string{"Authorization": bearer, "Accept-Language": "EN"}, enNotFound},
		{"bearer en with weight", map[string]string{"Authorization": bearer, "Accept-Language": " en;q=0.8"}, enNotFound},
		{"bearer id first", map[string]string{"Authorization": bearer, "Accept-Language": "id-ID,en;q=0.9"}, idNotFound},
		{"bearer other language", map[string]string{"Authorization": bearer, "Accept-Language": "fr"}, idNotFound},
		{"bearer no header", map[string]string{"Authorization": bearer}, idNotFound},
		{"bearer cookie id wins", map[string]string{"Authorization": bearer, "Accept-Language": "en", "Cookie": i18n.LocaleCookie + "=id"}, idNotFound},
		{"bearer cookie en wins", map[string]string{"Authorization": bearer, "Accept-Language": "id", "Cookie": i18n.LocaleCookie + "=en"}, enNotFound},
		{"basic auth ignores header", map[string]string{"Authorization": "Basic abc", "Accept-Language": "en"}, idNotFound},
		{"lower-case scheme is bearer (RFC 9110)", map[string]string{"Authorization": "bearer abc", "Accept-Language": "en"}, enNotFound},
		{"upper-case scheme is bearer", map[string]string{"Authorization": "BEARER abc", "Accept-Language": "en"}, enNotFound},
		{"bearerx is not bearer", map[string]string{"Authorization": "Bearerx abc", "Accept-Language": "en"}, idNotFound},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assertJSON(t, do(t, h, "GET", "/missing", "", c.hdr), 404, c.want)
		})
	}
}

// Q-P4-4: the Android login has no Bearer yet, so `X-FMS-Client: android` (any case, like the D-P4-3 token check)
// also reads Accept-Language. Web requests without the header or Bearer stay Indonesian.
func TestLocaleAndroidClientHeader(t *testing.T) {
	h := newHandler()
	const enNotFound = `{"error":{"code":"NOT_FOUND","message":"Unit not found. Reload the page, then try again."}}`
	const idNotFound = `{"error":{"code":"NOT_FOUND","message":"Unit tidak ditemukan. Muat ulang halaman lalu coba lagi."}}`
	cases := []struct {
		name string
		hdr  map[string]string
		want string
	}{
		{"android en", map[string]string{"X-FMS-Client": "android", "Accept-Language": "en"}, enNotFound},
		{"android en-US with weight", map[string]string{"X-FMS-Client": "android", "Accept-Language": "en-US,id;q=0.9"}, enNotFound},
		{"android upper case", map[string]string{"X-FMS-Client": "ANDROID", "Accept-Language": "en"}, enNotFound},
		{"android id", map[string]string{"X-FMS-Client": "android", "Accept-Language": "id"}, idNotFound},
		{"android no language header", map[string]string{"X-FMS-Client": "android"}, idNotFound},
		{"android cookie id wins", map[string]string{"X-FMS-Client": "android", "Accept-Language": "en", "Cookie": i18n.LocaleCookie + "=id"}, idNotFound},
		{"android cookie en wins", map[string]string{"X-FMS-Client": "android", "Accept-Language": "id", "Cookie": i18n.LocaleCookie + "=en"}, enNotFound},
		{"other client value is web", map[string]string{"X-FMS-Client": "ios", "Accept-Language": "en"}, idNotFound},
		{"padded value is not android (as the token check)", map[string]string{"X-FMS-Client": " android", "Accept-Language": "en"}, idNotFound},
		{"web with accept-language en stays id", map[string]string{"Accept-Language": "en"}, idNotFound},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assertJSON(t, do(t, h, "GET", "/missing", "", c.hdr), 404, c.want)
		})
	}
}

// BearerToken is shared by Locale and internal/auth so both agree on what a Bearer request is.
func TestBearerToken(t *testing.T) {
	cases := []struct {
		h, token string
		ok       bool
	}{
		{"Bearer abc", "abc", true},
		{"bearer abc", "abc", true},
		{"BEARER  abc ", "abc", true},
		{"Bearer", "", true},
		{"Bearer ", "", true},
		{"Basic abc", "", false},
		{"Bearerx abc", "", false},
		{"", "", false},
	}
	for _, c := range cases {
		if token, ok := httpx.BearerToken(c.h); token != c.token || ok != c.ok {
			t.Errorf("BearerToken(%q) = %q, %v, want %q, %v", c.h, token, ok, c.token, c.ok)
		}
	}
}

func TestEnglishValidationMessage(t *testing.T) {
	rec := do(t, newHandler(), "GET", "/units/abc", "", map[string]string{"Cookie": i18n.LocaleCookie + "=en"})
	if !strings.Contains(rec.Body.String(), "The submitted data is not valid (id): ") {
		t.Errorf("body = %s", rec.Body)
	}
}

func TestSecurityHeadersOnEveryResponse(t *testing.T) {
	want := map[string]string{
		"X-Content-Type-Options": "nosniff",
		"Referrer-Policy":        "strict-origin-when-cross-origin",
		"X-Frame-Options":        "SAMEORIGIN",
		"Permissions-Policy":     "camera=(), microphone=(), geolocation=(self)",
	}
	h := newHandler()
	for _, path := range []string{"/ok", "/missing", "/panic", "/nope"} {
		rec := do(t, h, "GET", path, "", nil)
		for k, v := range want {
			if got := rec.Header().Get(k); got != v {
				t.Errorf("%s %s = %q, want %q", path, k, got, v)
			}
		}
	}
}

func TestAccessLogLineHasRequestFields(t *testing.T) {
	logs := captureLogs(t)
	rec := do(t, newHandler(), "GET", "/missing", "", nil)
	var line string
	for _, l := range strings.Split(logs.String(), "\n") {
		if strings.Contains(l, "msg=request ") {
			line = l
		}
	}
	for _, want := range []string{"request_id=" + rec.Header().Get("X-Request-ID"), "method=GET", "path=/missing", "status=404", "duration="} {
		if !strings.Contains(line, want) {
			t.Errorf("access line lacks %q: %q", want, line)
		}
	}
}

func TestAccessLogCoversPanicsAndRecoveredStatus(t *testing.T) {
	logs := captureLogs(t)
	do(t, newHandler(), "GET", "/panic", "", nil)
	if !strings.Contains(logs.String(), "status=500") {
		t.Errorf("no 500 access line: %s", logs)
	}
}
