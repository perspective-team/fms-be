package mining

import (
	"time"

	"github.com/perspective-team/fms-be/internal/shift"
)

// Haul groups (HAUL_GROUPS of @fms/shared).
const (
	HaulInternal = "internal"
	HaulExternal = "external"
)

// HaulPlan is the part of a monthly haul plan the report math reads. Month is YYYY-MM.
type HaulPlan struct {
	Group         string   `json:"group"`
	Month         string   `json:"month"`
	ProductionTon float64  `json:"productionTon"`
	FuelL         *float64 `json:"fuelL"`
	FuelRatio     *float64 `json:"fuelRatio"`
	EwhH          *float64 `json:"ewhH"`
}

// PlanProduction, PlanFuel and PlanEWH are the metrics of PlanIn (old PlanMetric).
func PlanProduction(p HaulPlan) *float64 { return &p.ProductionTon }

// PlanFuel is the metric fuelL.
func PlanFuel(p HaulPlan) *float64 { return p.FuelL }

// PlanEWH is the metric ewhH.
func PlanEWH(p HaulPlan) *float64 { return p.EwhH }

// PlanSlot is one hour of a production day. Share is the part of the plan of its month (0 in the rest hour).
type PlanSlot struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
	Date  string    `json:"date"`
	Share float64   `json:"share"`
}

const monthLen = len("2026-12")

func daysInMonth(date string) float64 {
	d, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return 0 // unreachable: production days carry real dates
	}
	return float64(time.Date(d.Year(), d.Month()+1, 0, 0, 0, 0, 0, time.UTC).Day())
}

// PlanSlots lists the hours of every production day overlapping [from, to): the plan of the month is spread evenly
// over its days, then over the working hours of the day. The hour in the middle of each ISHOMA window has no plan.
func PlanSlots(cal shift.Calendar, from, to time.Time, ishomaWindowMin int) ([]PlanSlot, error) {
	days, err := cal.ProductionDaysBetween(from, to)
	if err != nil {
		return nil, err
	}
	out := []PlanSlot{}
	for _, day := range days {
		var twiceMid []int64 // start + end of each window, twice its middle, so it stays a whole number
		if ishomaWindowMin > 0 {
			for _, s := range cal.Between(day.Start, day.End) {
				if a, b, ok := cal.IshomaWindow(s, ishomaWindowMin); ok {
					twiceMid = append(twiceMid, a.UnixMilli()+b.UnixMilli())
				}
			}
		}
		first, work := len(out), int64(0)
		for t := day.Start; t.Before(day.End); t = t.Add(time.Hour) {
			end := t.Add(time.Hour)
			if end.After(day.End) {
				end = day.End
			}
			rest := false
			for _, m := range twiceMid {
				rest = rest || (m >= t.UnixMilli()*2 && m < end.UnixMilli()*2)
			}
			s := PlanSlot{Start: t, End: end, Date: day.Date, Share: 1}
			if rest {
				s.Share = 0
			} else {
				work += end.Sub(t).Milliseconds()
			}
			out = append(out, s)
		}
		perMs := 0.0
		if work > 0 {
			perMs = 1 / daysInMonth(day.Date) / float64(work)
		}
		for i := first; i < len(out); i++ {
			if s := &out[i]; s.Share > 0 {
				s.Share = float64(s.End.Sub(s.Start).Milliseconds()) * perMs
			}
		}
	}
	return out, nil
}

// ShareIn is the share of the slot inside [from, to): the running hour counts in part (old slotShareIn).
func (s PlanSlot) ShareIn(from, to time.Time) float64 {
	in := min(s.End.UnixMilli(), to.UnixMilli()) - max(s.Start.UnixMilli(), from.UnixMilli())
	if in <= 0 {
		return 0
	}
	return s.Share * (float64(in) / float64(s.End.Sub(s.Start).Milliseconds()))
}

func byMonth(plans []HaulPlan) map[string]HaulPlan {
	m := make(map[string]HaulPlan, len(plans))
	for _, p := range plans {
		m[p.Month] = p
	}
	return m
}

// PlanIn is the plan of one metric in [from, to), nil when a month in the range has no plan (no guessing).
func PlanIn(plans []HaulPlan, metric func(HaulPlan) *float64, slots []PlanSlot, from, to time.Time) *float64 {
	months, sum := byMonth(plans), 0.0
	for _, s := range slots {
		share := s.ShareIn(from, to)
		if share == 0 {
			continue
		}
		p, ok := months[s.Date[:monthLen]]
		if !ok {
			return nil
		}
		v := metric(p)
		if v == nil {
			return nil
		}
		sum += float64(*v * share)
	}
	return &sum
}

// PlanFuelRatio is the planned liters per ton km in [from, to): total liters over total ton km.
func PlanFuelRatio(plans []HaulPlan, slots []PlanSlot, from, to time.Time) *float64 {
	months := byMonth(plans)
	liter, tonKm := 0.0, 0.0
	for _, s := range slots {
		share := s.ShareIn(from, to)
		if share == 0 {
			continue
		}
		p := months[s.Date[:monthLen]]
		if p.FuelL == nil || *p.FuelL == 0 || p.FuelRatio == nil || *p.FuelRatio == 0 {
			return nil
		}
		liter += float64(*p.FuelL * share)
		tonKm += float64((*p.FuelL / *p.FuelRatio) * share)
	}
	return ratio(liter, tonKm)
}

// HaulTrips is the distance a truck hauled for one group ("" is a trip of no group).
type HaulTrips struct {
	UnitID    string  `json:"unitId"`
	Group     string  `json:"group"`
	DistanceM float64 `json:"distanceM"`
}

// HaulUnit is a unit with the group of its fleet or its own ("" none).
type HaulUnit struct {
	UnitID string `json:"unitId"`
	Group  string `json:"group"`
}

// HaulWeight is the part (above 0, at most 1) of a unit's time and fuel that belongs to a group.
type HaulWeight struct {
	UnitID string
	Weight float64
}

// HaulWeights splits the units over a group by hauled distance: one truck can haul for both groups in a period. A unit
// without trips follows its own group. The result keeps the order of units.
func HaulWeights(group string, trips []HaulTrips, units []HaulUnit) []HaulWeight {
	all, own := map[string]float64{}, map[string]float64{}
	for _, t := range trips {
		d := max(1, t.DistanceM) // distance 0 (lost GPS) still counts a little, or the truck would disappear
		all[t.UnitID] += d
		if t.Group == group {
			own[t.UnitID] += d
		}
	}
	out := []HaulWeight{}
	for _, u := range units {
		w := 0.0
		if total := all[u.UnitID]; total > 0 {
			w = own[u.UnitID] / total
		} else if u.Group == group {
			w = 1
		}
		if w > 0 {
			out = append(out, HaulWeight{u.UnitID, w})
		}
	}
	return out
}
