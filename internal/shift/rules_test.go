package shift

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/perspective-team/fms-be/internal/testvec"
)

const rulesModule = "shift-rules"

func loadRuleSchedules(t *testing.T) map[string]Schedule {
	t.Helper()
	out := map[string]Schedule{}
	for _, name := range []string{"INITIAL", "SA", "SB", "SC", "SD", "SINGLE_EARLY", "SINGLE_LATE"} {
		var w []VersionWire
		testvec.Fixture(t, rulesModule, name, &w)
		s := Schedule{}
		for _, x := range w {
			s = append(s, fromWire(t, x))
		}
		out[name] = s
	}
	return out
}

func sameBool(t *testing.T, field string, want, got bool) {
	t.Helper()
	if got != want {
		t.Errorf("%s: got %v, want %v", field, got, want)
	}
}

func samePlan(t *testing.T, out json.RawMessage, got Plan) {
	t.Helper()
	var want struct {
		OK      bool
		Version *struct {
			EffectiveFrom, TransitionStart                 time.Time
			DSStart, NSStart, DSIshomaStart, NSIshomaStart string
		}
		Transition        *infoOut
		ReplacesScheduled bool
		Code              PlanErrorCode
		Field             *string
		Message           string
	}
	testvec.Decode(t, out, &want)
	if got.OK != want.OK {
		t.Fatalf("ok: got %+v, want ok=%v code=%s", got, want.OK, want.Code)
	}
	if !want.OK {
		wantField := "" // null field
		if want.Field != nil {
			wantField = *want.Field
		}
		if got.Code != want.Code || got.Field != wantField || got.Message != want.Message {
			t.Errorf("got %s/%q/%q, want %s/%q/%q", got.Code, got.Field, got.Message, want.Code, wantField, want.Message)
		}
		return
	}
	v, w := got.Version, want.Version
	sameTime(t, "effectiveFrom", w.EffectiveFrom, v.EffectiveFrom)
	if v.TransitionStart == nil {
		t.Fatal("transitionStart: got nil")
	}
	sameTime(t, "transitionStart", w.TransitionStart, *v.TransitionStart)
	if v.DSStart != w.DSStart || v.NSStart != w.NSStart || v.DSIshomaStart != w.DSIshomaStart || v.NSIshomaStart != w.NSIshomaStart {
		t.Errorf("version hours: got %+v, want %+v", v, w)
	}
	sameInfo(t, *want.Transition, got.Transition)
	sameBool(t, "replacesScheduled", want.ReplacesScheduled, got.ReplacesScheduled)
}

func sameAttendance(t *testing.T, out json.RawMessage, got AttendanceResult) {
	t.Helper()
	var want struct {
		Status       AttendanceStatus
		LateMin      *int
		FirstLoginAt *time.Time
	}
	testvec.Decode(t, out, &want)
	if got.Status != want.Status {
		t.Errorf("status: got %s, want %s", got.Status, want.Status)
	}
	switch {
	case (got.LateMin == nil) != (want.LateMin == nil):
		t.Errorf("lateMin: got %v, want %v", got.LateMin, want.LateMin)
	case got.LateMin != nil && *got.LateMin != *want.LateMin:
		t.Errorf("lateMin: got %d, want %d", *got.LateMin, *want.LateMin)
	}
	switch {
	case (got.FirstLoginAt == nil) != (want.FirstLoginAt == nil):
		t.Errorf("firstLoginAt: got %v, want %v", got.FirstLoginAt, want.FirstLoginAt)
	case got.FirstLoginAt != nil:
		sameTime(t, "firstLoginAt", *want.FirstLoginAt, *got.FirstLoginAt)
	}
}

func TestShiftRulesVectors(t *testing.T) {
	scheds := loadRuleSchedules(t)
	cal := func(t *testing.T, sched, tz string) Calendar {
		t.Helper()
		s, ok := scheds[sched]
		if !ok {
			t.Fatalf("unknown schedule %q", sched)
		}
		c, err := NewCalendar(s, zone(t, tz))
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	type atIn struct {
		Schedule, TZ string
		At           time.Time
	}

	testvec.Run(t, rulesModule, map[string]testvec.Handler{
		"constants": func(t *testing.T, _, out json.RawMessage) {
			got := map[string]int{
				"stepMin": StepMin, "minH": MinH, "maxH": MaxH, "transitionMinH": TransitionMinH, "transitionMaxH": TransitionMaxH,
				"earlyLoginMin": EarlyLoginMin, "sessionTimeoutAfterShiftMin": SessionTimeoutAfterShiftMin,
				"tabletIdleMin": TabletIdleMin, "hmGapToleranceH": HMGapToleranceH, "lateGraceMin": LateGraceMin,
			}
			sameJSON(t, out, got)
		},
		"planMessages": func(t *testing.T, _, out json.RawMessage) {
			sameJSON(t, out, PlanMessages)
		},
		"planShiftChange": func(t *testing.T, in, out json.RawMessage) {
			var i struct {
				Schedule, TZ    string
				Now             time.Time
				Input           ChangeInput
				IshomaWindowMin int
			}
			testvec.Decode(t, in, &i)
			samePlan(t, out, cal(t, i.Schedule, i.TZ).PlanChange(i.Now, i.Input, i.IshomaWindowMin))
		},
		"crewOfShift": func(t *testing.T, in, out json.RawMessage) {
			var i struct{ Code Code }
			var want Crew
			testvec.Decode(t, in, &i)
			testvec.Decode(t, out, &want)
			if got := CrewOf(i.Code); got != want {
				t.Errorf("got %s, want %s", got, want)
			}
		},
		"inEarlyLoginWindow": func(t *testing.T, in, out json.RawMessage) {
			var i atIn
			var want bool
			testvec.Decode(t, in, &i)
			testvec.Decode(t, out, &want)
			sameBool(t, "early", want, cal(t, i.Schedule, i.TZ).InEarlyLoginWindow(i.At))
		},
		"sessionShiftFor": func(t *testing.T, in, out json.RawMessage) {
			var i struct {
				Schedule, TZ string
				At           time.Time
				OperatorCrew Crew
				CrewOf       map[Code]Crew
			}
			var want infoOut
			testvec.Decode(t, in, &i)
			testvec.Decode(t, out, &want)
			var crewOf func(Code) Crew
			if i.CrewOf != nil {
				crewOf = func(c Code) Crew { return i.CrewOf[c] }
			}
			sameInfo(t, want, cal(t, i.Schedule, i.TZ).SessionShiftFor(i.At, i.OperatorCrew, crewOf))
		},
		"checkHmEnd": func(t *testing.T, in, out json.RawMessage) {
			var i struct {
				HMEnd       float64
				HMStart     *float64
				WorkSeconds float64
			}
			var want struct {
				OK       bool
				Code     string
				Min      testvec.Num
				GapHours testvec.Num
				LargeGap bool
			}
			testvec.Decode(t, in, &i)
			testvec.Decode(t, out, &want)
			got := CheckHMEnd(i.HMEnd, i.HMStart, i.WorkSeconds)
			sameBool(t, "ok", want.OK, got.OK)
			if got.Code != want.Code {
				t.Errorf("code: got %q, want %q", got.Code, want.Code)
			}
			testvec.Exact(t, "min", float64(want.Min), got.Min)
			testvec.Exact(t, "gapHours", float64(want.GapHours), got.GapHours)
			sameBool(t, "largeGap", want.LargeGap, got.LargeGap)
		},
		"systemHm": func(t *testing.T, in, out json.RawMessage) {
			var i struct{ Values []*float64 }
			var want *float64
			testvec.Decode(t, in, &i)
			testvec.Decode(t, out, &want)
			got := SystemHM(i.Values...)
			if (got == nil) != (want == nil) {
				t.Fatalf("got %v, want %v", got, want)
			}
			if got != nil {
				testvec.Exact(t, "hm", *want, *got)
			}
		},
		"sessionTimedOut": func(t *testing.T, in, out json.RawMessage) {
			var i struct {
				ShiftEnd, SimNow time.Time
				LastSeenMs       *int64
				WallNowMs        int64
			}
			var want bool
			testvec.Decode(t, in, &i)
			testvec.Decode(t, out, &want)
			sameBool(t, "timedOut", want, SessionTimedOut(i.ShiftEnd, i.SimNow, i.LastSeenMs, i.WallNowMs))
		},
		"workWindowEnd": func(t *testing.T, in, out json.RawMessage) {
			var i struct {
				Reason     string
				LogoutAt   time.Time
				LastSeenAt *time.Time
			}
			var want time.Time
			testvec.Decode(t, in, &i)
			testvec.Decode(t, out, &want)
			sameTime(t, "end", want, WorkWindowEnd(i.Reason, i.LogoutAt, i.LastSeenAt))
		},
		"attendanceStatus": func(t *testing.T, in, out json.RawMessage) {
			var i struct {
				Scheduled                 bool
				Logins                    []time.Time
				ShiftStart, ShiftEnd, Now time.Time
			}
			testvec.Decode(t, in, &i)
			sameAttendance(t, out, AttendanceOf(i.Scheduled, i.Logins, i.ShiftStart, i.ShiftEnd, i.Now))
		},
		"attendanceTag": func(t *testing.T, in, out json.RawMessage) {
			var i struct {
				Scheduled                   bool
				ScheduledUnitID, UsedUnitID *string
				Spare                       bool
				OperatorCrew, ShiftCrew     Crew
			}
			var want *AttendanceTag
			testvec.Decode(t, in, &i)
			testvec.Decode(t, out, &want)
			got := TagOf(i.Scheduled, i.ScheduledUnitID, i.UsedUnitID, i.Spare, i.OperatorCrew, i.ShiftCrew)
			switch {
			case (got == nil) != (want == nil):
				t.Errorf("got %v, want %v", got, want)
			case got != nil && *got != *want:
				t.Errorf("got %s, want %s", *got, *want)
			}
		},
	})
}
