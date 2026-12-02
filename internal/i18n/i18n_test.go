package i18n_test

import (
	"context"
	"testing"

	"github.com/perspective-team/fms-be/internal/i18n"
)

func TestTr(t *testing.T) {
	id := context.Background()
	en := i18n.WithLocale(id, i18n.LocaleEN)
	const notFound = "{0} tidak ditemukan. Muat ulang halaman lalu coba lagi."

	cases := []struct {
		name string
		ctx  context.Context
		in   string
		args []any
		want string
	}{
		{"id keeps source", id, notFound, []any{"Unit"}, "Unit tidak ditemukan. Muat ulang halaman lalu coba lagi."},
		{"en translates", en, notFound, []any{"Unit"}, "Unit not found. Reload the page, then try again."},
		{"en unknown falls back to source", en, "Teks baru {0}", []any{"x"}, "Teks baru x"},
		{"two placeholders", en, "Data yang dikirim tidak valid{0}: {1}.", []any{" (name)", "wajib"}, "The submitted data is not valid (name): wajib."},
		{"missing arg is empty", id, "a {0} b {1}", []any{"x"}, "a x b "},
		{"arg is not re-expanded", id, "{0} {1}", []any{"{1}", "y"}, "{1} y"},
		{"context suffix stripped in id", id, "Kembali|nav", nil, "Kembali"},
		{"number arg", id, "{0} unit", []any{3}, "3 unit"},
		{"no locale means id", context.Background(), "Cek isian", nil, "Cek isian"},
	}
	for _, c := range cases {
		if got := i18n.Tr(c.ctx, c.in, c.args...); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestParseLocale(t *testing.T) {
	cases := map[string]i18n.Locale{"en": i18n.LocaleEN, "id": i18n.LocaleID, "": i18n.LocaleID, "fr": i18n.LocaleID, "EN": i18n.LocaleID}
	for in, want := range cases {
		if got := i18n.ParseLocale(in); got != want {
			t.Errorf("ParseLocale(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFromAcceptLanguage(t *testing.T) {
	cases := map[string]i18n.Locale{
		"":                  i18n.LocaleID,
		"en":                i18n.LocaleEN,
		"en-US,en;q=0.9":    i18n.LocaleEN,
		"id-ID,id;q=0.9,en": i18n.LocaleID,
		"fr-FR, en;q=0.5":   i18n.LocaleEN,
		"fr-FR":             i18n.LocaleID,
		"EN-gb":             i18n.LocaleEN,
	}
	for in, want := range cases {
		if got := i18n.FromAcceptLanguage(in); got != want {
			t.Errorf("FromAcceptLanguage(%q) = %q, want %q", in, got, want)
		}
	}
}
