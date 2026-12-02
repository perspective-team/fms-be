package mining

import (
	"slices"
	"strings"
)

// UnitLabel is the display label of a material unit (TON shows as "ton"); unknown units show as is.
func UnitLabel(unit string) string {
	if unit == "TON" {
		return "ton"
	}
	return unit
}

// PayloadRow is the nominal payload of a truck model for a material.
type PayloadRow struct {
	ModelID, MaterialCode string
	Payload               float64
}

// PayloadSource says where a nominal payload came from.
type PayloadSource string

// Payload sources.
const (
	PayloadExact      PayloadSource = "exact"
	PayloadModelFirst PayloadSource = "model_first"
	PayloadNone       PayloadSource = "none"
)

// NominalPayload is a payload and its source.
type NominalPayload struct {
	Payload float64
	Source  PayloadSource
}

// NominalPayloadFor finds the exact model+material payload, else the model's first row, else 0.
func NominalPayloadFor(rows []PayloadRow, modelID, materialCode string) NominalPayload {
	if i := slices.IndexFunc(rows, func(r PayloadRow) bool {
		return r.ModelID == modelID && r.MaterialCode == materialCode
	}); i >= 0 {
		return NominalPayload{rows[i].Payload, PayloadExact}
	}
	if i := slices.IndexFunc(rows, func(r PayloadRow) bool { return r.ModelID == modelID }); i >= 0 {
		return NominalPayload{rows[i].Payload, PayloadModelFirst}
	}
	return NominalPayload{0, PayloadNone}
}

// MaterialView is the part of a material row these rules read. Active is TS `active ?? isActive ?? true`.
type MaterialView struct {
	Code, Kind string
	Sort       float64
	Active     bool
}

// bySortCode is TS `a.sort - b.sort || code compare`: a NaN or zero difference falls through to the code.
func bySortCode(a, b MaterialView) int {
	switch d := a.Sort - b.Sort; {
	case d < 0:
		return -1
	case d > 0:
		return 1
	}
	// shortcut: byte order equals JS UTF-16 `<` except for codes mixing U+E000..U+FFFF with astral chars; material codes are ASCII.
	return strings.Compare(a.Code, b.Code)
}

// PrimaryWaste is the first active waste material by sort then code; false when there is none.
func PrimaryWaste(rows []MaterialView) (MaterialView, bool) {
	waste := slices.DeleteFunc(slices.Clone(rows), func(r MaterialView) bool { return r.Kind != "waste" || !r.Active })
	if len(waste) == 0 {
		return MaterialView{}, false
	}
	slices.SortStableFunc(waste, bySortCode)
	return waste[0], true
}

// Target is a per-shift target of one material.
type Target struct {
	Code  string
	Value float64
}

// ShiftTargetsToEnsure keeps the targets of active, existing materials with a value > 0, in perShift order.
// Callers must build perShift in JS Object.entries order (integer-like keys first ascending, then
// insertion order). Duplicate codes are kept, unlike a JS object where the last value wins.
func ShiftTargetsToEnsure(perShift []Target, materials []MaterialView) []Target {
	out := []Target{}
	for _, t := range perShift {
		if t.Value > 0 && slices.ContainsFunc(materials, func(m MaterialView) bool { return m.Active && m.Code == t.Code }) {
			out = append(out, t)
		}
	}
	return out
}
