package mining

import "slices"

// JobEff is the default job efficiency used for productivity.
const JobEff = 0.83

// MFBand is the balanced match factor band [low, high].
var MFBand = [2]float64{0.85, 1.15}

const (
	minutesPerHour = 60
	// tieEps keeps the first suggestion found when gains are equal up to float noise.
	tieEps = 1e-9
)

// IsOutOfService reports breakdown and maintenance (units that cannot work). "" is false.
func IsOutOfService(st UnitStatus) bool {
	return st == StatusBreakdown || st == StatusMaintenance
}

// SplitWorkingTrucks splits ids, keeping order, into counted trucks and out-of-service ones.
func SplitWorkingTrucks(ids []string, statusOf func(string) UnitStatus) (working, out []string) {
	working, out = []string{}, []string{}
	for _, id := range ids {
		if IsOutOfService(statusOf(id)) {
			out = append(out, id)
		} else {
			working = append(working, id)
		}
	}
	return working, out
}

// FleetLoadParams describes a fleet's loading. Loaders nil means 1; 0 stays 0.
type FleetLoadParams struct {
	Trucks          float64  `json:"trucks"`
	LoadMin         float64  `json:"loadMin"`
	CycleMinNoQueue float64  `json:"cycleMinNoQueue"`
	Payload         float64  `json:"payload"`
	Loaders         *float64 `json:"loaders,omitempty"`
}

func (p FleetLoadParams) loaders() float64 {
	if p.Loaders == nil {
		return 1
	}
	return *p.Loaders
}

// MatchFactor is (trucks x load time) / (loaders x cycle time without queue); 0 when not computable.
func MatchFactor(p FleetLoadParams) float64 {
	loaders := p.loaders()
	if p.Trucks <= 0 || loaders <= 0 || p.CycleMinNoQueue <= 0 {
		return 0
	}
	return (p.Trucks * p.LoadMin) / (loaders * p.CycleMinNoQueue)
}

// ProductivityPerHour is loader-bound when MF >= 1, else truck-bound.
func ProductivityPerHour(p FleetLoadParams, jobEff float64) float64 {
	if p.Trucks <= 0 || p.LoadMin <= 0 {
		return 0
	}
	if MatchFactor(p) >= 1 {
		return p.loaders() * (minutesPerHour / p.LoadMin) * p.Payload * jobEff
	}
	return p.Trucks * (minutesPerHour / p.CycleMinNoQueue) * p.Payload * jobEff
}

// QueueMinPerCycle is the estimated queue minutes per trip when there are too many trucks.
func QueueMinPerCycle(p FleetLoadParams) float64 {
	return max(0, float64((p.Trucks*p.LoadMin)/p.loaders())-p.CycleMinNoQueue)
}

// LoaderHangMinPerCycle is the estimated loader waiting minutes per truck cycle when trucks are short.
func LoaderHangMinPerCycle(p FleetLoadParams) float64 {
	if p.Trucks <= 0 {
		return 0
	}
	return max(0, float64((p.CycleMinNoQueue*p.loaders())/p.Trucks)-p.LoadMin)
}

// FleetFigures are the derived figures of one fleet.
type FleetFigures struct {
	MF          float64 `json:"mf"`
	ProdPerHour float64 `json:"prodPerHour"`
	QueueMin    float64 `json:"queueMin"`
	HangMin     float64 `json:"hangMin"`
}

// Figures computes FleetFigures with JobEff.
func Figures(p FleetLoadParams) FleetFigures {
	return FleetFigures{
		MF:          MatchFactor(p),
		ProdPerHour: ProductivityPerHour(p, JobEff),
		QueueMin:    QueueMinPerCycle(p),
		HangMin:     LoaderHangMinPerCycle(p),
	}
}

// FleetSnapshot is a fleet as seen by the dispatch suggestion.
type FleetSnapshot struct {
	FleetLoadParams
	ID string `json:"id"`
	// MovableTruckIDs is in priority order (best to move first).
	MovableTruckIDs    []string `json:"movableTruckIds"`
	TruckModel         string   `json:"truckModel"`
	AcceptsTruckModels []string `json:"acceptsTruckModels"` // nil: no excavator (fleet keyed on a front), any model
	Material           string   `json:"material"`
	Active             bool     `json:"active"`
}

// RebalanceOptions tunes SuggestRebalance.
type RebalanceOptions struct {
	MaxMove        int        `json:"maxMove"`
	MinGainPerHour float64    `json:"minGainPerHour"`
	Band           [2]float64 `json:"band"`
}

// DefaultRebalanceOptions are the TS defaults.
var DefaultRebalanceOptions = RebalanceOptions{
	MaxMove: defaultMaxMove, MinGainPerHour: defaultMinGainPerHour, Band: MFBand,
}

const (
	defaultMaxMove        = 3
	defaultMinGainPerHour = 20
)

// FleetPair is the figures of the source and target fleet.
type FleetPair struct {
	From FleetFigures `json:"from"`
	To   FleetFigures `json:"to"`
}

// RebalanceSuggestion moves UnitIDs from one fleet to another.
type RebalanceSuggestion struct {
	FromFleetID string    `json:"fromFleetId"`
	ToFleetID   string    `json:"toFleetId"`
	UnitIDs     []string  `json:"unitIds"`
	Before      FleetPair `json:"before"`
	After       FleetPair `json:"after"`
	GainPerHour float64   `json:"gainPerHour"`
}

// SuggestRebalance looks for moving 1..MaxMove trucks from an over-trucked fleet (MF above the band)
// to an under-trucked one (MF below the band) with the same material and an accepted truck model,
// picking the largest total production gain while the source loader stays busy (MF after >= 1).
func SuggestRebalance(fleets []FleetSnapshot, o RebalanceOptions) *RebalanceSuggestion {
	var best *RebalanceSuggestion
	for i := range fleets {
		from := &fleets[i]
		if !from.Active || MatchFactor(from.FleetLoadParams) <= o.Band[1] {
			continue
		}
		for j := range fleets {
			to := &fleets[j]
			if to.ID == from.ID || !to.Active || MatchFactor(to.FleetLoadParams) >= o.Band[0] {
				continue
			}
			// nil AcceptsTruckModels: a fleet keyed on a front without an excavator takes any model
			if (to.AcceptsTruckModels != nil && !slices.Contains(to.AcceptsTruckModels, from.TruckModel)) || to.Material != from.Material {
				continue
			}
			best = bestMove(from, to, o, best)
		}
	}
	return best
}

// bestMove tries k = 1..limit trucks from -> to and returns the better of best and the moves found.
func bestMove(from, to *FleetSnapshot, o RebalanceOptions, best *RebalanceSuggestion) *RebalanceSuggestion {
	toAsFrom := to.FleetLoadParams
	// arriving trucks load at their own model's time; same model or an empty fleet keeps the target's
	if to.TruckModel != from.TruckModel && to.Trucks != 0 {
		toAsFrom.LoadMin = from.LoadMin
	}
	before := FleetPair{From: Figures(from.FleetLoadParams), To: Figures(toAsFrom)}
	limit := min(float64(o.MaxMove), float64(len(from.MovableTruckIDs)), from.Trucks-1)
	for k := 1; float64(k) <= limit; k++ {
		afterFromP := from.FleetLoadParams
		afterFromP.Trucks = from.Trucks - float64(k)
		afterToP := toAsFrom
		afterToP.Trucks = to.Trucks + float64(k)
		after := FleetPair{From: Figures(afterFromP), To: Figures(afterToP)}
		if after.From.MF < 1 {
			continue
		}
		gain := after.From.ProdPerHour + after.To.ProdPerHour - (before.From.ProdPerHour + before.To.ProdPerHour)
		if gain < o.MinGainPerHour {
			continue
		}
		if best == nil || gain > best.GainPerHour+tieEps {
			best = &RebalanceSuggestion{
				FromFleetID: from.ID,
				ToFleetID:   to.ID,
				UnitIDs:     slices.Clone(from.MovableTruckIDs[:k]),
				Before:      before,
				After:       after,
				GainPerHour: gain,
			}
		}
	}
	return best
}
