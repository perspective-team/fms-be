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
	return httpx.RequestID(httpx.Locale(httpx.Recover(mux)))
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

func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	return &buf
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
	lines := strings.Split(strings.TrimSpace(logs.String()), "\n")
	if len(lines) != 1 {
		t.Fatalf("want exactly 1 log line, got %d: %s", len(lines), logs)
	}
	if !strings.Contains(lines[0], "request_id="+id) || !strings.Contains(lines[0], "password authentication failed") {
		t.Errorf("log line lacks request id or cause: %s", lines[0])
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
		{"no cookie, accept-language en", map[string]string{"Accept-Language": "en-US,en;q=0.9"}, enNotFound},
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

func TestEnglishValidationMessage(t *testing.T) {
	rec := do(t, newHandler(), "GET", "/units/abc", "", map[string]string{"Cookie": i18n.LocaleCookie + "=en"})
	if !strings.Contains(rec.Body.String(), "The submitted data is not valid (id): ") {
		t.Errorf("body = %s", rec.Body)
	}
}
