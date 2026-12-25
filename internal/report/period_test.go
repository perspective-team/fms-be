package report

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/shift"
	"github.com/perspective-team/fms-be/internal/sitestate"
	"github.com/perspective-team/fms-be/internal/testvec"
)

const module = "period"

var fixtureNames = []string{"INITIAL", "SA", "SC", "SE"}

func zone(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func parseTime(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// fromWire is the old versionFromWire, only needed to read the fixtures.
func fromWire(t *testing.T, w shift.VersionWire) shift.Version {
	t.Helper()
	v := shift.Version{EffectiveFrom: shift.Origin, DSStart: w.DSStart, NSStart: w.NSStart, DSIshomaStart: w.DSIshomaStart, NSIshomaStart: w.NSIshomaStart}
	if w.EffectiveFrom != nil {
		v.EffectiveFrom = parseTime(t, *w.EffectiveFrom)
	}
	if w.TransitionStart != nil {
		ts := parseTime(t, *w.TransitionStart)
		v.TransitionStart = &ts
	}
	return v
}

func loadSchedules(t *testing.T) map[string]shift.Schedule {
	t.Helper()
	out := map[string]shift.Schedule{}
	for _, name := range fixtureNames {
		var w []shift.VersionWire
		testvec.Fixture(t, module, name, &w)
		s := shift.Schedule{}
		for _, x := range w {
			s = append(s, fromWire(t, x))
		}
		out[name] = s
	}
	return out
}

// queryAPI serves GET /p through Huma and httpx like the real routes: Resolve runs, errors become the old
// `{ error: { code, message } }`, the language comes from the cookie.
func queryAPI() http.Handler {
	mux := http.NewServeMux()
	api := httpx.NewAPI(mux)
	type input struct{ PeriodQuery }
	type output struct {
		Body struct {
			Period string `json:"period"`
			From   string `json:"from"`
			To     string `json:"to"`
		}
	}
	huma.Get(api, "/p", func(_ context.Context, in *input) (*output, error) {
		out := &output{}
		out.Body.Period, out.Body.From, out.Body.To = in.Period, in.From, in.To
		return out, nil
	})
	return httpx.Locale(mux)
}

func get(t *testing.T, h http.Handler, qs, locale string) (int, []byte) {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/p?"+qs, nil)
	if locale == string(i18n.LocaleEN) {
		req.AddCookie(&http.Cookie{Name: i18n.LocaleCookie, Value: locale})
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code, rec.Body.Bytes()
}

func TestPeriodVectors(t *testing.T) {
	scheds := loadSchedules(t)
	api := queryAPI()

	testvec.Run(t, module, map[string]testvec.Handler{
		"resolvePeriod": func(t *testing.T, in, out json.RawMessage) {
			var i struct {
				Schedule, TZ, Locale, Period, From, To string
				Now                                    time.Time
			}
			var want struct {
				Preset   string
				From, To time.Time
				Label    string
			}
			testvec.Decode(t, in, &i)
			testvec.Decode(t, out, &want)
			s, ok := scheds[i.Schedule]
			if !ok {
				t.Fatalf("unknown schedule %q", i.Schedule)
			}
			ctx := i18n.WithLocale(t.Context(), i18n.ParseLocale(i.Locale))
			got := ResolvePeriod(ctx, PeriodQuery{Period: i.Period, From: i.From, To: i.To}, i.Now, shift.Calendar{Schedule: s, Loc: zone(t, i.TZ)})
			if got.Preset != want.Preset || got.Label != want.Label || !got.From.Equal(want.From) || !got.To.Equal(want.To) {
				t.Errorf("got %+v, want %+v", got, want)
			}
		},
		// periodQuery.safeParse over the raw query string, through Huma, httpx and the cookie language
		"periodQuery": func(t *testing.T, in, out json.RawMessage) {
			var i struct{ Locale, Qs string }
			var want struct {
				OK   bool
				Data *struct{ Period, From, To string }
				// Message is the whole error text of the old toErrorResponse
				Message string
			}
			testvec.Decode(t, in, &i)
			testvec.Decode(t, out, &want)
			status, body := get(t, api, i.Qs, i.Locale)
			if want.OK {
				var got struct{ Period, From, To string }
				if status != http.StatusOK || json.Unmarshal(body, &got) != nil {
					t.Fatalf("status %d body %s, want ok %+v", status, body, want.Data)
				}
				if got != *want.Data {
					t.Errorf("got %+v, want %+v", got, *want.Data)
				}
				return
			}
			var got struct {
				Error struct{ Code, Message string }
			}
			if status != http.StatusBadRequest || json.Unmarshal(body, &got) != nil {
				t.Fatalf("status %d body %s, want 400 %q", status, body, want.Message)
			}
			if got.Error.Code != "VALIDATION" || got.Error.Message != want.Message {
				t.Errorf("got %s %q, want VALIDATION %q", got.Error.Code, got.Error.Message, want.Message)
			}
		},
	})
}

// A fixture in a zone it was not made for has dates without a DS or NS. The old code threw (a 500); the port returns
// the site calendar day, so a report never crashes.
func TestResolvePeriodMissingShift(t *testing.T) {
	sa := loadSchedules(t)["SA"]
	loc := zone(t, "Asia/Jayapura")
	cal := shift.Calendar{Schedule: sa, Loc: loc}
	now := time.Date(2026, 11, 8, 0, 0, 0, 0, time.UTC)
	if _, _, err := cal.ProductionDay(cal.At(now).ShiftDate); err == nil {
		t.Skip("the fixture has a day here: the premise of this test is gone")
	}
	midnight := time.Date(2026, 11, 8, 0, 0, 0, 0, loc)
	for _, p := range Presets {
		got := ResolvePeriod(t.Context(), PeriodQuery{Period: p}, now, cal)
		if got.Preset != p || got.Label == "" || got.From.IsZero() || got.To.IsZero() {
			t.Errorf("%s: %+v", p, got)
		}
	}
	if got := ResolvePeriod(t.Context(), PeriodQuery{Period: PresetToday}, now, cal); !got.From.Equal(midnight) {
		t.Errorf("today starts %s, want site midnight %s", got.From, midnight)
	}
	// mtd takes the DS of the 1st, which exists here; the same fallback covers a month start without one
	if got := dsStart(t.Context(), cal, "2026-11-08"); !got.Equal(midnight) {
		t.Errorf("dsStart of a date without DS is %s, want site midnight %s", got, midnight)
	}
}

// The label dates are in the display zone (old fmtDate), the boundaries stay on the site schedule. A DS at 00:30 WITA
// starts at 23:30 the day before in WIB, so the date in the label changes.
func TestResolvePeriodLabelUsesDisplayZone(t *testing.T) {
	cal := shift.Calendar{
		Schedule: shift.Schedule{{EffectiveFrom: shift.Origin, DSStart: "00:30", NSStart: "12:30", DSIshomaStart: "04:30", NSIshomaStart: "16:30"}},
		Loc:      zone(t, "Asia/Makassar"),
	}
	now := time.Date(2026, 11, 7, 18, 0, 0, 0, time.UTC) // 02:00 WITA on 8 Nov
	siteCtx := t.Context()
	wibCtx := sitestate.WithState(t.Context(), sitestate.State{Calendar: cal, DisplayTZ: "Asia/Jakarta"})
	for _, c := range []struct {
		preset, site, wib string
	}{
		{PresetToday, "Hari ini, 8 Nov 2026", "Hari ini, 7 Nov 2026"},
		{PresetShift, "Shift Siang, 8 Nov 2026", "Shift Siang, 7 Nov 2026"},
	} {
		site := ResolvePeriod(siteCtx, PeriodQuery{Period: c.preset}, now, cal)
		wib := ResolvePeriod(wibCtx, PeriodQuery{Period: c.preset}, now, cal)
		if site.Label != c.site || wib.Label != c.wib {
			t.Errorf("%s: labels %q (site zone) and %q (WIB), want %q and %q", c.preset, site.Label, wib.Label, c.site, c.wib)
		}
		if !site.From.Equal(wib.From) || !site.To.Equal(wib.To) {
			t.Errorf("%s: the range moved with the display zone: %v to %v, then %v to %v", c.preset, site.From, site.To, wib.From, wib.To)
		}
	}
	// a custom range label too
	q := PeriodQuery{Period: PresetCustom, From: "2026-11-08", To: "2026-11-09"}
	if got, want := ResolvePeriod(wibCtx, q, now, cal).Label, "7 Nov 2026 sampai 8 Nov 2026"; got != want {
		t.Errorf("custom label %q, want %q", got, want)
	}
}

func TestResolvePeriodCutsToMilliseconds(t *testing.T) {
	cal := shift.Calendar{Schedule: loadSchedules(t)["INITIAL"], Loc: zone(t, "Asia/Makassar")}
	now := time.Date(2026, 11, 8, 2, 0, 0, 123_456_789, time.UTC)
	got := ResolvePeriod(t.Context(), PeriodQuery{Period: PresetToday}, now, cal)
	if want := time.Date(2026, 11, 8, 2, 0, 0, 123_000_000, time.UTC); !got.To.Equal(want) {
		t.Errorf("to %s, want %s", got.To.Format(time.RFC3339Nano), want.Format(time.RFC3339Nano))
	}
}

// A query that did not go through Resolve (empty Period) is today, not a crash.
func TestResolvePeriodEmptyPresetIsToday(t *testing.T) {
	cal := shift.Calendar{Schedule: loadSchedules(t)["INITIAL"], Loc: zone(t, "Asia/Makassar")}
	now := time.Date(2026, 11, 8, 2, 0, 0, 0, time.UTC)
	got, want := ResolvePeriod(t.Context(), PeriodQuery{}, now, cal), ResolvePeriod(t.Context(), PeriodQuery{Period: PresetToday}, now, cal)
	if fmt.Sprintf("%+v", got) != fmt.Sprintf("%+v", want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}
