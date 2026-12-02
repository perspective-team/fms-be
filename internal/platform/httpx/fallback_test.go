package httpx_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
)

func fallbackHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /things/{id}", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("thing " + r.PathValue("id")))
	})
	mux.HandleFunc("POST /things/{id}", func(http.ResponseWriter, *http.Request) {})
	mux.HandleFunc("GET /moved/", func(http.ResponseWriter, *http.Request) {})
	return httpx.Wrap(httpx.JSONFallback(mux))
}

func fallbackDo(t *testing.T, method, target, lang string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(t.Context(), method, target, nil)
	if lang != "" {
		req.Header.Set("Cookie", i18n.LocaleCookie+"="+lang)
	}
	rec := httptest.NewRecorder()
	fallbackHandler().ServeHTTP(rec, req)
	return rec
}

func TestFallbackKnownRouteUntouched(t *testing.T) {
	rec := fallbackDo(t, http.MethodGet, "/things/7", "")
	if rec.Code != http.StatusOK || rec.Body.String() != "thing 7" {
		t.Fatalf("got %d %q, want 200 %q (path values must survive)", rec.Code, rec.Body, "thing 7")
	}
}

func TestFallbackUnknownPathIsJSON404(t *testing.T) {
	rec := fallbackDo(t, http.MethodGet, "/api/nope", "")
	want := `{"error":{"code":"NOT_FOUND","message":"Alamat tidak ditemukan. Periksa URL yang dipanggil."}}`
	if rec.Code != http.StatusNotFound || strings.TrimSpace(rec.Body.String()) != want {
		t.Fatalf("got %d %s, want 404 %s", rec.Code, rec.Body, want)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q", ct)
	}
}

func TestFallbackWrongMethodIsJSON405(t *testing.T) {
	rec := fallbackDo(t, http.MethodDelete, "/things/7", "")
	want := `{"error":{"code":"BAD_REQUEST","message":"Metode permintaan tidak didukung untuk alamat ini. Gunakan: GET, HEAD, POST."}}`
	if rec.Code != http.StatusMethodNotAllowed || strings.TrimSpace(rec.Body.String()) != want {
		t.Fatalf("got %d %s, want 405 %s", rec.Code, rec.Body, want)
	}
	if got := rec.Header().Get("Allow"); got != "GET, HEAD, POST" {
		t.Errorf("Allow = %q", got)
	}
}

func TestFallbackEnglish(t *testing.T) {
	rec := fallbackDo(t, http.MethodGet, "/nope", "en")
	if !strings.Contains(rec.Body.String(), "Address not found. Check the URL you called.") {
		t.Fatalf("body = %s", rec.Body)
	}
}

func TestFallbackKeepsRedirects(t *testing.T) {
	rec := fallbackDo(t, http.MethodGet, "/moved", "")
	if rec.Code != http.StatusTemporaryRedirect || rec.Header().Get("Location") != "/moved/" {
		t.Fatalf("got %d Location %q, want the mux redirect", rec.Code, rec.Header().Get("Location"))
	}
}
