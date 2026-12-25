package brand

import (
	"context"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/sitestate"
)

func with(t *testing.T, brand string) context.Context {
	return sitestate.WithState(t.Context(), sitestate.State{Brand: brand})
}

// "bawaan btp, FMS_BRAND memilih folder lain", "FMS_BRAND tidak dikenal tidak menghentikan web" (config.test.ts).
func TestActive(t *testing.T) {
	for id, want := range map[string]string{
		"": "Beyond The Pit", "btp": "Beyond The Pit", "enigma": "Enigma", " enigma ": "Enigma",
		"../master": "Beyond The Pit", "tidak-ada": "Beyond The Pit", "ENIGMA": "Beyond The Pit", ".": "Beyond The Pit",
	} {
		b, err := Active(with(t, id))
		if err != nil || b.Name != want {
			t.Errorf("%q: %q (%v), want %q", id, b.Name, err, want)
		}
	}
	if b, err := Active(t.Context()); err != nil || b.ID != defaultID {
		t.Errorf("outside a request: %+v, %v", b, err)
	}
}

// Every folder of data/ is a whole brand: its id is the folder name and every file it lists exists.
func TestBrandsComplete(t *testing.T) {
	dirs, err := fs.ReadDir(dataFS, "data")
	if err != nil || len(dirs) < 2 {
		t.Fatalf("%d brands, %v", len(dirs), err)
	}
	for _, d := range dirs {
		b, err := load(d.Name())
		if err != nil || b.ID != d.Name() || b.Name == "" {
			t.Errorf("%s: %+v, %v", d.Name(), b, err)
		}
		for _, f := range b.files() {
			if _, err := fs.Stat(dataFS, path.Join("data", d.Name(), f)); f == "" || err != nil {
				t.Errorf("%s: file %q: %v", d.Name(), f, err)
			}
		}
	}
}

func TestFileRoute(t *testing.T) {
	mux := http.NewServeMux()
	api := httpx.NewAPI(mux)
	api.UseMiddleware(func(hc huma.Context, next func(huma.Context)) {
		next(huma.WithContext(hc, sitestate.WithState(hc.Context(), sitestate.State{Brand: hc.Header("X-Brand")})))
	})
	RegisterRoutes(api)
	h := httpx.Wrap(mux)
	get := func(brand, name string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/brand/"+name, nil)
		req.Header.Set("X-Brand", brand)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	for _, c := range []struct{ brand, name, contentType string }{
		{"", "logo-on-dark.svg", "image/svg+xml"},
		{"", "app-icon-512.png", "image/png"},
		{"enigma", "mark-on-dark.svg", "image/svg+xml"},
	} {
		id := c.brand
		if id == "" {
			id = defaultID
		}
		want, err := read(id, c.name)
		if err != nil {
			t.Fatal(err)
		}
		rec := get(c.brand, c.name)
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != c.contentType ||
			rec.Header().Get("Cache-Control") != "public, max-age=3600" || rec.Body.String() != string(want) {
			t.Errorf("%s %s: %d %v, %d bytes", id, c.name, rec.Code, rec.Header(), rec.Body.Len())
		}
	}
	// only the files brand.json lists: not brand.json itself, not a file of another brand, no way out of the folder
	const notFound = `{"error":{"code":"NOT_FOUND","message":"File logo tidak ditemukan. Muat ulang halaman lalu coba lagi."}}`
	for _, name := range []string{
		"brand.json", "mark-on-dark.svg", "nope.svg", "svg", "constructor", "LOGO-ON-DARK.SVG", "..%2F..%2F.env",
		"..%2Fenigma%2Fmark-on-dark.svg", "%2Fetc%2Fpasswd",
	} {
		if rec := get("", name); rec.Code != http.StatusNotFound || strings.TrimSpace(rec.Body.String()) != notFound {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
}
