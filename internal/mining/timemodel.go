// Package mining is the pure mining math of the old TypeScript domain (packages/domain): time model
// PA/MA/UA/EU, fuel, overspeed, weather, reliability, match factor and report figures.
// Numbers must match the old code bit for bit (testdata/vectors/mining.json).
package mining

// UnitStatus is a unit's operating status (same values as @fms/shared).
type UnitStatus string

// Unit statuses.
const (
	StatusOperating   UnitStatus = "operating"
	StatusDelay       UnitStatus = "delay"
	StatusStandby     UnitStatus = "standby"
	StatusBreakdown   UnitStatus = "breakdown"
	StatusMaintenance UnitStatus = "maintenance"
	StatusOffline     UnitStatus = "offline"
)

// StatusSeconds is seconds per status; a missing key is absent (TS Partial<Record>), read as 0.
type StatusSeconds map[UnitStatus]float64

// TimeModel is the unit time model. W = operating + delay, S = standby, R = breakdown + maintenance,
// T = W + S + R; offline is not counted. Ratios are nil when their denominator is 0.
type TimeModel struct {
	W       float64  `json:"W"`
	S       float64  `json:"S"`
	R       float64  `json:"R"`
	T       float64  `json:"T"`
	Delay   float64  `json:"delay"`
	Offline float64  `json:"offline"`
	EWH     float64  `json:"EWH"`
	SRain   float64  `json:"SRain"`
	PA      *float64 `json:"PA"`
	MA      *float64 `json:"MA"`
	UA      *float64 `json:"UA"`
	EU      *float64 `json:"EU"`
}

// DefaultMaxGapS is the longest telemetry gap (seconds) still counted as engine time.
const DefaultMaxGapS = 30

const msPerSecond = 1000

func ratio(a, b float64) *float64 {
	if b > 0 {
		r := a / b
		return &r
	}
	return nil
}

// ComputeTimeModel computes the time model. rainStandbyS (standby seconds during rain) only lowers the
// UA denominator, clamped to 0..S.
func ComputeTimeModel(s StatusSeconds, rainStandbyS float64) TimeModel {
	operating := s[StatusOperating]
	delay := s[StatusDelay]
	w := operating + delay
	st := s[StatusStandby]
	r := s[StatusBreakdown] + s[StatusMaintenance]
	t := w + st + r
	sRain := min(st, max(0, rainStandbyS))
	return TimeModel{
		W: w, S: st, R: r, T: t,
		Delay:   delay,
		Offline: s[StatusOffline],
		EWH:     operating,
		SRain:   sRain,
		PA:      ratio(w+st, t),
		MA:      ratio(w, w+r),
		UA:      ratio(w, w+st-sRain),
		EU:      ratio(w, t),
	}
}

// SumStatusSeconds adds several StatusSeconds key by key.
func SumStatusSeconds(list []StatusSeconds) StatusSeconds {
	out := StatusSeconds{}
	for _, item := range list {
		for k, v := range item {
			out[k] += v
		}
	}
	return out
}

// EngineSecondsBetween is the engine-on seconds between two telemetry samples (the new sample's
// ignition applies to the interval before it). Gaps over maxGapS, late or duplicate samples count 0.
func EngineSecondsBetween(prevTsMs, tsMs int64, ignition bool, maxGapS float64) float64 {
	if !ignition || prevTsMs <= 0 {
		return 0
	}
	gapS := float64(tsMs-prevTsMs) / msPerSecond
	if gapS > 0 && gapS <= maxGapS {
		return gapS
	}
	return 0
}
