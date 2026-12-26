package mining

import (
	"cmp"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"

	"github.com/perspective-team/fms-be/internal/geo"
	"github.com/perspective-team/fms-be/internal/jsmath"
)

// Planning figures of a fleet from the road graph (packages/domain/src/fleet-plan.ts and the calibration half of
// loader-replacement.ts). Used by Setting fleet (preview and save) and by "Cari pengganti" (loader swap).

const (
	// EffSpeed is the acceleration, junction and passing factor of the plan speed.
	EffSpeed = 0.86
	// PlanHours is the effective hours per shift of the per-shift estimate (site.json `effective_hours_plan`).
	PlanHours = 9.5
	// minPlanKmh is the lowest plan speed.
	minPlanKmh = 8

	loadSetupSec     = 35 // seconds added to the passes of the loader: positioning
	dumpSetupSec     = 25 // seconds added to the dump time of the truck
	decimalBase      = 10
	gradeFlatPct     = 1.5
	gradeCapPct      = 10
	gradeRefPct      = 8
	metresPerKm      = 1000
	minutesPerHourFP = 60
	loaderIdleShare  = 0.2  // loader fuel share when there are no trucks
	loaderFuelBase   = 0.55 // loader fuel share at MF 0
	loaderFuelSlope  = 0.45
)

// TruckSpeedSpec is `equipment-models.json > speed` (km/h).
type TruckSpeedSpec struct {
	LoadedFlat    float64 `json:"loaded_flat"`
	LoadedUp8     float64 `json:"loaded_up8"`
	EmptyFlat     float64 `json:"empty_flat"`
	EmptyUp8      float64 `json:"empty_up8"`
	DownLoadedMax float64 `json:"down_loaded_max"`
	DownEmptyMax  float64 `json:"down_empty_max"`
}

// PlanStep is one segment of a route: length, speed limit and the grade in the travel direction (%).
type PlanStep struct {
	LengthM       float64 `json:"lengthM"`
	SpeedLimitKmh float64 `json:"speedLimitKmh"`
	GradePct      float64 `json:"gradePct"`
}

// PlanSteps is planSteps: the steps of directed edges. An edge that is not in the graph is an error (the old code threw
// "Edge X tidak ada di graf"). A stored grade of nil counts 0; a reverse trip flips its sign.
func PlanSteps(g *geo.RoadGraph, refs []geo.EdgeRef) ([]PlanStep, error) {
	out := make([]PlanStep, len(refs))
	for i, r := range refs {
		e, ok := g.Edge(r.Edge)
		if !ok {
			return nil, fmt.Errorf("Edge %s tidak ada di graf", r.Edge) //nolint:staticcheck // the old message, capitalised
		}
		grade := 0.0
		if e.GradePct != nil {
			grade = *e.GradePct
		}
		if r.Dir != geo.DirForward {
			grade = -grade
		}
		out[i] = PlanStep{LengthM: e.LengthM, SpeedLimitKmh: e.SpeedLimitKmh, GradePct: grade}
	}
	return out, nil
}

// PlanSpeedKmh is the plan speed of a truck on a grade (km/h), at least 8.
func PlanSpeedKmh(s TruckSpeedSpec, gradePct float64, loaded bool) float64 {
	flat, up8, downMax := s.EmptyFlat, s.EmptyUp8, s.DownEmptyMax
	if loaded {
		flat, up8, downMax = s.LoadedFlat, s.LoadedUp8, s.DownLoadedMax
	}
	v := flat
	switch {
	case gradePct > gradeFlatPct:
		v = flat - float64(float64((flat-up8)*math.Min(gradePct, gradeCapPct))/gradeRefPct)
	case gradePct < -gradeFlatPct:
		v = math.Min(flat, downMax)
	}
	return math.Max(v, minPlanKmh)
}

// TravelMinutes is the plan travel time of the steps (minutes).
func TravelMinutes(steps []PlanStep, s TruckSpeedSpec, loaded bool) float64 {
	t := 0.0
	for _, st := range steps {
		v := float64(math.Min(PlanSpeedKmh(s, st.GradePct, loaded), st.SpeedLimitKmh) * EffSpeed)
		t += float64((st.LengthM / metresPerKm / v) * minutesPerHourFP)
	}
	return t
}

// FleetCycleBase is the cycle of a fleet without queue.
type FleetCycleBase struct {
	Passes          float64 `json:"passes"`
	LoadMin         float64 `json:"loadMin"`
	HaulLoadedMin   float64 `json:"haulLoadedMin"`
	DumpMin         float64 `json:"dumpMin"`
	ReturnEmptyMin  float64 `json:"returnEmptyMin"`
	CycleMinNoQueue float64 `json:"cycleMinNoQueue"`
	HaulKm          float64 `json:"haulKm"`
}

// DefaultLoadMin is DEFAULT_LOAD_MIN: the load time per truck (minutes) of a front that has none set in the Site Editor.
const DefaultLoadMin = 3.5

// CycleBaseParams are the inputs of NewFleetCycleBase. LoadMin is the load time per truck of the front (minutes);
// Passes is only kept in the calibration history (a front fleet has 0, the old `passes ?? 0`).
type CycleBaseParams struct {
	LoadMin    float64        `json:"loadMin"`
	Passes     float64        `json:"passes,omitempty"`
	TruckDumpS float64        `json:"truckDumpS"`
	Speeds     TruckSpeedSpec `json:"speeds"`
	Haul       []PlanStep     `json:"haul"`
	Ret        []PlanStep     `json:"ret"`
}

// loadMinutes is the time to load one truck: the passes of the loader plus the set-up, in minutes.
func loadMinutes(passes, loaderCycleS float64) float64 {
	return (float64(passes*loaderCycleS) + loadSetupSec) / minutesPerHourFP
}

// NewFleetCycleBase is fleetCycleBase.
func NewFleetCycleBase(p CycleBaseParams) FleetCycleBase {
	loadMin := p.LoadMin
	haulLoaded := TravelMinutes(p.Haul, p.Speeds, true)
	returnEmpty := TravelMinutes(p.Ret, p.Speeds, false)
	dumpMin := (p.TruckDumpS + dumpSetupSec) / minutesPerHourFP
	km := 0.0
	for _, s := range p.Haul {
		km += s.LengthM
	}
	return FleetCycleBase{
		Passes: p.Passes, LoadMin: loadMin, HaulLoadedMin: haulLoaded, DumpMin: dumpMin, ReturnEmptyMin: returnEmpty,
		CycleMinNoQueue: loadMin + haulLoaded + dumpMin + returnEmpty,
		HaulKm:          km / metresPerKm,
	}
}

// FleetPlanFigures are the planning figures of a fleet for a number of trucks. FuelRatioEst nil is the old null.
type FleetPlanFigures struct {
	Trucks                 float64  `json:"trucks"`
	MF                     float64  `json:"mf"`
	ProductivityPerHour    float64  `json:"productivityPerHour"`
	PerShiftEst            float64  `json:"perShiftEst"`
	RitasePerTruckPerShift float64  `json:"ritasePerTruckPerShift"`
	QueueMin               float64  `json:"queueMin"`
	HangMin                float64  `json:"hangMin"`
	FuelRatioEst           *float64 `json:"fuelRatioEst"`
}

// PlanParams are the inputs of PlanFigures. Hours nil is PlanHours.
type PlanParams struct {
	Trucks           float64  `json:"trucks"`
	Payload          float64  `json:"payload"`
	TruckWorkingLph  float64  `json:"truckWorkingLph"`
	LoaderWorkingLph float64  `json:"loaderWorkingLph"`
	Hours            *float64 `json:"hours,omitempty"`
}

// PlanFigures is fleetPlanFigures.
func PlanFigures(base FleetCycleBase, p PlanParams) FleetPlanFigures {
	hours := PlanHours
	if p.Hours != nil {
		hours = *p.Hours
	}
	n := math.Max(0, p.Trucks)
	lp := FleetLoadParams{Trucks: n, LoadMin: base.LoadMin, CycleMinNoQueue: base.CycleMinNoQueue, Payload: p.Payload}
	mf := MatchFactor(lp)
	rate, queue, hang, ritase := 0.0, 0.0, 0.0, 0.0
	if n > 0 {
		rate = ProductivityPerHour(lp, JobEff)
		queue = QueueMinPerCycle(lp)
		hang = math.Max(0, base.CycleMinNoQueue-float64(n*base.LoadMin))
	}
	if n > 0 && p.Payload > 0 {
		ritase = float64((rate / p.Payload / n) * hours)
	}
	loaderShare := loaderIdleShare
	if n > 0 {
		loaderShare = loaderFuelBase + float64(loaderFuelSlope*math.Min(mf, 1))
	}
	fuelLph := float64(n*p.TruckWorkingLph) + float64(p.LoaderWorkingLph*loaderShare)
	out := FleetPlanFigures{
		Trucks: n, MF: mf, ProductivityPerHour: rate, PerShiftEst: float64(rate * hours),
		RitasePerTruckPerShift: ritase, QueueMin: queue, HangMin: hang,
	}
	if rate > 0 {
		r := fuelLph / rate
		out.FuelRatioEst = &r
	}
	return out
}

// RoundTo is roundTo of fleet-plan.ts: `Number(x.toFixed(d))` for d >= 0, else Math.round(x / f) * f.
func RoundTo(x float64, digits int) float64 {
	if digits >= 0 {
		// ToFixed prints NaN, Infinity and finite numbers; ParseFloat reads all three back
		v, err := strconv.ParseFloat(jsmath.ToFixed(x, digits), 64)
		if err != nil {
			return math.NaN()
		}
		return v
	}
	f := math.Pow(decimalBase, float64(-digits))
	return float64(jsmath.Round(x/f) * f)
}

// FleetCalibration is the `fleet.calibration` jsonb (FleetCalibration of S:fleet.ts), key order of toCalibration.
type FleetCalibration struct {
	TruckModel                    string   `json:"truck_model"`
	Trucks                        float64  `json:"trucks"`
	PassesPerTruck                float64  `json:"passes_per_truck"`
	HaulKm                        float64  `json:"haul_km"`
	LoadMin                       float64  `json:"load_min"`
	HaulLoadedMin                 float64  `json:"haul_loaded_min"`
	DumpMin                       float64  `json:"dump_min"`
	ReturnEmptyMin                float64  `json:"return_empty_min"`
	CycleTimeMinNoQueue           float64  `json:"cycle_time_min_no_queue"`
	MatchFactor                   float64  `json:"match_factor"`
	QueueMinPerCycleEst           float64  `json:"queue_min_per_cycle_est"`
	LoaderHangMinPerTruckCycleEst float64  `json:"loader_hang_min_per_truck_cycle_est"`
	ProductivityPerHour           float64  `json:"productivity_per_hour"`
	Unit                          string   `json:"unit"`
	PerShiftEst                   float64  `json:"per_shift_est"`
	RitasePerTruckPerShift        float64  `json:"ritase_per_truck_per_shift"`
	FuelRatioEst                  *float64 `json:"fuel_ratio_est"`
	Note                          string   `json:"note"`
}

// CalibrationMeta is the part of a calibration that is not computed.
type CalibrationMeta struct {
	TruckModel string `json:"truckModel"`
	UnitLabel  string `json:"unitLabel"`
	Note       string `json:"note"`
}

// Decimals of the stored calibration (toCalibration): 1 for minutes, 2 for km, MF and ratio, 0 for the rate, -1 for the
// per-shift estimate (rounded to 10).
const (
	decMin       = 1
	decKm        = 2
	decRate      = 0
	decPerShift  = -1
	decMatchFact = 2
)

// ToCalibration is toCalibration.
func ToCalibration(base FleetCycleBase, plan FleetPlanFigures, meta CalibrationMeta) FleetCalibration {
	c := FleetCalibration{
		TruckModel: meta.TruckModel, Trucks: plan.Trucks, PassesPerTruck: base.Passes,
		HaulKm: RoundTo(base.HaulKm, decKm), LoadMin: RoundTo(base.LoadMin, decMin),
		HaulLoadedMin: RoundTo(base.HaulLoadedMin, decMin), DumpMin: RoundTo(base.DumpMin, decMin),
		ReturnEmptyMin:      RoundTo(base.ReturnEmptyMin, decMin),
		CycleTimeMinNoQueue: RoundTo(base.CycleMinNoQueue, decMin), MatchFactor: RoundTo(plan.MF, decMatchFact),
		QueueMinPerCycleEst:           RoundTo(plan.QueueMin, decMin),
		LoaderHangMinPerTruckCycleEst: RoundTo(plan.HangMin, decMin),
		ProductivityPerHour:           RoundTo(plan.ProductivityPerHour, decRate), Unit: meta.UnitLabel,
		PerShiftEst:            RoundTo(plan.PerShiftEst, decPerShift),
		RitasePerTruckPerShift: RoundTo(plan.RitasePerTruckPerShift, decMin), Note: meta.Note,
	}
	if plan.FuelRatioEst != nil {
		r := RoundTo(*plan.FuelRatioEst, decKm)
		c.FuelRatioEst = &r
	}
	return c
}

// ModelPayloads is `payloads[model][material]`: the nominal payload of a truck model per material.
type ModelPayloads map[string]map[string]float64

// DominantTruckModel is dominantTruckModel: the truck model with most trucks (a tie: the smaller code); without trucks
// the first model that has a payload for the material. loaderModels non-nil (the old excavator flow: the key order of
// its `passes` object) limits it to models the loader can load; nil is every model of payloads in code order. false is
// the old null.
func DominantTruckModel(truckModels, loaderModels []string, payloads ModelPayloads, material string) (string, bool) {
	if len(truckModels) > 0 {
		count := map[string]int{}
		var order []string
		for _, m := range truckModels {
			if _, seen := count[m]; !seen {
				order = append(order, m)
			}
			count[m]++
		}
		slices.SortStableFunc(order, func(a, b string) int {
			if c := cmp.Compare(count[b], count[a]); c != 0 {
				return c
			}
			return cmp.Compare(a, b)
		})
		return order[0], true
	}
	candidates := loaderModels
	if candidates == nil {
		// Object.keys(payloads).sort(): UTF-16 code unit order, the same as byte order for these ASCII codes
		candidates = slices.Sorted(maps.Keys(payloads))
	}
	for _, model := range candidates {
		if payloads[model][material] > 0 {
			return model, true
		}
	}
	return "", false
}

// LoaderSwap is the loader of a swap: its passes for the truck model and its cycle time.
type LoaderSwap struct {
	Passes       float64 `json:"passes"`
	LoaderCycleS float64 `json:"loaderCycleS"`
}

// LoaderSwapBase is loaderSwapBase: the cycle of the fleet with another loader. Only the load time changes; haul, dump
// and return come from the stored calibration.
func LoaderSwapBase(cal FleetCalibration, l LoaderSwap) FleetCycleBase {
	loadMin := loadMinutes(l.Passes, l.LoaderCycleS)
	return FleetCycleBase{
		Passes: l.Passes, LoadMin: loadMin, HaulLoadedMin: cal.HaulLoadedMin, DumpMin: cal.DumpMin,
		ReturnEmptyMin:  cal.ReturnEmptyMin,
		CycleMinNoQueue: cal.CycleTimeMinNoQueue - cal.LoadMin + loadMin,
		HaulKm:          cal.HaulKm,
	}
}

// SwapParams are the inputs of LoaderSwapCalibration (the plan params plus the note).
type SwapParams struct {
	PlanParams
	Note string `json:"note"`
}

// LoaderSwapCalibration is loaderSwapCalibration: the calibration of the fleet with another loader.
func LoaderSwapCalibration(cal FleetCalibration, l LoaderSwap, p SwapParams) FleetCalibration {
	base := LoaderSwapBase(cal, l)
	plan := PlanFigures(base, p.PlanParams)
	return ToCalibration(base, plan, CalibrationMeta{TruckModel: cal.TruckModel, UnitLabel: cal.Unit, Note: p.Note})
}
