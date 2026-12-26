package unit

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/report"
	"github.com/perspective-team/fms-be/internal/shift"
	"github.com/perspective-team/fms-be/internal/sitestate"
	"github.com/perspective-team/fms-be/internal/testvec"
)

const module = "unit-period"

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

// parsed is what the old schemas return for a query (hours is only in trackQuery).
type parsed struct {
	Period string  `json:"period"`
	From   string  `json:"from"`
	To     string  `json:"to"`
	FromAt string  `json:"fromAt"`
	ToAt   string  `json:"toAt"`
	Hours  float64 `json:"hours"`
}

func parsedOf(q report.PeriodQuery, hours float64) parsed {
	return parsed{Period: q.Period, From: q.From, To: q.To, FromAt: q.FromAt, ToAt: q.ToAt, Hours: hours}
}

// probeAPI serves GET /parseUnitPeriod and GET /trackQuery through Huma and httpx like the real routes, with the parsers
// of the inputs: errors become the old `{ error: { code, message } }`, the language comes from the cookie.
func probeAPI() http.Handler {
	mux := http.NewServeMux()
	api := httpx.NewAPI(mux)
	huma.Get(api, "/parseUnitPeriod", func(_ context.Context, in *probePeriod) (*probeOutput, error) { return &probeOutput{Body: in.v}, nil })
	huma.Get(api, "/trackQuery", func(_ context.Context, in *probeTrack) (*probeOutput, error) { return &probeOutput{Body: in.v}, nil })
	return httpx.Locale(mux)
}

type (
	probePeriod struct{ v parsed }
	probeTrack  struct{ v parsed }
	probeOutput struct{ Body parsed }
)

func (in *probePeriod) Resolve(ctx huma.Context) []error {
	q, errs := parsePeriod(ctx.Context(), queryOf(ctx))
	in.v = parsedOf(q, 0)
	return errs
}

func (in *probeTrack) Resolve(ctx huma.Context) []error {
	q, hours, errs := parseTrack(ctx.Context(), queryOf(ctx))
	in.v = parsedOf(q, hours)
	return errs
}

// queryHandler runs a raw query string through a path of probeAPI and compares the parsed value or the error text.
func queryHandler(api http.Handler, path string) testvec.Handler {
	return func(t *testing.T, in, out json.RawMessage) {
		var i struct{ Locale, QS string }
		var want struct {
			OK   bool
			Data parsed
			// Message is the whole error text of the old toErrorResponse
			Message string
		}
		testvec.Decode(t, in, &i)
		testvec.Decode(t, out, &want)
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path+"?"+i.QS, nil)
		if i.Locale == string(i18n.LocaleEN) {
			req.AddCookie(&http.Cookie{Name: i18n.LocaleCookie, Value: i.Locale})
		}
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, req)
		if want.OK {
			var got parsed
			if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil || got != want.Data {
				t.Fatalf("status %d body %s, want ok %+v", rec.Code, rec.Body, want.Data)
			}
			return
		}
		var got struct {
			Error struct{ Code, Message string }
		}
		if rec.Code != http.StatusBadRequest || json.Unmarshal(rec.Body.Bytes(), &got) != nil {
			t.Fatalf("status %d body %s, want 400 %q", rec.Code, rec.Body, want.Message)
		}
		if got.Error.Code != "VALIDATION" || got.Error.Message != want.Message {
			t.Errorf("got %s %q, want VALIDATION %q", got.Error.Code, got.Error.Message, want.Message)
		}
	}
}

func TestUnitPeriodVectors(t *testing.T) {
	scheds := loadSchedules(t)
	api := probeAPI()

	testvec.Run(t, module, map[string]testvec.Handler{
		"resolveUnitPeriod": func(t *testing.T, in, out json.RawMessage) {
			var i struct {
				Schedule, TZ, Locale, Period, From, To, FromAt, ToAt string
				Now                                                  time.Time
			}
			var want struct {
				Key      string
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
			q := report.PeriodQuery{Period: i.Period, From: i.From, To: i.To, FromAt: i.FromAt, ToAt: i.ToAt}
			got, err := ResolveRange(ctx, q, i.Now, shift.Calendar{Schedule: s, Loc: zone(t, i.TZ)})
			if err != nil {
				t.Fatal(err)
			}
			if got.Key != want.Key || got.Label != want.Label || !got.From.Equal(want.From) || !got.To.Equal(want.To) {
				t.Errorf("got %+v, want %+v", got, want)
			}
		},
		"parseUnitPeriod": queryHandler(api, "/parseUnitPeriod"),
		"trackQuery":      queryHandler(api, "/trackQuery"),
	})
}

// Ported from track.schema.test.ts (trackWindow; the parser is in the vectors).
func TestTrackWindow(t *testing.T) {
	cal := shift.Calendar{Schedule: loadSchedules(t)["INITIAL"], Loc: zone(t, "Asia/Makassar")}
	now := parseTime(t, "2026-11-09T04:00:00Z")
	for _, c := range []struct {
		name     string
		q        report.PeriodQuery
		hours    float64
		from, to string
	}{
		{"hours over period", report.PeriodQuery{Period: report.PresetShift}, 1, "2026-11-09T03:00:00Z", "2026-11-09T04:00:00Z"},
		{"shift", report.PeriodQuery{Period: report.PresetShift}, 0, "2026-11-08T22:00:00Z", "2026-11-09T04:00:00Z"},
		{"today", report.PeriodQuery{Period: report.PresetToday}, 0, "2026-11-08T22:00:00Z", "2026-11-09T04:00:00Z"},
		{
			"custom, the end is cut to now",
			report.PeriodQuery{Period: report.PresetCustom, FromAt: "2026-11-09T01:00:00Z", ToAt: "2026-11-09T06:00:00Z"},
			0,
			"2026-11-09T01:00:00Z", "2026-11-09T04:00:00Z",
		},
	} {
		from, to := trackWindow(t.Context(), c.q, c.hours, now, cal)
		if !from.Equal(parseTime(t, c.from)) || !to.Equal(parseTime(t, c.to)) {
			t.Errorf("%s: %v to %v, want %s to %s", c.name, from, to, c.from, c.to)
		}
	}
}

// A fixture in a zone it was not made for has no DS or NS on some dates: the old productionDayIn threw (a 500) and so
// does yesterday here, while the other keys fall back inside report.ResolvePeriod.
func TestYesterdayWithoutShiftIsAnError(t *testing.T) {
	cal := shift.Calendar{Schedule: loadSchedules(t)["SA"], Loc: zone(t, "Asia/Jayapura")}
	now := time.Date(2026, 11, 8, 0, 0, 0, 0, time.UTC)
	if _, _, err := cal.ProductionDay(shift.PlusDays(cal.At(now).ShiftDate, -1)); err == nil {
		t.Skip("the fixture has a day here: the premise of this test is gone")
	}
	ctx := sitestate.WithState(t.Context(), sitestate.State{Calendar: cal})
	if _, err := ResolveRange(ctx, report.PeriodQuery{Period: periodYesterday}, now, cal); err == nil {
		t.Error("yesterday of a date without a shift has no error")
	}
}
