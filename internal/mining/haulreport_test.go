package mining

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/perspective-team/fms-be/internal/shift"
	"github.com/perspective-team/fms-be/internal/testvec"
)

const haulModule = "haul-report"

func haulCalendar(t *testing.T, name, tz string) shift.Calendar {
	t.Helper()
	var wire []shift.VersionWire
	testvec.Fixture(t, haulModule, name, &wire)
	at := func(s *string) *time.Time {
		if s == nil {
			return nil
		}
		v, err := time.Parse(time.RFC3339, *s)
		if err != nil {
			t.Fatal(err)
		}
		return &v
	}
	var sched shift.Schedule
	for _, w := range wire {
		v := shift.Version{
			EffectiveFrom: shift.Origin, TransitionStart: at(w.TransitionStart),
			DSStart: w.DSStart, NSStart: w.NSStart, DSIshomaStart: w.DSIshomaStart, NSIshomaStart: w.NSIshomaStart,
		}
		if e := at(w.EffectiveFrom); e != nil {
			v.EffectiveFrom = *e
		}
		sched = append(sched, v)
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		t.Fatal(err)
	}
	return shift.Calendar{Schedule: sched, Loc: loc}
}

func TestHaulReportVectors(t *testing.T) {
	testvec.Run(t, haulModule, map[string]testvec.Handler{
		"plan": func(t *testing.T, in, out json.RawMessage) {
			var i struct {
				Schedule, TZ string
				From, To     time.Time
				WindowMin    int
				Plans        []HaulPlan
			}
			testvec.Decode(t, in, &i)
			slots, err := PlanSlots(haulCalendar(t, i.Schedule, i.TZ), i.From, i.To, i.WindowMin)
			if msg, ok := testvec.Throws(out); ok { // a schedule that does not fit the zone
				if err == nil || err.Error() != msg {
					t.Errorf("error %v, want %q", err, msg)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			const iso = "2006-01-02T15:04:05.000Z"
			gotSlots, shares := []map[string]any{}, []float64{}
			for _, s := range slots {
				gotSlots = append(gotSlots, map[string]any{
					"start": s.Start.UTC().Format(iso), "end": s.End.UTC().Format(iso), "date": s.Date, "share": s.Share,
				})
				shares = append(shares, s.ShareIn(i.From, i.To))
			}
			match(t, out, map[string]any{
				"slots": gotSlots, "shares": shares,
				"productionTon": PlanIn(i.Plans, PlanProduction, slots, i.From, i.To),
				"fuelL":         PlanIn(i.Plans, PlanFuel, slots, i.From, i.To),
				"ewhH":          PlanIn(i.Plans, PlanEWH, slots, i.From, i.To),
				"fuelRatio":     PlanFuelRatio(i.Plans, slots, i.From, i.To),
			})
		},
		"haulWeights": func(t *testing.T, in, out json.RawMessage) {
			var i struct {
				Group string
				Trips []HaulTrips
				Units []HaulUnit
			}
			testvec.Decode(t, in, &i)
			got := [][]any{}
			for _, w := range HaulWeights(i.Group, i.Trips, i.Units) {
				got = append(got, []any{w.UnitID, w.Weight})
			}
			match(t, out, got)
		},
	})
}
