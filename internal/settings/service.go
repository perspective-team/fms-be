package settings

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/platform/redisx"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/siteclock"
	"github.com/perspective-team/fms-be/internal/siteconfig"
	"github.com/perspective-team/fms-be/internal/sitestate"
	"github.com/perspective-team/fms-be/internal/unitops"
)

// Names written to Redis, and how long a save waits for them.
const (
	opsRulesChanged = "rules_changed"
	uiSiteChanged   = "site_changed"
	kindRules       = "rules"
	kindTimezone    = "timezone"
	// afterCommitWait is afterCommit's `ms`: the data is saved, so a slow or dead Redis must not hold the answer.
	afterCommitWait = time.Second
)

// siteChangedData is `data` of the UI event site_changed (S:ui-events.ts:161); the id the worker adds is not set here.
type siteChangedData struct {
	Kind string `json:"kind"`
}

// auditData is `data` of the settings_update audit row: timezone only when the request had a display part.
type auditData struct {
	Rules    SettingsRuleOverrides  `json:"rules"`
	Targets  jsjson.Object[float64] `json:"targets"`
	Timezone *string                `json:"timezone,omitempty"`
}

func profileOf(ctx context.Context) string {
	if p := sitestate.From(ctx).Profile; p != "" {
		return p
	}
	return sitestate.DefaultProfile
}

// parseDisplay is displaySettingsSchema.safeParse(...).data.timezone: "" for no value or one the schema refuses.
func parseDisplay(raw json.RawMessage) string {
	var v struct {
		Timezone *string `json:"timezone"`
	}
	if json.Unmarshal(raw, &v) != nil || v.Timezone == nil || !slices.Contains(sitestate.DisplayTimeZones, *v.Timezone) {
		return ""
	}
	return *v.Timezone
}

// baseTargets is `defaultTargets`: the target per shift of every material (active or not), site.json's value, 0 for a
// material site.json does not know. Order: the material list.
func baseTargets(base siteconfig.Config, codes []string) []siteconfig.Target {
	out := make([]siteconfig.Target, len(codes))
	for i, c := range codes {
		out[i].Code = c
		if j := slices.IndexFunc(base.Targets.PerShift, func(t siteconfig.Target) bool { return t.Code == c }); j >= 0 {
			out[i].Value = base.Targets.PerShift[j].Value
		}
	}
	return out
}

func targetObject(ts []siteconfig.Target) jsjson.Object[float64] {
	var o jsjson.Object[float64]
	for _, t := range ts {
		o.Set(t.Code, t.Value)
	}
	return o
}

// rulesView is `pick(r)`: the values Pengaturan shows, every one set.
func rulesView(r siteconfig.Rules) SettingsRuleOverrides {
	var out SettingsRuleOverrides
	for _, b := range siteconfig.RuleBounds() {
		v := jsjson.Num(b.Base(r))
		out.put(b.Section, b.Key, &v)
	}
	return out
}

// Get is get(): the defaults of site.json, what is stored and what applies, with when and by whom it was last saved.
func (s *Service) Get(ctx context.Context) (*SettingsView, error) {
	base, err := siteconfig.Load(profileOf(ctx))
	if err != nil {
		return nil, err
	}
	loaded, err := loadOverrides(ctx, s.pool)
	if err != nil {
		return nil, err
	}
	at, by, err := lastUpdate(ctx, s.pool)
	if err != nil {
		return nil, err
	}
	codes, err := materialCodes(ctx, s.pool)
	if err != nil {
		return nil, err
	}
	// a value the schema refuses is ignored as a whole (loadSettings), a target of a material that is gone is dropped
	var ruleOv SettingsRuleOverrides
	hits, _ := siteconfig.RuleOverrides(loaded.rules)
	for _, h := range hits {
		v := jsjson.Num(h.Value)
		ruleOv.put(h.Section, h.Key, &v)
	}
	stored, _ := siteconfig.TargetOverrides(loaded.targets)
	stored = slices.DeleteFunc(stored, func(t siteconfig.Target) bool { return !slices.Contains(codes, t.Code) })
	defaults := baseTargets(base, codes)
	effective := slices.Clone(defaults)
	for i, d := range effective {
		if j := slices.IndexFunc(stored, func(t siteconfig.Target) bool { return t.Code == d.Code }); j >= 0 {
			effective[i].Value = stored[j].Value
		}
	}
	rules, _ := siteconfig.MergeRules(base.Rules, loaded.rules) // refused overrides: the base rules
	siteTZ, tz := base.Site.Timezone, parseDisplay(loaded.display)
	v := &SettingsView{
		Defaults:  SettingsValues{Rules: rulesView(base.Rules), Targets: targetObject(defaults), Timezone: siteTZ},
		Effective: SettingsValues{Rules: rulesView(rules), Targets: targetObject(effective), Timezone: siteTZ},
		Overrides: SettingsOverrides{Rules: ruleOv, Targets: targetObject(stored)},
		UpdatedBy: by,
	}
	if tz != "" {
		v.Overrides.Display.Timezone = &tz
		v.Effective.Timezone = tz
	}
	if at != nil {
		t := jsjson.Time(*at)
		v.UpdatedAt = &t
	}
	return v, nil
}

// stripRules keeps only the values that differ from site.json (a rule equal to its default is not stored).
func stripRules(in *SettingsRuleOverrides, base siteconfig.Rules) SettingsRuleOverrides {
	var out SettingsRuleOverrides
	for _, b := range siteconfig.RuleBounds() {
		if v := in.get(b); v != nil && float64(*v) != b.Base(base) {
			out.put(b.Section, b.Key, v)
		}
	}
	return out
}

// Save is save(): the overrides that differ from site.json are stored (the same as the default is dropped), the target of
// the running shift and the later ones follow, and the worker, the other screens and the tablets are told. input is a
// body that passed Resolve.
func (s *Service) Save(ctx context.Context, in *SettingsSaveBody, actor string) (*SettingsView, error) {
	base, err := siteconfig.Load(profileOf(ctx))
	if err != nil {
		return nil, err
	}
	rules := stripRules(in.Rules, base.Rules)
	codes, err := materialCodes(ctx, s.pool)
	if err != nil {
		return nil, err
	}
	for _, c := range in.targets.Keys() {
		if !slices.Contains(codes, c) {
			return nil, apperr.New(apperr.CodeMaterialUnknown,
				i18n.Tr(ctx, "Material {0} tidak ada. Muat ulang halaman Pengaturan lalu coba lagi.", c), nil)
		}
	}
	defaults := baseTargets(base, codes)
	// only what differs from the default is stored (a 0 for a new material is not)
	var targets jsjson.Object[float64]
	perShift := slices.Clone(defaults)
	for _, c := range in.targets.Keys() {
		v, _ := in.targets.Get(c)
		i := slices.IndexFunc(defaults, func(t siteconfig.Target) bool { return t.Code == c })
		if v != defaults[i].Value {
			targets.Set(c, v)
			perShift[i].Value = v
		}
	}
	now := siteclock.Now(ctx, s.rdb)
	sh := sitestate.From(ctx).Calendar.At(now)
	// the display zone: left out is not changed, the site's own zone is stored as nothing
	siteTZ := base.Site.Timezone
	loaded, err := loadOverrides(ctx, s.pool)
	if err != nil {
		return nil, err
	}
	prevTZ := parseDisplay(loaded.display)
	if prevTZ == "" {
		prevTZ = siteTZ
	}
	tz := in.timezone()
	if tz == "" {
		tz = prevTZ
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.saveAll(ctx, tx, in, actor, rules, targets, siteTZ, tz); err != nil {
			return err
		}
		return updateTargetsFrom(ctx, tx, sh.ShiftDate, string(sh.Code), perShift)
	})
	if err != nil {
		return nil, err
	}
	s.Invalidate()
	s.site.InvalidateDisplay()
	s.afterCommit(ctx, func(ctx context.Context) error {
		ev := realtime.OpsRulesChanged{OpsBase: realtime.OpsBase{TS: jsjson.ISO(now), Actor: actor, Type: opsRulesChanged}}
		if err := unitops.PublishOps(ctx, s.rdb, ev); err != nil {
			return err
		}
		if err := s.siteChanged(ctx, kindRules); err != nil {
			return err
		}
		// every screen (control room and tablet) draws the clock again in the new zone
		if tz != prevTZ {
			return s.siteChanged(ctx, kindTimezone)
		}
		return nil
	})
	return s.Get(ctx)
}

// saveAll writes the three settings and the audit row in the save transaction.
func (s *Service) saveAll(ctx context.Context, tx pgx.Tx, in *SettingsSaveBody, actor string, rules SettingsRuleOverrides,
	targets jsjson.Object[float64], siteTZ, tz string,
) error {
	for _, kv := range []struct {
		key string
		val any
	}{{keyRules, rules}, {keyTargets, targets}} {
		b, err := jsjson.Marshal(kv.val)
		if err != nil {
			return err
		}
		if err := saveSetting(ctx, tx, kv.key, b, actor); err != nil {
			return err
		}
	}
	audited := auditData{Rules: rules, Targets: targets}
	if in.Display != nil {
		var display SettingsDisplayView
		if tz != siteTZ {
			display.Timezone = &tz
		}
		b, err := jsjson.Marshal(display)
		if err != nil {
			return err
		}
		if err := saveSetting(ctx, tx, keyDisplay, b, actor); err != nil {
			return err
		}
		audited.Timezone = &tz
	}
	b, err := jsjson.Marshal(audited)
	if err != nil {
		return err
	}
	return audit(ctx, tx, actor, b)
}

func (s *Service) siteChanged(ctx context.Context, kind string) error {
	return realtime.Publish(ctx, s.rdb, realtime.Event{Type: uiSiteChanged, Data: siteChangedData{Kind: kind}}, "")
}

// afterCommit is afterCommit(): work after the commit (tell the worker, the simulator, the browsers). The data is saved,
// so a failure or a Redis that is not answering must not hold the response (the admin would save again and the data would
// double): it waits at most afterCommitWait, then the problem is only logged.
func (s *Service) afterCommit(ctx context.Context, fn func(context.Context) error) {
	_, err := redisx.Race(ctx, afterCommitWait, func(ctx context.Context) (struct{}, error) { return struct{}{}, fn(ctx) })
	if err != nil {
		slog.WarnContext(ctx, "kabar pengaturan gagal, data sudah tersimpan", "err", err)
	}
}
