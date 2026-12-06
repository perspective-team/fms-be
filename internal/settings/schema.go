package settings

import (
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/siteconfig"
	"github.com/perspective-team/fms-be/internal/sitestate"
)

// The `rules` override of Pengaturan (ruleOverridesSchema, S:site-settings.ts:9). The same types are the request body, the
// stored value and the `overrides.rules` of the response; every field is optional and a group left out is not listed.
// The DTO names are unique across the api on purpose: Huma names a schema after its Go type.

// SettingsOverspeedRules is `overspeed`.
type SettingsOverspeedRules struct {
	ToleranceKmh *jsjson.Num `json:"tolerance_kmh,omitempty" doc:"Whole number 0 to 15."`
	MinDurationS *jsjson.Num `json:"min_duration_s,omitempty" doc:"Whole number 1 to 60."`
}

// SettingsIdleRules is `idle`.
type SettingsIdleRules struct {
	MinMinutes *jsjson.Num `json:"min_minutes,omitempty" doc:"Whole number 1 to 60."`
}

// SettingsFuelRules is `fuel`.
type SettingsFuelRules struct {
	StandardDeviationPct    *jsjson.Num `json:"standard_deviation_pct,omitempty" doc:"Number 1 to 50."`
	RefuelReconciliationPct *jsjson.Num `json:"refuel_reconciliation_pct,omitempty" doc:"Number 1 to 30."`
}

// SettingsOfflineRules is `offline`.
type SettingsOfflineRules struct {
	TimeoutS *jsjson.Num `json:"timeout_s,omitempty" doc:"Whole number 15 to 600."`
}

// SettingsRuleOverrides is `rules`: only what differs from site.json.
type SettingsRuleOverrides struct {
	Overspeed *SettingsOverspeedRules `json:"overspeed,omitempty"`
	Idle      *SettingsIdleRules      `json:"idle,omitempty"`
	Fuel      *SettingsFuelRules      `json:"fuel,omitempty"`
	Offline   *SettingsOfflineRules   `json:"offline,omitempty"`
}

// ensure makes the group of section when it is missing.
func (r *SettingsRuleOverrides) ensure(section string) {
	switch {
	case section == "overspeed" && r.Overspeed == nil:
		r.Overspeed = &SettingsOverspeedRules{}
	case section == "idle" && r.Idle == nil:
		r.Idle = &SettingsIdleRules{}
	case section == "fuel" && r.Fuel == nil:
		r.Fuel = &SettingsFuelRules{}
	case section == "offline" && r.Offline == nil:
		r.Offline = &SettingsOfflineRules{}
	}
}

// slot is the field of one value of the `rules` override (RuleBound.Section and Key), nil when its group is not set.
// create makes the group when it is missing, so a value can be put in it.
func (r *SettingsRuleOverrides) slot(section, key string, create bool) **jsjson.Num {
	if create {
		r.ensure(section)
	}
	switch {
	case section == "overspeed" && r.Overspeed != nil:
		return pick(key, "tolerance_kmh", &r.Overspeed.ToleranceKmh, &r.Overspeed.MinDurationS)
	case section == "idle" && r.Idle != nil:
		return &r.Idle.MinMinutes
	case section == "fuel" && r.Fuel != nil:
		return pick(key, "standard_deviation_pct", &r.Fuel.StandardDeviationPct, &r.Fuel.RefuelReconciliationPct)
	case section == "offline" && r.Offline != nil:
		return &r.Offline.TimeoutS
	}
	return nil
}

// pick is a or b: a when key is first.
func pick(key, first string, a, b **jsjson.Num) **jsjson.Num {
	if key == first {
		return a
	}
	return b
}

// get is the value of one rule, nil when it is not set.
func (r *SettingsRuleOverrides) get(b siteconfig.RuleBound) *jsjson.Num {
	if p := r.slot(b.Section, b.Key, false); p != nil {
		return *p
	}
	return nil
}

// put sets one rule.
func (r *SettingsRuleOverrides) put(section, key string, v *jsjson.Num) {
	*r.slot(section, key, true) = v
}

// SettingsDisplayBody is `display` of the request: the display zone, checked by Resolve (zod's enum says "invalid
// option" for any wrong value, also a wrong type).
type SettingsDisplayBody struct {
	Timezone any `json:"timezone,omitempty" doc:"Optional. Asia/Jakarta (WIB), Asia/Makassar (WITA) or Asia/Jayapura (WIT). Left out: not changed."`
}

// SettingsSaveBody is saveSettingsSchema. rules and targets are required, display is optional; a missing key is reported by
// Resolve in zod's words and order.
type SettingsSaveBody struct {
	Rules *SettingsRuleOverrides `json:"rules,omitempty" doc:"Required. Rule overrides; a value equal to site.json is not stored."`
	// RawTargets is any JSON value that Resolve reads in key order: zod's record says "expected record" for a non-object
	// and keeps the order of the keys, which a Go map does not.
	RawTargets json.RawMessage      `json:"targets,omitempty" doc:"Required. Object: target per shift by material code (^[A-Z][A-Z0-9_]{1,9}$), 0 to 1000000; a value equal to the default is not stored."`
	Display    *SettingsDisplayBody `json:"display,omitempty"`

	targets jsjson.Object[float64] // RawTargets after Resolve
}

// Zod's texts of the issues Resolve reports (Indonesian; internal/i18n/en.go has zod's English).
const (
	msgNoObject   = "Input tidak valid: diharapkan object, diterima undefined"
	msgNoRecord   = "Input tidak valid: diharapkan record, diterima undefined"
	msgInvalidKey = "Kunci tidak valid di record"

	maxTarget = 1_000_000 // targetOverridesSchema .max(1_000_000)
)

// issue is one zod issue at a body path, the text through the dictionary.
func issue(ctx huma.Context, path, text string) []error {
	return []error{&huma.ErrorDetail{Location: "body." + path, Message: i18n.Tr(ctx.Context(), text)}}
}

// numIssue is the first of zod's `z.number().int().min().max()` checks that fails for v, in the Huma words httpx renders
// as zod text (a non-whole number is "expected int, received number"). nil when v is fine or not set.
func numIssue(path string, v *jsjson.Num, lo, hi float64, integer bool) []error {
	if v == nil {
		return nil
	}
	f := float64(*v)
	d := &huma.ErrorDetail{Location: "body." + path}
	switch {
	case integer && f != math.Trunc(f):
		d.Message, d.Value = "expected integer", f
	case f < lo:
		d.Message = "expected number >= " + strconv.FormatFloat(lo, 'f', -1, 64)
	case f > hi:
		d.Message = "expected number <= " + strconv.FormatFloat(hi, 'f', -1, 64)
	default:
		return nil
	}
	return []error{d}
}

// Resolve reports the zod issues of saveSettingsSchema in key order (rules, targets, display), the first one only.
// shortcut: a JSON null is read like a missing key where Huma skips it in an optional field and zod refuses it: a null
// number (`"tolerance_kmh": null`), a null group (`"overspeed": null`), `"rules": null` (answered "received undefined",
// zod says null), `"display": null` and `"display": {"timezone": null}` (read as not sent, zod: invalid option). Only
// `targets` reads the raw value, so null there is right. Upgrade to json.RawMessage fields if a client ever sends null.
func (b *SettingsSaveBody) Resolve(ctx huma.Context) []error {
	if b.Rules == nil {
		return issue(ctx, "rules", msgNoObject)
	}
	for _, r := range siteconfig.RuleBounds() {
		path := "rules." + r.Section + "." + r.Key
		if errs := numIssue(path, b.Rules.get(r), r.Min, r.Max, r.Integer); errs != nil {
			return errs
		}
	}
	if errs := b.resolveTargets(ctx); errs != nil {
		return errs
	}
	if d := b.Display; d != nil && d.Timezone != nil {
		if tz, ok := d.Timezone.(string); !ok || !slices.Contains(sitestate.DisplayTimeZones, tz) {
			// Value "" (a string) makes httpx quote the options, as zod does for a string input
			return []error{&huma.ErrorDetail{
				Location: "body.display.timezone", Message: `expected value to be one of "` + strings.Join(sitestate.DisplayTimeZones, ", ") + `"`, Value: "",
			}}
		}
	}
	return nil
}

// resolveTargets is `z.record(z.string().regex(MATERIAL_CODE_RE), z.number().min(0).max(1_000_000))` over the keys in
// the order they were sent: a bad key is "invalid key" and skips its value, like zod's record.
func (b *SettingsSaveBody) resolveTargets(ctx huma.Context) []error {
	if len(b.RawTargets) == 0 {
		return issue(ctx, "targets", msgNoRecord)
	}
	var whole any
	if err := json.Unmarshal(b.RawTargets, &whole); err != nil {
		return issue(ctx, "targets", msgNoRecord) // not reached: the body was parsed as JSON already
	}
	if _, isObject := whole.(map[string]any); !isObject {
		return []error{&huma.ErrorDetail{Location: "body.targets", Message: "expected record", Value: whole}}
	}
	var entries jsjson.Object[any]
	if err := json.Unmarshal(b.RawTargets, &entries); err != nil {
		return issue(ctx, "targets", msgNoRecord)
	}
	b.targets = jsjson.Object[float64]{}
	for _, code := range entries.Keys() {
		path := "targets." + code
		if !siteconfig.ValidMaterialCode(code) {
			return issue(ctx, path, msgInvalidKey)
		}
		v, _ := entries.Get(code)
		f, isNum := v.(float64)
		if !isNum {
			return []error{&huma.ErrorDetail{Location: "body." + path, Message: "expected number", Value: v}}
		}
		n := jsjson.Num(f)
		if errs := numIssue(path, &n, 0, maxTarget, false); errs != nil {
			return errs
		}
		b.targets.Set(code, f)
	}
	return nil
}

// timezone is the display zone of the body, "" when it is left out.
func (b *SettingsSaveBody) timezone() string {
	if b.Display == nil || b.Display.Timezone == nil {
		return ""
	}
	return b.Display.Timezone.(string) //nolint:forcetypeassert // Resolve checked it
}

// ---- response ----

// SettingsValues is `defaults` and `effective`: the rules, the target per shift of every material and the display zone.
type SettingsValues struct {
	Rules    SettingsRuleOverrides  `json:"rules" doc:"Every value set."`
	Targets  jsjson.Object[float64] `json:"targets" doc:"Material code to target per shift, every material, in the order of the material list."`
	Timezone string                 `json:"timezone"`
}

// SettingsDisplayView is `overrides.display`.
type SettingsDisplayView struct {
	Timezone *string `json:"timezone,omitempty"`
}

// SettingsOverrides is what is stored: rules and targets that differ from the defaults, and the display zone.
type SettingsOverrides struct {
	Rules   SettingsRuleOverrides  `json:"rules"`
	Targets jsjson.Object[float64] `json:"targets"`
	Display SettingsDisplayView    `json:"display"`
}

// SettingsView is `data` of GET and PUT /api/settings.
type SettingsView struct {
	Defaults  SettingsValues    `json:"defaults"`
	Effective SettingsValues    `json:"effective"`
	Overrides SettingsOverrides `json:"overrides"`
	UpdatedAt *jsjson.Time      `json:"updatedAt"`
	UpdatedBy *string           `json:"updatedBy"`
}
