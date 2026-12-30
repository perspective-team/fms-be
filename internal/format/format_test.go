package format

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/testvec"
)

// str compares formatted strings exactly.
func str(t *testing.T, out json.RawMessage, got string) {
	t.Helper()
	var want string
	testvec.Decode(t, out, &want)
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// localeNum handles cases with input {locale, n}.
func localeNum(fn func(i18n.Locale, float64) string) testvec.Handler {
	return func(t *testing.T, in, out json.RawMessage) {
		var i struct {
			Locale i18n.Locale
			N      testvec.Num
		}
		testvec.Decode(t, in, &i)
		str(t, out, fn(i.Locale, float64(i.N)))
	}
}

// plainNum handles cases with input {n}.
func plainNum(fn func(float64) string) testvec.Handler {
	return func(t *testing.T, in, out json.RawMessage) {
		var i struct{ N testvec.Num }
		testvec.Decode(t, in, &i)
		str(t, out, fn(float64(i.N)))
	}
}

// clock handles cases with input {locale, tz, t}.
func clock(fn func(i18n.Locale, *time.Location, time.Time) string) testvec.Handler {
	return func(t *testing.T, in, out json.RawMessage) {
		var i struct {
			Locale i18n.Locale
			TZ     string
			T      time.Time
		}
		testvec.Decode(t, in, &i)
		loc, err := time.LoadLocation(i.TZ)
		if err != nil {
			t.Fatal(err)
		}
		str(t, out, fn(i.Locale, loc, i.T))
	}
}

func TestVectors(t *testing.T) {
	testvec.Run(t, "format", map[string]testvec.Handler{
		"fmtNumber": func(t *testing.T, in, out json.RawMessage) {
			var i struct {
				Locale   i18n.Locale
				N        testvec.Num
				Decimals int
			}
			testvec.Decode(t, in, &i)
			str(t, out, Number(i.Locale, float64(i.N), i.Decimals))
		},
		"fmtSpeed":     localeNum(Speed),
		"fmtKm":        localeNum(Km),
		"fmtDistance":  localeNum(Distance),
		"formatSta":    plainNum(Sta),
		"fmtHmInput":   plainNum(HmInput),
		"fmtTime":      clock(Time),
		"fmtDate":      clock(Date),
		"fmtDateShort": clock(DateShort),
		"tzLabel": func(t *testing.T, in, out json.RawMessage) {
			var i struct{ TZ string }
			testvec.Decode(t, in, &i)
			str(t, out, TZLabel(i.TZ))
		},
		"localUnit": func(t *testing.T, in, out json.RawMessage) {
			var i struct {
				Locale i18n.Locale
				U      string
			}
			testvec.Decode(t, in, &i)
			str(t, out, LocalUnit(i.Locale, i.U))
		},
	})
}
