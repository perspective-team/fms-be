package mining

// Request material (an emergency processor) targets of D:urgent.ts: an optional target in trips or volume (material
// unit, like the production report). Once it is met since the request was switched on, the worker switches it off.

import (
	"encoding/json"
	"math"

	"github.com/perspective-team/fms-be/internal/jsstr"
)

// URGENT_TARGET_UNITS.
const (
	UrgentUnitRit    = "rit"
	UrgentUnitVolume = "volume"
)

// UrgentTargetUnits is URGENT_TARGET_UNITS in order (the zod enum lists them like this).
var UrgentTargetUnits = []string{UrgentUnitRit, UrgentUnitVolume}

// urgentVolumeTolerance is the rounding tolerance of the payload (0.01) halved, like the old `- 0.005`.
const urgentVolumeTolerance = 0.005

// UrgentTarget is {unit, value}.
type UrgentTarget struct {
	Unit  string  `json:"unit"`
	Value float64 `json:"value"`
}

// UrgentProgress is the trips and volume dumped since the request was switched on.
type UrgentProgress struct {
	Rit    int64   `json:"rit"`
	Volume float64 `json:"volume"`
}

// ParseUrgentTarget is parseUrgentTarget of geofence.props.target (jsonb, may be broken or missing): nil when invalid.
func ParseUrgentTarget(raw json.RawMessage) *UrgentTarget {
	var t map[string]any
	if json.Unmarshal(raw, &t) != nil || t == nil {
		return nil
	}
	unit, _ := t["unit"].(string)
	if unit != UrgentUnitRit && unit != UrgentUnitVolume {
		return nil
	}
	v, present := t["value"]
	if !present {
		return nil // Number(undefined) is NaN
	}
	value := jsNumber(v)
	if math.IsNaN(value) || math.IsInf(value, 0) || value <= 0 {
		return nil
	}
	return &UrgentTarget{Unit: unit, Value: value}
}

// jsNumber is JS Number(v) of a decoded JSON value.
// shortcut: an array of more than one element is NaN (JS joins with "," first, which never parses); nested
// arrays and objects follow String(v) only for the one-element case, enough for a broken jsonb value.
func jsNumber(v any) float64 {
	switch x := v.(type) {
	case nil:
		return 0
	case bool:
		if x {
			return 1
		}
		return 0
	case float64:
		return x
	case string:
		return jsstr.ToNumber(x)
	case []any:
		switch len(x) {
		case 0:
			return 0
		case 1:
			if _, ok := x[0].(bool); ok {
				return math.NaN() // String([true]) is "true", not "1"
			}
			return jsNumber(x[0])
		}
	}
	return math.NaN()
}

// UrgentTargetMet is urgentTargetMet: trips compare whole, volume with the payload rounding tolerance.
func UrgentTargetMet(t UrgentTarget, done UrgentProgress) bool {
	if t.Unit == UrgentUnitRit {
		return float64(done.Rit) >= t.Value
	}
	return done.Volume >= t.Value-urgentVolumeTolerance
}
