package operator

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
)

var jpeg = []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00}

func newService(t *testing.T) *Service {
	t.Helper()
	pool := migratetest.Migrated(t)
	for _, q := range []string{
		`INSERT INTO operator (id, full_name, crew, role) VALUES ('OPR-1', 'Agus', 'A', 'operator'), ('OPR-2', 'Budi', 'B', 'operator')`,
	} {
		if _, err := pool.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(t.Context(), `UPDATE operator SET photo = $1, photo_mime = 'image/jpeg',
		photo_updated_at = '2026-11-13T01:00:00.789Z' WHERE id = 'OPR-1'`, jpeg); err != nil {
		t.Fatal(err)
	}
	return NewService(pool)
}

// photoResponse of the old backend (A:modules/operators/operators.controller.ts:30): Content-Type from the row,
// private day cache, Last-Modified as toUTCString (whole seconds), no ETag, and no 304 handling.
func TestPhotoHeaders(t *testing.T) {
	s := newService(t)
	p, err := s.Photo(t.Context(), "OPR-1")
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	WritePhoto(rec, p)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	for k, want := range map[string]string{
		"Content-Type":  "image/jpeg",
		"Cache-Control": "private, max-age=86400",
		"Last-Modified": "Fri, 13 Nov 2026 01:00:00 GMT",
		"Etag":          "",
	} {
		if got := rec.Header().Get(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	if !bytes.Equal(rec.Body.Bytes(), jpeg) {
		t.Errorf("body %x, want %x", rec.Body.Bytes(), jpeg)
	}
}

// An unknown operator and an operator without a photo are the same 404, named "Foto operator <id>".
func TestPhotoNotFound(t *testing.T) {
	s := newService(t)
	for _, id := range []string{"OPR-2", "OPR-404"} {
		_, err := s.Photo(t.Context(), id)
		var ae *apperr.Error
		if !errors.As(err, &ae) || ae.Code != apperr.CodeNotFound {
			t.Fatalf("%s: err %v, want NOT_FOUND", id, err)
		}
		if want := "Foto operator " + id + " tidak ditemukan. Muat ulang halaman lalu coba lagi."; ae.Message != want {
			t.Errorf("message %q, want %q", ae.Message, want)
		}
	}
	_, err := s.Photo(i18n.WithLocale(t.Context(), i18n.LocaleEN), "OPR-2")
	var ae *apperr.Error
	if !errors.As(err, &ae) {
		t.Fatal(err)
	}
	if want := "Photo of operator OPR-2 not found. Reload the page, then try again."; ae.Message != want {
		t.Errorf("EN message %q, want %q", ae.Message, want)
	}
}
