package shift

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/perspective-team/fms-be/internal/testvec"
)

const module = "shift"

var fixtureNames = []string{"INITIAL", "SA", "SB", "SC", "SD", "SE"}

// fromWire is the old versionFromWire, only needed to read fixtures (no server caller).
func fromWire(t *testing.T, w VersionWire) Version {
	t.Helper()
	parse := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339Nano, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	v := Version{EffectiveFrom: Origin, DSStart: w.DSStart, NSStart: w.NSStart, DSIshomaStart: w.DSIshomaStart, NSIshomaStart: w.NSIshomaStart}
	if w.EffectiveFrom != nil {
		v.EffectiveFrom = parse(*w.EffectiveFrom)
	}
	if w.TransitionStart != nil {
		ts := parse(*w.TransitionStart)
		v.TransitionStart = &ts
	}
	return v
}

func loadSchedules(t *testing.T) map[string]Schedule {
	t.Helper()
	out := map[string]Schedule{}
	for _, name := range fixtureNames {
		var w []VersionWire
		testvec.Fixture(t, module, name, &w)
		s := Schedule{}
		for _, x := range w {
			s = append(s, fromWire(t, x))
		}
		out[name] = s
	}
	return out
}

func zone(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

type infoOut struct {
	Code      Code      `json:"code"`
	Name      string    `json:"name"`
	ShiftDate string    `json:"shiftDate"`
	Start     time.Time `json:"start"`
	End       time.Time `json:"end"`
}

func sameInfo(t *testing.T, want infoOut, got Info) {
	t.Helper()
	if got.Code != want.Code || got.Name != want.Name || got.ShiftDate != want.ShiftDate ||
		!got.Start.Equal(want.Start) || !got.End.Equal(want.End) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func sameTime(t *testing.T, field string, want, got time.Time) {
	t.Helper()
	if !got.Equal(want) {
		t.Errorf("%s: got %s, want %s", field, got.UTC().Format(time.RFC3339Nano), want.UTC().Format(time.RFC3339Nano))
	}
}

// wantErr fails unless out is {"throws": msg} matching err, and reports whether out was a throw.
func wantErr(t *testing.T, out json.RawMessage, err error) bool {
	t.Helper()
	msg, throws := testvec.Throws(out)
	switch {
	case throws && err == nil:
		t.Errorf("want error %q, got none", msg)
	case throws && err.Error() != msg:
		t.Errorf("error: got %q, want %q", err, msg)
	case !throws && err != nil:
		t.Errorf("unexpected error %v", err)
	}
	return throws || err != nil
}

func sameJSON(t *testing.T, want json.RawMessage, got any) {
	t.Helper()
	b, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var w, g any
	if err := json.Unmarshal(want, &w); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &g); err != nil {
		t.Fatal(err)
	}
	wb, _ := json.Marshal(w)
	gb, _ := json.Marshal(g)
	if string(wb) != string(gb) {
		t.Errorf("got %s, want %s", gb, wb)
	}
}

func TestVectors(t *testing.T) {
	scheds := loadSchedules(t)
	cal := func(t *testing.T, sched, tz string) Calendar {
		t.Helper()
		s, ok := scheds[sched]
		if !ok {
			t.Fatalf("unknown schedule %q", sched)
		}
		return Calendar{Schedule: s, Loc: zone(t, tz)}
	}
	type rangeIn struct {
		Schedule, TZ string
		From, To     time.Time
	}
	type siteIn struct {
		TZ string
		At time.Time
	}

	testvec.Run(t, module, map[string]testvec.Handler{
		"shiftAtIn": func(t *testing.T, in, out json.RawMessage) {
			var i struct {
				Schedule, TZ string
				At           time.Time
			}
			var want infoOut
			testvec.Decode(t, in, &i)
			testvec.Decode(t, out, &want)
			sameInfo(t, want, cal(t, i.Schedule, i.TZ).At(i.At))
		},
		"shiftByDateIn": func(t *testing.T, in, out json.RawMessage) {
			var i struct {
				Schedule, TZ, Date string
				Code               Code
			}
			testvec.Decode(t, in, &i)
			got, err := cal(t, i.Schedule, i.TZ).ByDate(i.Date, i.Code)
			if wantErr(t, out, err) {
				return
			}
			var want infoOut
			testvec.Decode(t, out, &want)
			sameInfo(t, want, got)
		},
		"productionDayIn": func(t *testing.T, in, out json.RawMessage) {
			var i struct{ Schedule, TZ, Date string }
			testvec.Decode(t, in, &i)
			start, end, err := cal(t, i.Schedule, i.TZ).ProductionDay(i.Date)
			if wantErr(t, out, err) {
				return
			}
			var want struct{ Start, End time.Time }
			testvec.Decode(t, out, &want)
			sameTime(t, "start", want.Start, start)
			sameTime(t, "end", want.End, end)
		},
		"productionDaysBetween": func(t *testing.T, in, out json.RawMessage) {
			var i rangeIn
			testvec.Decode(t, in, &i)
			got, err := cal(t, i.Schedule, i.TZ).ProductionDaysBetween(i.From, i.To)
			if wantErr(t, out, err) {
				return
			}
			var want []struct {
				Date       string
				Start, End time.Time
			}
			testvec.Decode(t, out, &want)
			if len(got) != len(want) {
				t.Fatalf("got %d days %+v, want %d", len(got), got, len(want))
			}
			for k, w := range want {
				if got[k].Date != w.Date {
					t.Errorf("[%d] date: got %s, want %s", k, got[k].Date, w.Date)
				}
				sameTime(t, "start", w.Start, got[k].Start)
				sameTime(t, "end", w.End, got[k].End)
			}
		},
		"shiftsBetween": func(t *testing.T, in, out json.RawMessage) {
			var i rangeIn
			var want []infoOut
			testvec.Decode(t, in, &i)
			testvec.Decode(t, out, &want)
			got := cal(t, i.Schedule, i.TZ).Between(i.From, i.To)
			if len(got) != len(want) {
				t.Fatalf("got %d shifts %+v, want %d", len(got), got, len(want))
			}
			for k := range want {
				sameInfo(t, want[k], got[k])
			}
		},
		"scheduleStatus": func(t *testing.T, in, out json.RawMessage) {
			var i struct {
				Schedule string
				Now      time.Time
			}
			testvec.Decode(t, in, &i)
			st := scheds[i.Schedule].StatusAt(i.Now)
			wire := func(v *Version) *VersionWire {
				if v == nil {
					return nil
				}
				w := v.Wire()
				return &w
			}
			sameJSON(t, out, map[string]any{
				"active":       st.Active.Wire(),
				"inTransition": wire(st.InTransition),
				"scheduled":    wire(st.Scheduled),
			})
		},
		"trimSchedule": func(t *testing.T, in, out json.RawMessage) {
			var i struct {
				Schedule string
				At       time.Time
			}
			testvec.Decode(t, in, &i)
			sameJSON(t, out, scheds[i.Schedule].Trim(i.At).Wire())
		},
		"siteDate": func(t *testing.T, in, out json.RawMessage) {
			var i siteIn
			var want string
			testvec.Decode(t, in, &i)
			testvec.Decode(t, out, &want)
			if got := SiteDate(i.At, zone(t, i.TZ)); got != want {
				t.Errorf("got %s, want %s", got, want)
			}
		},
		"startOfSiteDay": func(t *testing.T, in, out json.RawMessage) {
			var i siteIn
			var want time.Time
			testvec.Decode(t, in, &i)
			testvec.Decode(t, out, &want)
			sameTime(t, "startOfSiteDay", want, StartOfSiteDay(i.At, zone(t, i.TZ)))
		},
		"siteMinuteOfDay": func(t *testing.T, in, out json.RawMessage) {
			var i siteIn
			var want int
			testvec.Decode(t, in, &i)
			testvec.Decode(t, out, &want)
			if got := siteMinuteOfDay(i.At, zone(t, i.TZ)); got != want {
				t.Errorf("got %d, want %d", got, want)
			}
		},
		"plusDays": func(t *testing.T, in, out json.RawMessage) {
			var i struct {
				Date string
				Days int
			}
			var want string
			testvec.Decode(t, in, &i)
			testvec.Decode(t, out, &want)
			if got := PlusDays(i.Date, i.Days); got != want {
				t.Errorf("got %s, want %s", got, want)
			}
		},
		"scheduleToWire": func(t *testing.T, in, out json.RawMessage) {
			var i struct{ Schedule string }
			testvec.Decode(t, in, &i)
			sameJSON(t, out, scheds[i.Schedule].Wire())
		},
	})
}

// Postgres `time` as text is HH:MM:SS; JS split(':') reads the first two parts.
func TestAtLocalIgnoresSeconds(t *testing.T) {
	got := atLocal(time.UTC, "2026-11-05", "06:30:00", 0)
	if want := time.Date(2026, 11, 5, 6, 30, 0, 0, time.UTC); !got.Equal(want) {
		t.Errorf("got %s, want %s", got, want)
	}
}

// DS and NS at the same hour give a zero-length shift; Between must still stop.
func TestBetweenStopsOnEmptyShift(t *testing.T) {
	c, err := NewCalendar(Schedule{{EffectiveFrom: Origin, DSStart: "06:00", NSStart: "06:00"}}, zone(t, "Asia/Makassar"))
	if err != nil {
		t.Fatal(err)
	}
	from := time.Date(2026, 11, 5, 0, 0, 0, 0, time.UTC)
	if got := c.Between(from, from.Add(48*time.Hour)); len(got) != 1 {
		t.Errorf("got %d shifts %+v, want 1", len(got), got)
	}
}

func TestNewCalendarNeedsZone(t *testing.T) {
	if _, err := NewCalendar(InitialSchedule, nil); err == nil {
		t.Error("NewCalendar(nil zone): want error")
	}
}

// JS Date holds milliseconds, Postgres microseconds: sub-ms input must land where the ms value lands.
func TestAtTruncatesToMillis(t *testing.T) {
	c := Calendar{Schedule: InitialSchedule, Loc: zone(t, "Asia/Makassar")}
	ms := c.At(time.Date(2026, 11, 5, 9, 59, 59, 999_000_000, time.UTC))
	us := c.At(time.Date(2026, 11, 5, 9, 59, 59, 999_999_000, time.UTC))
	if us != ms || us.Code != DS || us.ShiftDate != "2026-11-05" {
		t.Errorf("59.999999: got %+v, want %+v (DS 2026-11-05)", us, ms)
	}
	if ns := c.At(time.Date(2026, 11, 5, 10, 0, 0, 0, time.UTC)); ns.Code != NS {
		t.Errorf("10:00:00.000000: got %s, want NS", ns.Code)
	}
}

func TestInfoMarshalJSONIsJSCompatible(t *testing.T) {
	// 3 ms digits and Z even when the time carries a zone and nanoseconds, like JS Date#toISOString
	loc := time.FixedZone("WITA", 8*3600)
	i := Info{
		Code: DS, Name: Names[DS], ShiftDate: "2026-12-03",
		Start: time.Date(2026, 12, 3, 6, 0, 0, 0, loc), End: time.Date(2026, 12, 3, 18, 0, 0, 123456789, loc),
	}
	got, err := json.Marshal(i)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"code":"DS","name":"Shift Siang","shiftDate":"2026-12-03","start":"2026-12-02T22:00:00.000Z","end":"2026-12-03T10:00:00.123Z"}`
	if string(got) != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestEmptyScheduleFallsBackToInitial(t *testing.T) {
	at := time.Date(2026, 12, 3, 1, 0, 0, 0, time.UTC)
	var empty Schedule
	if got, want := empty.StatusAt(at), InitialSchedule.StatusAt(at); got.Active != want.Active || got.InTransition != nil || got.Scheduled != nil {
		t.Errorf("StatusAt = %+v, want %+v", got, want)
	}
	if got := empty.Trim(at); len(got) != 1 || got[0].DSStart != InitialSchedule[0].DSStart || !got[0].EffectiveFrom.Equal(Origin) {
		t.Errorf("Trim = %+v, want the initial schedule", got)
	}
}

// Port of packages/domain/src/session.test.ts "tabletShift" and "sessionExpiresAt: akhir shift berikutnya + 2 jam".
func TestTabletShiftAndSessionExpiry(t *testing.T) {
	c, err := NewCalendar(InitialSchedule, zone(t, "Asia/Makassar"))
	if err != nil {
		t.Fatal(err)
	}
	at := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for now, want := range map[string]string{
		"2026-11-06T21:30:00Z": "2026-11-07|DS", // login 05.30 WITA for the day shift
		"2026-11-07T09:59:00Z": "2026-11-07|DS",
		"2026-11-07T10:01:00Z": "2026-11-07|NS",
		"2026-11-07T21:59:00Z": "2026-11-07|NS",
		"2026-11-07T22:01:00Z": "2026-11-08|DS",
	} {
		s, err := c.TabletShift("2026-11-07", DS, at(now))
		if got := s.ShiftDate + "|" + string(s.Code); err != nil || got != want {
			t.Errorf("TabletShift at %s = %s, %v; want %s", now, got, err, want)
		}
	}
	for code, want := range map[Code]string{DS: "2026-11-08T00:00:00Z", NS: "2026-11-08T12:00:00Z"} {
		if got, err := c.SessionExpiresAt("2026-11-07", code); err != nil || !got.Equal(at(want)) {
			t.Errorf("SessionExpiresAt %s = %s, %v; want %s", code, got, err, want)
		}
	}
}
