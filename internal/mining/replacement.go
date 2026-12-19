package mining

// "Cari pengganti": candidates for a truck or an excavator in breakdown (D:replacement.ts planReplacement and
// D:loader-replacement.ts planLoaderReplacement). MF uses the fleet's calibration, like the board and the worker.

import (
	"cmp"
	"math"
	"slices"
)

// Candidate groups.
const (
	GroupStandby    = "standby"
	GroupOtherFleet = "other_fleet"
	GroupIdle       = "idle"
)

// defaultLoaderCycleS is the loader cycle when the model has none (DEFAULT_CYCLE_S).
const defaultLoaderCycleS = 28

// ReplacementFleet is a fleet as the truck planner sees it.
type ReplacementFleet struct {
	ID              string
	Name            string
	IsActive        bool
	LoaderUnitID    *string            // the old excavator (history); nil for a fleet keyed on a front
	LoaderPasses    map[string]float64 // nil: no excavator, any truck model with a payload of the material
	MaterialCode    string
	LoadMin         float64
	CycleMinNoQueue float64
	TruckIDs        []string
}

// ReplacementTruck is a truck of the pool. Status "" is the old null.
type ReplacementTruck struct {
	UnitID       string
	ModelID      string
	FleetID      *string
	Status       UnitStatus
	Payloads     map[string]float64
	EtaMin       *float64
	OperatorName *string
	Location     *string
}

// ReplacementSource is the fleet a truck candidate is taken from, with its MF before and after.
type ReplacementSource struct {
	FleetID  string
	MFBefore float64
	MFAfter  float64
	Short    bool
}

// ReplacementCandidate is a truck that can replace the broken one.
type ReplacementCandidate struct {
	ReplacementTruck
	Group         string
	Source        *ReplacementSource
	TargetMFAfter float64
}

// Unavailable is a unit that cannot be used, with the reason (model_incompatible, no_payload or a live status).
type Unavailable struct {
	UnitID  string
	ModelID string
	Reason  string
}

// ReplacementContext is the target fleet without the broken truck.
type ReplacementContext struct {
	MFWithout     float64
	Enough        bool
	TrucksWithout int
}

// ReplacementPlan is planReplacement's answer.
type ReplacementPlan struct {
	Context     ReplacementContext
	Candidates  []ReplacementCandidate
	Unavailable []Unavailable
}

func mfOf(f ReplacementFleet, trucks int) float64 {
	return MatchFactor(FleetLoadParams{Trucks: float64(trucks), LoadMin: f.LoadMin, CycleMinNoQueue: f.CycleMinNoQueue})
}

// sign turns a JS comparator number into -1, 0 or 1.
func sign(d float64) int {
	switch {
	case d < 0:
		return -1
	case d > 0:
		return 1
	}
	return 0
}

// byEta puts a known ETA first, then the shorter one.
func byEta(a, b ReplacementTruck) int {
	if a.EtaMin == nil && b.EtaMin != nil {
		return 1
	}
	if b.EtaMin == nil && a.EtaMin != nil {
		return -1
	}
	var x, y float64
	if a.EtaMin != nil {
		x, y = *a.EtaMin, *b.EtaMin
	}
	return sign(x - y)
}

func byUnit(a, b Unavailable) int {
	if a.UnitID < b.UnitID {
		return -1
	}
	return 1
}

// truckUnavailable is the reason the truck cannot replace (fit first, then a live status), "" when it can.
func truckUnavailable(t ReplacementTruck, target ReplacementFleet) string {
	if fit := TruckFit(t.ModelID, t.Payloads, target.LoaderPasses, target.MaterialCode); fit != TruckFitOK {
		return string(fit)
	}
	if unavailable(t.Status) {
		return string(t.Status)
	}
	return ""
}

// sourceFleet is the known fleet of the truck; false for a truck without one (standby).
func sourceFleet(t ReplacementTruck, byID map[string]ReplacementFleet) (ReplacementFleet, bool) {
	if t.FleetID == nil || *t.FleetID == "" {
		return ReplacementFleet{}, false
	}
	f, ok := byID[*t.FleetID]
	return f, ok
}

// compareTruckCandidates: standby first, then the other fleet with the highest MF, then by ETA and code.
func compareTruckCandidates(a, b ReplacementCandidate) int {
	if a.Group != b.Group {
		if a.Group == GroupStandby {
			return -1
		}
		return 1
	}
	if a.Group == GroupOtherFleet {
		if d := b.Source.MFBefore - a.Source.MFBefore; math.Abs(d) > tieEps {
			return sign(d)
		}
	}
	if c := byEta(a.ReplacementTruck, b.ReplacementTruck); c != 0 {
		return c
	}
	return cmp.Compare(a.UnitID, b.UnitID)
}

// PlanReplacement is planReplacement: trucks the loader of the target fleet can load, standby first, then those of the
// fullest other fleet, then by ETA and code.
func PlanReplacement(brokenUnitID string, target ReplacementFleet, fleets []ReplacementFleet, trucks []ReplacementTruck) ReplacementPlan {
	inTarget := map[string]bool{}
	for _, id := range target.TruckIDs {
		inTarget[id] = true
	}
	// other trucks in breakdown or maintenance do not count in MF (same as the board and the worker)
	statusOf := map[string]UnitStatus{}
	for _, t := range trucks {
		statusOf[t.UnitID] = t.Status
	}
	working := func(f ReplacementFleet) []string {
		w, _ := SplitWorkingTrucks(f.TruckIDs, func(id string) UnitStatus { return statusOf[id] })
		return w
	}
	trucksWithout := 0
	for _, id := range working(target) {
		if id != brokenUnitID {
			trucksWithout++
		}
	}
	mfWithout := mfOf(target, trucksWithout)
	targetMFAfter := mfOf(target, trucksWithout+1)
	byID := map[string]ReplacementFleet{}
	for _, f := range fleets {
		byID[f.ID] = f
	}
	candidates, unavailableList := []ReplacementCandidate{}, []Unavailable{}
	for _, t := range trucks {
		if t.UnitID == brokenUnitID || inTarget[t.UnitID] || (t.FleetID != nil && *t.FleetID == target.ID) {
			continue
		}
		if why := truckUnavailable(t, target); why != "" {
			unavailableList = append(unavailableList, Unavailable{t.UnitID, t.ModelID, why})
			continue
		}
		c := ReplacementCandidate{ReplacementTruck: t, Group: GroupStandby, TargetMFAfter: targetMFAfter}
		if src, ok := sourceFleet(t, byID); ok {
			n := len(working(src))
			before, after := mfOf(src, n), mfOf(src, max(0, n-1))
			c.Group = GroupOtherFleet
			c.Source = &ReplacementSource{FleetID: src.ID, MFBefore: before, MFAfter: after, Short: after < 1}
		}
		candidates = append(candidates, c)
	}
	slices.SortStableFunc(candidates, compareTruckCandidates)
	slices.SortStableFunc(unavailableList, byUnit)
	return ReplacementPlan{
		Context:     ReplacementContext{MFWithout: mfWithout, Enough: mfWithout >= 1, TrucksWithout: trucksWithout},
		Candidates:  candidates,
		Unavailable: unavailableList,
	}
}

// LoaderTarget is the fleet whose excavator broke down. TruckModels empty means the calibration's model; WorkingTrucks
// are the trucks counted in MF (without breakdown and maintenance).
type LoaderTarget struct {
	ID            string
	Name          string
	LoaderUnitID  string
	TruckModels   []string
	Calibration   FleetCalibration
	WorkingTrucks int
}

// LoaderOptionFleet is the active fleet that uses an excavator now.
type LoaderOptionFleet struct {
	ID       string
	Name     string
	TruckIDs []string
}

// LoaderOption is an active excavator. Status "" is the old null.
type LoaderOption struct {
	UnitID   string
	ModelID  string
	Passes   map[string]float64
	CycleS   *float64
	Status   UnitStatus
	Location *string
	Fleet    *LoaderOptionFleet
}

// LoaderSource is the fleet an excavator candidate is taken from.
type LoaderSource struct {
	FleetID   string
	FleetName string
	Trucks    int
}

// LoaderCandidate is an excavator that can replace the broken one (the option without its fleet).
type LoaderCandidate struct {
	Option        LoaderOption
	Group         string
	Source        *LoaderSource
	LoadMinAfter  float64
	TargetMFAfter float64
}

// LoaderReplacementPlan is planLoaderReplacement's answer; Trucks is `context.trucks`.
type LoaderReplacementPlan struct {
	Trucks      int
	Candidates  []LoaderCandidate
	Unavailable []Unavailable
}

// PlanLoaderReplacement is planLoaderReplacement: excavators that can load every truck model of the fleet, free ones
// first, then those of the smallest other fleet, then by code.
func PlanLoaderReplacement(target LoaderTarget, options []LoaderOption) LoaderReplacementPlan {
	models := target.TruckModels
	if len(models) == 0 {
		models = []string{target.Calibration.TruckModel}
	}
	candidates, unavailableList := []LoaderCandidate{}, []Unavailable{}
	for _, o := range options {
		if o.UnitID == target.LoaderUnitID {
			continue
		}
		if slices.ContainsFunc(models, func(m string) bool { return !(o.Passes[m] > 0) }) { // not models.every(...)
			unavailableList = append(unavailableList, Unavailable{o.UnitID, o.ModelID, string(TruckFitModelIncompatible)})
			continue
		}
		if unavailable(o.Status) {
			unavailableList = append(unavailableList, Unavailable{o.UnitID, o.ModelID, string(o.Status)})
			continue
		}
		passes, ok := o.Passes[target.Calibration.TruckModel]
		if !ok {
			passes = o.Passes[models[0]]
		}
		cycle := float64(defaultLoaderCycleS)
		if o.CycleS != nil {
			cycle = *o.CycleS
		}
		base := LoaderSwapBase(target.Calibration, LoaderSwap{Passes: passes, LoaderCycleS: cycle})
		c := LoaderCandidate{
			Option: o, Group: GroupIdle, LoadMinAfter: base.LoadMin,
			TargetMFAfter: MatchFactor(FleetLoadParams{Trucks: float64(target.WorkingTrucks), LoadMin: base.LoadMin, CycleMinNoQueue: base.CycleMinNoQueue}),
		}
		if o.Fleet != nil {
			c.Group = GroupOtherFleet
			c.Source = &LoaderSource{FleetID: o.Fleet.ID, FleetName: o.Fleet.Name, Trucks: len(o.Fleet.TruckIDs)}
		}
		candidates = append(candidates, c)
	}
	trucksOf := func(c LoaderCandidate) int {
		if c.Source == nil {
			return 0
		}
		return c.Source.Trucks
	}
	slices.SortStableFunc(candidates, func(a, b LoaderCandidate) int {
		if a.Group != b.Group {
			if a.Group == GroupIdle {
				return -1
			}
			return 1
		}
		if d := trucksOf(a) - trucksOf(b); d != 0 {
			return d
		}
		return cmp.Compare(a.Option.UnitID, b.Option.UnitID)
	})
	slices.SortStableFunc(unavailableList, byUnit)
	return LoaderReplacementPlan{Trucks: target.WorkingTrucks, Candidates: candidates, Unavailable: unavailableList}
}
