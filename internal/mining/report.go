package mining

import (
	"cmp"
	"fmt"
	"slices"
	"time"
)

const hoursPerDay = 24

// ParetoInput is one constraint category; Key is the problem key (bd:<category> / dc:<delay code>).
type ParetoInput struct {
	Label string  `json:"label"`
	Key   *string `json:"key,omitempty"`
	Hours float64 `json:"hours"`
}

// ParetoItem is one pareto bar; Key is nil on the merged "other" bar.
type ParetoItem struct {
	Label  string  `json:"label"`
	Key    *string `json:"key"`
	Hours  float64 `json:"hours"`
	CumPct float64 `json:"cumPct"`
}

// Pareto sorts categories by hours (desc, stable, zero and negative dropped). Above maxBars categories,
// the rest merges into one otherLabel bar at the end. CumPct is the cumulative share 0..1.
func Pareto(items []ParetoInput, maxBars int, otherLabel string) []ParetoItem {
	sorted := make([]ParetoInput, 0, len(items))
	for _, it := range items {
		if it.Hours > 0 {
			sorted = append(sorted, it)
		}
	}
	slices.SortStableFunc(sorted, func(a, b ParetoInput) int { return cmp.Compare(b.Hours, a.Hours) })
	top := sorted
	if len(sorted) > maxBars {
		end := maxBars - 1
		if end < 0 { // JS slice(0, negative) counts from the end
			end = max(len(sorted)+end, 0)
		}
		top = sorted[:end]
	}
	rest := 0.0
	for _, it := range sorted[len(top):] {
		rest += it.Hours
	}
	bars := slices.Clone(top)
	if rest > 0 {
		bars = append(bars, ParetoInput{Label: otherLabel, Hours: rest})
	}
	total := 0.0
	for _, b := range bars {
		total += b.Hours
	}
	out := make([]ParetoItem, 0, len(bars))
	cum := 0.0
	for _, b := range bars {
		cum += b.Hours
		pct := 0.0
		if total > 0 {
			pct = cum / total
		}
		out = append(out, ParetoItem{Label: b.Label, Key: b.Key, Hours: b.Hours, CumPct: pct})
	}
	return out
}

// Improvement compares constraint hours per 24 h before and after a corrective action.
type Improvement struct {
	BeforePerDay float64  `json:"beforePerDay"`
	AfterPerDay  *float64 `json:"afterPerDay"`
	DeltaPct     *float64 `json:"deltaPct"`
	Better       *bool    `json:"better"`
}

// ComputeImprovement is the TS improvement(): an after window under 1 h has no figures yet.
func ComputeImprovement(baselineH, baselineWindowH, afterH, afterWindowH float64) Improvement {
	r := Improvement{}
	if baselineWindowH > 0 {
		r.BeforePerDay = (baselineH / baselineWindowH) * hoursPerDay
	}
	if afterWindowH < 1 {
		return r
	}
	after := (afterH / afterWindowH) * hoursPerDay
	r.AfterPerDay = &after
	if r.BeforePerDay > 0 {
		d := (after - r.BeforePerDay) / r.BeforePerDay
		r.DeltaPct = &d
	}
	if after != r.BeforePerDay {
		b := after < r.BeforePerDay
		r.Better = &b
	}
	return r
}

// HourSlotLabels labels the shift's hours in loc: "06-07", "07-08", ...
func HourSlotLabels(loc *time.Location, shiftStart time.Time, slots int) []string {
	out := make([]string, 0, max(slots, 0))
	for i := range slots {
		a := shiftStart.Add(time.Duration(i) * time.Hour).In(loc).Hour()
		b := shiftStart.Add(time.Duration(i+1) * time.Hour).In(loc).Hour()
		out = append(out, fmt.Sprintf("%02d-%02d", a, b))
	}
	return out
}

// SlotRow is the volume of one hour slot of one shift.
type SlotRow struct {
	ShiftStart time.Time `json:"shiftStart"`
	Slot       int       `json:"slot"`
	Volume     float64   `json:"volume"`
}

// PerHourSlots is the mean volume per hour slot over the shifts whose slot ended by to (the running
// hour is left out). A slot not finished in any shift is nil.
func PerHourSlots(rows []SlotRow, shiftStarts []time.Time, slots int, to time.Time) []*float64 {
	toMs := to.UnixMilli()
	done := func(start time.Time, i int) bool { return start.UnixMilli()+int64(i+1)*msPerHour <= toMs }
	out := make([]*float64, 0, max(slots, 0))
	for i := range slots {
		n := 0
		for _, s := range shiftStarts {
			if done(s, i) {
				n++
			}
		}
		if n == 0 {
			out = append(out, nil)
			continue
		}
		sum := 0.0
		for _, r := range rows {
			if r.Slot == i && done(r.ShiftStart, i) {
				sum += r.Volume
			}
		}
		v := sum / float64(n)
		out = append(out, &v)
	}
	return out
}
