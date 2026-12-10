package siteconfig

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"

	"github.com/perspective-team/fms-be/internal/mining"
)

// Rules is `rules` of site.json (S:site-config.ts, the zod schema siteConfigSchema). JSON tags are the file keys.
type Rules struct {
	Traffic                      Traffic      `json:"traffic"`
	Overspeed                    Overspeed    `json:"overspeed"`
	Idle                         IdleRules    `json:"idle"`
	Queue                        QueueRules   `json:"queue"`
	Ritase                       *CycleRules  `json:"ritase"` // nil: the worker falls back to DEFAULT_INTERPRETER_RULES.ritase (W:context.ts:98)
	Fuel                         FuelRules    `json:"fuel"`
	Offline                      OfflineRules `json:"offline"`
	Chat                         ChatRules    `json:"chat"`
	GeofenceRestrictedAlertRoles []string     `json:"geofence_restricted_alert_roles"`
}

// Traffic is `rules.traffic`.
type Traffic struct {
	Keep        string  `json:"keep"`
	LaneOffsetM float64 `json:"lane_offset_m"`
}

// Overspeed is `rules.overspeed`: the detector rules (embedded, keys flatten) plus what only the worker reads.
type Overspeed struct {
	mining.OverspeedRules
	NotifyRoles            []string `json:"notify_roles"`
	TabletWarningAtKmhOver float64  `json:"tablet_warning_at_kmh_over"`
}

// IdleRules is `rules.idle`.
type IdleRules struct {
	MinMinutes            float64  `json:"min_minutes"`
	MaxSpeedKmh           float64  `json:"max_speed_kmh"`
	ExcludedGeofenceTypes []string `json:"excluded_geofence_types"`
}

// QueueRules is `rules.queue`.
type QueueRules struct {
	RadiusM     float64 `json:"radius_m"`
	MaxSpeedKmh float64 `json:"max_speed_kmh"`
}

// CycleRules is `rules.ritase`.
type CycleRules struct {
	MinLoadDwellS float64  `json:"min_load_dwell_s"`
	MinDumpDwellS float64  `json:"min_dump_dwell_s"`
	MaxCycleMin   float64  `json:"max_cycle_min"`
	SuspectIf     []string `json:"suspect_if"`
}

// FuelRules is `rules.fuel`.
type FuelRules struct {
	StandardDeviationPct    float64 `json:"standard_deviation_pct"`
	RefuelReconciliationPct float64 `json:"refuel_reconciliation_pct"`
	TamperReturnRatio       float64 `json:"tamper_return_ratio"`
	FlowSampleS             float64 `json:"flow_sample_s"`
}

// OfflineRules is `rules.offline`.
type OfflineRules struct {
	TimeoutS float64 `json:"timeout_s"`
}

// ChatRules is `rules.chat`.
type ChatRules struct {
	BlockFreeTextOverKmh float64 `json:"block_free_text_over_kmh"`
}

// Target is one `targets.per_shift` entry. The file is an object whose key order the old code keeps
// (Object.entries), so the Go side is an ordered list.
type Target struct {
	Code  string  `json:"code"`
	Value float64 `json:"value"`
}

// ErrInvalidOverrides is returned by MergeRules and MergeTargets for a value the old zod schema
// (ruleOverridesSchema, targetOverridesSchema) refuses; loadSettings then ignores the whole value.
var ErrInvalidOverrides = errors.New("pengaturan site tidak valid")

// ruleField is one key of ruleOverridesSchema (S:site-settings.ts:9): bounds, integer or not, and where it lands.
type ruleField struct {
	section, key string
	min, max     float64
	integer      bool
	set          func(*Rules, float64)
	get          func(Rules) float64
}

var ruleFields = []ruleField{
	{"overspeed", "tolerance_kmh", 0, 15, true, func(r *Rules, v float64) { r.Overspeed.ToleranceKmh = v }, func(r Rules) float64 { return r.Overspeed.ToleranceKmh }},
	{"overspeed", "min_duration_s", 1, 60, true, func(r *Rules, v float64) { r.Overspeed.MinDurationS = v }, func(r Rules) float64 { return r.Overspeed.MinDurationS }},
	{"idle", "min_minutes", 1, 60, true, func(r *Rules, v float64) { r.Idle.MinMinutes = v }, func(r Rules) float64 { return r.Idle.MinMinutes }},
	{"fuel", "standard_deviation_pct", 1, 50, false, func(r *Rules, v float64) { r.Fuel.StandardDeviationPct = v }, func(r Rules) float64 { return r.Fuel.StandardDeviationPct }},
	{"fuel", "refuel_reconciliation_pct", 1, 30, false, func(r *Rules, v float64) { r.Fuel.RefuelReconciliationPct = v }, func(r Rules) float64 { return r.Fuel.RefuelReconciliationPct }},
	{"offline", "timeout_s", 15, 600, true, func(r *Rules, v float64) { r.Offline.TimeoutS = v }, func(r Rules) float64 { return r.Offline.TimeoutS }},
}

// RuleBound is one value of the `rules` override of Pengaturan (ruleOverridesSchema): its group and key, the range it must
// be in, whether it must be a whole number, and how to read the site.json value it overrides.
type RuleBound struct {
	Section, Key string
	Min, Max     float64
	Integer      bool
	Base         func(Rules) float64
}

// RuleBounds lists every value of the `rules` override in schema order (overspeed, idle, fuel, offline). Read only.
func RuleBounds() []RuleBound {
	out := make([]RuleBound, len(ruleFields))
	for i, f := range ruleFields {
		out[i] = RuleBound{f.section, f.key, f.min, f.max, f.integer, f.get}
	}
	return out
}

// object decodes a JSON object; null, arrays and scalars are not objects (zod z.object refuses them).
func object(raw json.RawMessage) (map[string]json.RawMessage, bool) {
	var m map[string]json.RawMessage
	return m, json.Unmarshal(raw, &m) == nil && m != nil
}

// value decodes a number inside the bounds of f; null, strings and out-of-range numbers are refused.
func (f ruleField) value(raw json.RawMessage) (float64, bool) {
	var x any
	if json.Unmarshal(raw, &x) != nil {
		return 0, false
	}
	v, ok := x.(float64)
	if !ok || v < f.min || v > f.max || (f.integer && v != math.Trunc(v)) {
		return 0, false
	}
	return v, true
}

// MergeRules is mergeRules of the old code (S:site-settings.ts:52) behind the validation loadSettings
// does (DB:settings.ts:17): effective rules = base plus the overrides of site_setting key `rules`.
// overrides is the raw JSON value; nil or empty means no overrides. Unknown keys are ignored. When any known
// value is refused (out of bounds, not an integer, null, wrong type) the whole value is ignored: the result
// is base and the error wraps ErrInvalidOverrides. base is not changed.
func MergeRules(base Rules, overrides json.RawMessage) (Rules, error) {
	hits, err := parseRuleOverrides(overrides)
	if err != nil {
		return base, err
	}
	out := base
	for _, h := range hits {
		h.f.set(&out, h.v)
	}
	return out, nil
}

// RuleOverride is one value of the `rules` override of site_setting (ruleOverridesSchema): the group, the key in it
// and the number.
type RuleOverride struct {
	Section, Key string
	Value        float64
}

// RuleOverrides reads the raw `rules` value like ruleOverridesSchema.safeParse: the values that are set, in schema
// order (overspeed, idle, fuel, offline; inside a group the order of the schema). Anything the schema refuses is an
// error wrapping ErrInvalidOverrides.
//
// shortcut: a group stored empty (`{"idle":{}}`) is not listed, so a caller cannot tell it from a missing one. The old
// save never writes an empty group; upgrade if a hand-written row has to show as stored.
func RuleOverrides(overrides json.RawMessage) ([]RuleOverride, error) {
	hits, err := parseRuleOverrides(overrides)
	out := make([]RuleOverride, len(hits))
	for i, h := range hits {
		out[i] = RuleOverride{h.f.section, h.f.key, h.v}
	}
	return out, err
}

type ruleHit struct {
	f ruleField
	v float64
}

func parseRuleOverrides(overrides json.RawMessage) ([]ruleHit, error) {
	raw := bytes.TrimSpace(overrides)
	if len(raw) == 0 {
		return nil, nil
	}
	top, ok := object(raw)
	if !ok {
		return nil, fmt.Errorf("%w: rules harus objek", ErrInvalidOverrides)
	}
	var hits []ruleHit
	for _, f := range ruleFields {
		secRaw, present := top[f.section]
		if !present {
			continue
		}
		sec, ok := object(secRaw)
		if !ok {
			return nil, fmt.Errorf("%w: %s harus objek", ErrInvalidOverrides, f.section)
		}
		vRaw, present := sec[f.key]
		if !present {
			continue
		}
		v, ok := f.value(vRaw)
		if !ok {
			return nil, fmt.Errorf("%w: %s.%s", ErrInvalidOverrides, f.section, f.key)
		}
		hits = append(hits, ruleHit{f, v})
	}
	return hits, nil
}

// Bounds of targetOverridesSchema (S:site-settings.ts:35) and MATERIAL_CODE_RE (S:material.ts:17).
const maxTargetValue = 1_000_000

var materialCodeRE = regexp.MustCompile(`^[A-Z][A-Z0-9_]{1,9}$`)

// MergeTargets is `{ ...baseTargets, ...s.targets }` of the old code (W:context.ts:126): base keys keep their
// place, new keys are appended in override order. overrides is the raw JSON value of site_setting key
// `targets` (nil or empty: none). A key that is not a material code or a value outside 0..1,000,000 refuses
// the whole value like targetOverridesSchema: the result is base and the error wraps ErrInvalidOverrides.
func MergeTargets(base []Target, overrides json.RawMessage) ([]Target, error) {
	out := append([]Target{}, base...)
	over, err := TargetOverrides(overrides)
	if err != nil {
		return out, err
	}
	for _, o := range over {
		if i := slices.IndexFunc(out, func(t Target) bool { return t.Code == o.Code }); i >= 0 {
			out[i].Value = o.Value
		} else {
			out = append(out, o)
		}
	}
	return out, nil
}

// ValidMaterialCode is MATERIAL_CODE_RE (S:material.ts:17).
func ValidMaterialCode(code string) bool { return materialCodeRE.MatchString(code) }

// TargetOverrides reads the raw value of site_setting key `targets` like targetOverridesSchema.safeParse: the entries in
// stored order (nil or empty: none). A key that is not a material code or a value outside 0..1,000,000 refuses the
// whole value, with an error wrapping ErrInvalidOverrides.
func TargetOverrides(overrides json.RawMessage) ([]Target, error) {
	raw := bytes.TrimSpace(overrides)
	if len(raw) == 0 {
		return nil, nil
	}
	over, err := decodeOrdered(raw)
	if err == nil && !json.Valid(raw) {
		err = errNotNumberMap
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidOverrides, err)
	}
	for _, o := range over {
		if !materialCodeRE.MatchString(o.Code) || o.Value < 0 || o.Value > maxTargetValue {
			return nil, fmt.Errorf("%w: target %s", ErrInvalidOverrides, o.Code)
		}
	}
	return over, nil
}

var errNotNumberMap = errors.New("harus objek berisi angka")

// decodeOrdered reads a JSON object of numbers into a list in file order. A repeated key keeps its first
// place and its last value, like JSON.parse followed by Object.entries.
func decodeOrdered(raw []byte) ([]Target, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, errNotNumberMap
	}
	out := []Target{}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return nil, err
		}
		var x any
		if err := dec.Decode(&x); err != nil {
			return nil, err
		}
		v, ok := x.(float64)
		if !ok {
			return nil, errNotNumberMap
		}
		code, _ := key.(string)
		if i := slices.IndexFunc(out, func(t Target) bool { return t.Code == code }); i >= 0 {
			out[i].Value = v
		} else {
			out = append(out, Target{Code: code, Value: v})
		}
	}
	// the closing brace; json.Unmarshal-style validity of the rest is the caller's (Load reads a whole value)
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	return out, nil
}
