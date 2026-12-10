package mining

import (
	"math"

	"github.com/perspective-team/fms-be/internal/jsmath"
)

const (
	// FuelLowPct: a tank level below this (%) is low, the same as the simulator's refuel trigger (D:fuel.ts FUEL_LOW_PCT).
	FuelLowPct = 25
	// fuelTauS is the time constant (s) of the tank level EMA, fuelJumpFrac the jump (share of the tank) used at once.
	fuelTauS     = 60
	fuelJumpFrac = 0.1
	pctFull      = 100
)

// FuelLevelState is a smoothed tank level: liters and the time of the last sample (epoch ms) (D:fuel.ts).
type FuelLevelState struct {
	L  float64 `json:"l"`
	TS int64   `json:"ts"`
}

// SmoothFuelLevel smooths a tank level reading (diesel sloshes while the unit drives): a time based EMA with a 60 s
// constant. A late or duplicate sample (ts <= previous) is ignored. A jump over 10 % of the tank (refuel, or data back
// after a long gap) is taken at once so the level does not creep up for minutes (D:fuel.ts smoothFuelLevel).
func SmoothFuelLevel(prev *FuelLevelState, rawL float64, ts int64, tankL float64) FuelLevelState {
	if prev == nil {
		return FuelLevelState{L: rawL, TS: ts}
	}
	if ts <= prev.TS {
		return *prev
	}
	if math.Abs(rawL-prev.L) > float64(tankL*fuelJumpFrac) {
		return FuelLevelState{L: rawL, TS: ts}
	}
	alpha := 1 - jsmath.Exp(-float64(ts-prev.TS)/msPerSecond/fuelTauS)
	return FuelLevelState{L: prev.L + float64(alpha*(rawL-prev.L)), TS: ts}
}

// FuelLevelView is the live tank level: a whole percent 0..100 and the liters rounded to that percent, so the numbers
// change per 1 % only. ok false when the capacity is unknown (D:fuel.ts fuelLevelView).
func FuelLevelView(l, tankL float64) (pct, liters float64, ok bool) {
	if !(tankL > 0) {
		return 0, 0, false
	}
	pct = jsmath.Round(math.Min(pctFull, math.Max(0, float64(l/tankL)*pctFull)))
	return pct, jsmath.Round(float64(pct/pctFull) * tankL), true
}
