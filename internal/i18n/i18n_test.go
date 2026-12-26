package i18n_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/testvec"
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

// A string that is only in data/en.json (not in en.go) is found.
func TestTrFromCatalogue(t *testing.T) {
	en := i18n.WithLocale(context.Background(), i18n.LocaleEN)
	if got := i18n.Tr(en, "Produksi & Ritase"); got != "Production & Trips" {
		t.Errorf("got %q", got)
	}
	if got := i18n.Tr(context.Background(), "Produksi & Ritase"); got != "Produksi & Ritase" {
		t.Errorf("id changed the text: %q", got)
	}
	if got := i18n.Tr(en, "Perintah terkirim ke {0}", "DT-208"); got != "Order sent to DT-208" {
		t.Errorf("with arg: %q", got)
	}
}

// "Kembali|nav" and "Kembali" are different keys: the suffix only disambiguates, Indonesian drops it.
func TestTrContextSuffix(t *testing.T) {
	id := context.Background()
	en := i18n.WithLocale(id, i18n.LocaleEN)
	cases := []struct {
		ctx  context.Context
		key  string
		args []any
		want string
	}{
		{id, "Kembali|nav", nil, "Kembali"},
		{en, "Kembali|nav", nil, "Back"},
		{en, "Kembali", nil, "Returning"},
		{id, "Teks|baru", nil, "Teks"},
		{en, "Teks|baru", nil, "Teks"},
		{en, "{0} rit|one", []any{1}, "1 trip"},
		{id, "{0} rit|one", []any{1}, "1 rit"},
	}
	for _, c := range cases {
		if got := i18n.Tr(c.ctx, c.key, c.args...); got != c.want {
			t.Errorf("Tr(%q) = %q, want %q", c.key, got, c.want)
		}
	}
}

// Samples of the old i18n.test.ts and one per pattern.
func TestTranslateDataSamples(t *testing.T) {
	cases := map[string]string{
		"Overspeed DT-103: 52 km/jam di batas 40": "Overspeed DT-103: 52 km/h at limit 40",
		"HR-01 KM 5,0 (dekat J2)":                 "HR-01 KM 5.0 (near J2)",
		"1,2 km dari Pit Utara":                   "1.2 km from Pit Utara",
		"Selisih BBM DT-106: 18,8%":               "Fuel difference DT-106: 18.8%",
		"Sinyal DT-302 hilang":                    "Signal lost on DT-302",
		"Pit Utara":                               "Pit Utara",
		"tolong cek ban":                          "tolong cek ban",
		"Pindahkan DT-208 & DT-209 dari Fleet EX-02 ke Fleet EX-04. Antri Fleet EX-02 6,5 jadi 0,9 mnt/rit, produksi naik ~99 BCM/jam.": "Move DT-208 & DT-209 from Fleet EX-02 to Fleet EX-04. Queue at Fleet EX-02 6.5 to 0.9 min/trip, production up about 99 BCM/h.",
		"Ditugaskan ke LV-02 Mekanik: ganti ban":                 "Assigned to LV-02 Mechanic: ganti ban",
		"Tingkat berat, 12 detik di atas batas.":                 "Severe severity, 12 seconds above the limit.",
		"DT-101 breakdown: Mesin":                                "DT-101 breakdown: Engine",
		"DT-101 breakdown: Kerusakan baru":                       "DT-101 breakdown: Kerusakan baru",
		"Fatigue operator OPR-1001":                              "Operator fatigue OPR-1001",
		"Saran dispatch: DT-101 ke EX-01":                        "Dispatch suggestion: DT-101 to EX-01",
		"Peledakan jam 13.30. Kosongkan Pit Utara radius 500 m.": "Blasting at 13:30. Clear Pit Utara within a 500 m radius.",
	}
	for in, want := range cases {
		if got := i18n.TranslateData(in); got != want {
			t.Errorf("TranslateData(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTrData(t *testing.T) {
	id := context.Background()
	en := i18n.WithLocale(id, i18n.LocaleEN)
	if got := i18n.TrData(id, "Sinyal DT-302 hilang"); got != "Sinyal DT-302 hilang" {
		t.Errorf("id: %q", got)
	}
	if got := i18n.TrData(en, "Sinyal DT-302 hilang"); got != "Signal lost on DT-302" {
		t.Errorf("en: %q", got)
	}
}

// Every EN_DATA key, 3 samples per EN_PATTERNS entry and the texts the old test checks, with the
// expected value made by the old translateData (tools/vectors/cases/i18n-data.ts).
func TestTranslateDataVectors(t *testing.T) {
	testvec.Run(t, "i18n-data", map[string]testvec.Handler{
		"translateData": func(t *testing.T, in, out json.RawMessage) {
			var i struct {
				Text string `json:"text"`
			}
			testvec.Decode(t, in, &i)
			var want string
			testvec.Decode(t, out, &want)
			if got := i18n.TranslateData(i.Text); got != want {
				t.Errorf("TranslateData(%q) = %q, want %q", i.Text, got, want)
			}
		},
	})
}

func TestParseLocale(t *testing.T) {
	cases := map[string]i18n.Locale{"en": i18n.LocaleEN, "id": i18n.LocaleID, "": i18n.LocaleID, "fr": i18n.LocaleID, "EN": i18n.LocaleID}
	for in, want := range cases {
		if got := i18n.ParseLocale(in); got != want {
			t.Errorf("ParseLocale(%q) = %q, want %q", in, got, want)
		}
	}
}
