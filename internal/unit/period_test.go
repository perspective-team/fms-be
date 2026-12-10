package unit

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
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

// probeAPI serves GET /p through Huma and httpx like the real routes, with an input that checks only `period` (the same
// queryPeriod the tabs use): errors become the old `{ error: { code, message } }`, the language comes from the cookie.
func probeAPI() http.Handler {
	mux := http.NewServeMux()
	api := httpx.NewAPI(mux)
	huma.Register(api, huma.Operation{OperationID: "probe", Method: http.MethodGet, Path: "/p"}, func(_ context.Context, in *probeInput) (*probeOutput, error) {
		out := &probeOutput{}
		out.Body.Period = in.period
		return out, nil
	})
	return httpx.Locale(mux)
}

type probeInput struct {
	Period string `query:"period"`
	period string
}

func (in *probeInput) Resolve(ctx huma.Context) []error {
	p, errs := queryPeriod(queryOf(ctx))
	in.period = p
	return errs
}

type probeOutput struct {
	Body struct {
		Period string `json:"period"`
	}
}

func TestUnitPeriodVectors(t *testing.T) { //nolint:cyclop // two vector handlers in one test
	scheds := loadSchedules(t)
	api := probeAPI()

	testvec.Run(t, module, map[string]testvec.Handler{
		"resolveUnitPeriod": func(t *testing.T, in, out json.RawMessage) {
			var i struct {
				Schedule, TZ, Locale, Key string
				Now                       time.Time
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
			got, err := ResolveRange(ctx, i.Key, i.Now, shift.Calendar{Schedule: s, Loc: zone(t, i.TZ)})
			if err != nil {
				t.Fatal(err)
			}
			if got.Key != want.Key || got.Label != want.Label || !got.From.Equal(want.From) || !got.To.Equal(want.To) {
				t.Errorf("got %+v, want %+v", got, want)
			}
		},
		// unitPeriodQuery.safeParse of `period`, through Huma, httpx and the cookie language. raw null is a missing key.
		"unitPeriodQuery": func(t *testing.T, in, out json.RawMessage) {
			var i struct {
				Locale string
				Raw    *string
			}
			var want struct {
				OK   bool
				Data *struct{ Period string }
				// Message is the whole error text of the old toErrorResponse
				Message string
			}
			testvec.Decode(t, in, &i)
			testvec.Decode(t, out, &want)
			qs := ""
			if i.Raw != nil {
				qs = "period=" + url.QueryEscape(*i.Raw)
			}
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/p?"+qs, nil)
			if i.Locale == string(i18n.LocaleEN) {
				req.AddCookie(&http.Cookie{Name: i18n.LocaleCookie, Value: i.Locale})
			}
			rec := httptest.NewRecorder()
			api.ServeHTTP(rec, req)
			if want.OK {
				var got struct{ Period string }
				if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil || got.Period != want.Data.Period {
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
		},
	})
}

// A fixture in a zone it was not made for has no DS or NS on some dates: the old productionDayIn threw (a 500) and so
// does yesterday here, while the other keys fall back inside report.ResolvePeriod.
func TestYesterdayWithoutShiftIsAnError(t *testing.T) {
	cal := shift.Calendar{Schedule: loadSchedules(t)["SA"], Loc: zone(t, "Asia/Jayapura")}
	now := time.Date(2026, 11, 8, 0, 0, 0, 0, time.UTC)
	if _, _, err := cal.ProductionDay(shift.PlusDays(cal.At(now).ShiftDate, -1)); err == nil {
		t.Skip("the fixture has a day here: the premise of this test is gone")
	}
	if _, err := ResolveRange(sitestate.WithState(t.Context(), sitestate.State{Calendar: cal}), periodYesterday, now, cal); err == nil {
		t.Error("yesterday of a date without a shift has no error")
	}
}
