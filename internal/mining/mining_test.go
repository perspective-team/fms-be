package mining

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/perspective-team/fms-be/internal/testvec"
)

func TestVectors(t *testing.T) {
	testvec.Run(t, "mining", map[string]testvec.Handler{
		"constants":             vecConstants,
		"computeTimeModel":      vecComputeTimeModel,
		"sumStatusSeconds":      vecSumStatusSeconds,
		"engineSecondsBetween":  vecEngineSecondsBetween,
		"refuelDeviationPct":    vecRefuelDeviationPct,
		"fuelRatio":             vecFuelRatio,
		"fuelRateLph":           vecFuelRateLph,
		"overspeedSeverity":     vecOverspeedSeverity,
		"safetyScore":           vecSafetyScore,
		"isRain":                vecIsRain,
		"rainWindows":           vecRainWindows,
		"rainSeconds":           vecRainSeconds,
		"effectiveWorkingHours": vecEffectiveWorkingHours,
		"prodPerWorkHour":       vecProdPerWorkHour,
		"unitReliability":       vecUnitReliability,
		"matchFactor":           vecParams(MatchFactor),
		"queueMinPerCycle":      vecParams(QueueMinPerCycle),
		"loaderHangMinPerCycle": vecParams(LoaderHangMinPerCycle),
		"productivityPerHour":   vecProductivityPerHour,
		"fleetFigures":          vecFleetFigures,
		"isOutOfService":        vecIsOutOfService,
		"splitWorkingTrucks":    vecSplitWorkingTrucks,
		"suggestRebalance":      vecSuggestRebalance,
		"pareto":                vecPareto,
		"improvement":           vecImprovement,
		"hourSlotLabels":        vecHourSlotLabels,
		"perHourSlots":          vecPerHourSlots,
	})
}

// match compares got with the expected JSON after both pass through the same Go encoder, so floats
// are compared bit for bit (same bits print the same, -0 prints "-0"). Times are not compared here:
// Go and JS print them differently.
func match(t *testing.T, out json.RawMessage, got any) {
	t.Helper()
	g, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("marshal got: %v", err)
	}
	if want, have := canon(t, out), canon(t, g); want != have {
		t.Errorf("got  %s\nwant %s", have, want)
	}
}

func canon(t *testing.T, raw []byte) string {
	t.Helper()
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("canon %s: %v", raw, err)
	}
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("canon: %v", err)
	}
	return string(b)
}

func exactOut(t *testing.T, out json.RawMessage, got float64) {
	t.Helper()
	var want testvec.Num
	testvec.Decode(t, out, &want)
	testvec.Exact(t, "result", float64(want), got)
}

func vecConstants(t *testing.T, in, out json.RawMessage) {
	testvec.Decode(t, in, &struct{}{})
	match(t, out, map[string]any{
		"JOB_EFF":                 JobEff,
		"MF_BAND":                 MFBand,
		"OVERSPEED_LABEL":         OverspeedLabel,
		"DEFAULT_OVERSPEED_RULES": DefaultOverspeedRules,
	})
}

func vecComputeTimeModel(t *testing.T, in, out json.RawMessage) {
	var i struct {
		S            StatusSeconds
		RainStandbyS *float64
	}
	testvec.Decode(t, in, &i)
	rain := 0.0 // TS default argument
	if i.RainStandbyS != nil {
		rain = *i.RainStandbyS
	}
	match(t, out, ComputeTimeModel(i.S, rain))
}

func vecSumStatusSeconds(t *testing.T, in, out json.RawMessage) {
	var i struct{ List []StatusSeconds }
	testvec.Decode(t, in, &i)
	match(t, out, SumStatusSeconds(i.List))
}

func vecEngineSecondsBetween(t *testing.T, in, out json.RawMessage) {
	var i struct {
		PrevTs, Ts int64
		Ignition   bool
		MaxGapS    *float64
	}
	testvec.Decode(t, in, &i)
	gap := float64(DefaultMaxGapS)
	if i.MaxGapS != nil {
		gap = *i.MaxGapS
	}
	exactOut(t, out, EngineSecondsBetween(i.PrevTs, i.Ts, i.Ignition, gap))
}

func vecRefuelDeviationPct(t *testing.T, in, out json.RawMessage) {
	var i struct{ RefuelLiters, ConsumedLiters float64 }
	testvec.Decode(t, in, &i)
	match(t, out, RefuelDeviationPct(i.RefuelLiters, i.ConsumedLiters))
}

func vecFuelRatio(t *testing.T, in, out json.RawMessage) {
	var i struct{ Liters, Volume float64 }
	testvec.Decode(t, in, &i)
	match(t, out, FuelRatio(i.Liters, i.Volume))
}

func vecFuelRateLph(t *testing.T, in, out json.RawMessage) {
	var i struct{ UsedLiters, EngineSeconds float64 }
	testvec.Decode(t, in, &i)
	match(t, out, FuelRateLph(i.UsedLiters, i.EngineSeconds))
}

func vecOverspeedSeverity(t *testing.T, in, out json.RawMessage) {
	var i struct {
		PeakKmh, LimitKmh float64
		Rules             *OverspeedRules
	}
	testvec.Decode(t, in, &i)
	r := DefaultOverspeedRules
	if i.Rules != nil {
		r = *i.Rules
	}
	match(t, out, OverspeedSeverity(i.PeakKmh, i.LimitKmh, r))
}

func vecSafetyScore(t *testing.T, in, out json.RawMessage) {
	var i struct {
		Counts    SeverityCounts
		WorkHours float64
	}
	testvec.Decode(t, in, &i)
	match(t, out, SafetyScore(i.Counts, i.WorkHours))
}

func vecIsRain(t *testing.T, in, out json.RawMessage) {
	var i struct{ Condition string }
	testvec.Decode(t, in, &i)
	match(t, out, IsRain(i.Condition))
}

type rainIn struct {
	Spans    []WeatherSpan
	From, To time.Time
}

func vecRainWindows(t *testing.T, in, out json.RawMessage) {
	var i rainIn
	var want []Window
	testvec.Decode(t, in, &i)
	testvec.Decode(t, out, &want)
	got := RainWindows(i.Spans, i.From, i.To)
	if len(got) != len(want) {
		t.Fatalf("got %d windows %v, want %d %v", len(got), got, len(want), want)
	}
	for k := range want {
		if !got[k].From.Equal(want[k].From) || !got[k].To.Equal(want[k].To) {
			t.Errorf("window %d: got %v, want %v", k, got[k], want[k])
		}
	}
}

func vecRainSeconds(t *testing.T, in, out json.RawMessage) {
	var i rainIn
	testvec.Decode(t, in, &i)
	exactOut(t, out, RainSeconds(i.Spans, i.From, i.To))
}

func vecEffectiveWorkingHours(t *testing.T, in, out json.RawMessage) {
	var i struct{ ElapsedS, RainS float64 }
	testvec.Decode(t, in, &i)
	exactOut(t, out, EffectiveWorkingHours(i.ElapsedS, i.RainS))
}

func vecProdPerWorkHour(t *testing.T, in, out json.RawMessage) {
	var i struct{ Volume, WorkH float64 }
	testvec.Decode(t, in, &i)
	exactOut(t, out, ProdPerWorkHour(i.Volume, i.WorkH))
}

func vecUnitReliability(t *testing.T, in, out json.RawMessage) {
	var i struct {
		WorkS   float64
		Repairs []RepairSpan
	}
	testvec.Decode(t, in, &i)
	match(t, out, UnitReliability(i.WorkS, i.Repairs))
}

// vecParams covers the FleetLoadParams -> number functions; their results can be Infinity or NaN.
func vecParams(f func(FleetLoadParams) float64) testvec.Handler {
	return func(t *testing.T, in, out json.RawMessage) {
		var i struct{ P FleetLoadParams }
		testvec.Decode(t, in, &i)
		exactOut(t, out, f(i.P))
	}
}

func vecProductivityPerHour(t *testing.T, in, out json.RawMessage) {
	var i struct {
		P      FleetLoadParams
		JobEff *float64
	}
	testvec.Decode(t, in, &i)
	eff := JobEff
	if i.JobEff != nil {
		eff = *i.JobEff
	}
	exactOut(t, out, ProductivityPerHour(i.P, eff))
}

func vecFleetFigures(t *testing.T, in, out json.RawMessage) {
	var i struct{ P FleetLoadParams }
	var want numFigures
	testvec.Decode(t, in, &i)
	testvec.Decode(t, out, &want)
	want.check(t, "figures", Figures(i.P))
}

func vecIsOutOfService(t *testing.T, in, out json.RawMessage) {
	var i struct{ St UnitStatus }
	testvec.Decode(t, in, &i)
	match(t, out, IsOutOfService(i.St))
}

func vecSplitWorkingTrucks(t *testing.T, in, out json.RawMessage) {
	var i struct {
		IDs      []string
		Statuses map[string]UnitStatus
	}
	testvec.Decode(t, in, &i)
	working, outIDs := SplitWorkingTrucks(i.IDs, func(id string) UnitStatus { return i.Statuses[id] })
	match(t, out, map[string][]string{"working": working, "out": outIDs})
}

func vecSuggestRebalance(t *testing.T, in, out json.RawMessage) {
	var i struct {
		Fleets []FleetSnapshot
		Opts   json.RawMessage
	}
	testvec.Decode(t, in, &i)
	o := DefaultRebalanceOptions
	if string(i.Opts) != "null" {
		testvec.Decode(t, i.Opts, &o) // fields the case leaves out keep the TS defaults
	}
	// Figures can be Infinity (loaders 0), which JSON cannot carry, so compare field by field.
	type pair struct{ From, To numFigures }
	var want *struct {
		FromFleetID, ToFleetID string
		UnitIDs                []string
		Before, After          pair
		GainPerHour            testvec.Num
	}
	testvec.Decode(t, out, &want)
	got := SuggestRebalance(i.Fleets, o)
	if want == nil || got == nil {
		if (want == nil) != (got == nil) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
		return
	}
	if got.FromFleetID != want.FromFleetID || got.ToFleetID != want.ToFleetID ||
		!slices.Equal(got.UnitIDs, want.UnitIDs) {
		t.Errorf("got %s->%s %v, want %s->%s %v", got.FromFleetID, got.ToFleetID, got.UnitIDs,
			want.FromFleetID, want.ToFleetID, want.UnitIDs)
	}
	want.Before.From.check(t, "before.from", got.Before.From)
	want.Before.To.check(t, "before.to", got.Before.To)
	want.After.From.check(t, "after.from", got.After.From)
	want.After.To.check(t, "after.to", got.After.To)
	testvec.Exact(t, "gainPerHour", float64(want.GainPerHour), got.GainPerHour)
}

type numFigures struct{ MF, ProdPerHour, QueueMin, HangMin testvec.Num }

func (w numFigures) check(t *testing.T, field string, got FleetFigures) {
	t.Helper()
	testvec.Exact(t, field+".mf", float64(w.MF), got.MF)
	testvec.Exact(t, field+".prodPerHour", float64(w.ProdPerHour), got.ProdPerHour)
	testvec.Exact(t, field+".queueMin", float64(w.QueueMin), got.QueueMin)
	testvec.Exact(t, field+".hangMin", float64(w.HangMin), got.HangMin)
}

func vecPareto(t *testing.T, in, out json.RawMessage) {
	var i struct {
		Items      []ParetoInput
		Max        int
		OtherLabel string
	}
	testvec.Decode(t, in, &i)
	match(t, out, Pareto(i.Items, i.Max, i.OtherLabel))
}

func vecImprovement(t *testing.T, in, out json.RawMessage) {
	var i struct{ BaselineH, BaselineWindowH, AfterH, AfterWindowH float64 }
	testvec.Decode(t, in, &i)
	match(t, out, ComputeImprovement(i.BaselineH, i.BaselineWindowH, i.AfterH, i.AfterWindowH))
}

func vecHourSlotLabels(t *testing.T, in, out json.RawMessage) {
	var i struct {
		TZ         string
		ShiftStart time.Time
		Slots      int
	}
	testvec.Decode(t, in, &i)
	loc, err := time.LoadLocation(i.TZ)
	if err != nil {
		t.Fatal(err)
	}
	match(t, out, HourSlotLabels(loc, i.ShiftStart, i.Slots))
}

func vecPerHourSlots(t *testing.T, in, out json.RawMessage) {
	var i struct {
		Rows        []SlotRow
		ShiftStarts []time.Time
		Slots       int
		To          time.Time
	}
	testvec.Decode(t, in, &i)
	match(t, out, PerHourSlots(i.Rows, i.ShiftStarts, i.Slots, i.To))
}
