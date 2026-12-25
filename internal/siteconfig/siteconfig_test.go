package siteconfig

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/perspective-team/fms-be/internal/testvec"
)

func TestVectors(t *testing.T) {
	testvec.Run(t, "siteconfig", map[string]testvec.Handler{
		"loadSiteConfig": vecLoadSiteConfig,
		"initialStatus":  vecInitialStatus,
		"mergeRules":     vecMergeRules,
		"mergeTargets":   vecMergeTargets,
	})
}

// same compares the expected JSON with got after both are decoded with UseNumber, so numbers compare as the
// text both encoders print (shortest round trip form). Arrays keep their order; the exporter writes per_shift
// as [code, value] pairs for that reason.
func same(t *testing.T, out json.RawMessage, got any) {
	t.Helper()
	g, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("marshal got: %v", err)
	}
	if want, have := decodeNumbers(t, out), decodeNumbers(t, g); !reflect.DeepEqual(want, have) {
		t.Errorf("got  %s\nwant %s", g, out)
	}
}

func decodeNumbers(t *testing.T, raw []byte) any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return v
}

type pair [2]any

func pairs(ts []Target) []pair {
	out := make([]pair, 0, len(ts))
	for _, x := range ts {
		out = append(out, pair{x.Code, x.Value})
	}
	return out
}

type profileIn struct {
	Profile string `json:"profile"`
}

type overridesIn struct {
	Profile   string          `json:"profile"`
	Overrides json.RawMessage `json:"overrides"`
}

func mustLoad(t *testing.T, profile string) Config {
	t.Helper()
	c, err := Load(profile)
	if err != nil {
		t.Fatalf("Load(%s): %v", profile, err)
	}
	return c
}

func vecLoadSiteConfig(t *testing.T, in, out json.RawMessage) {
	var p profileIn
	testvec.Decode(t, in, &p)
	c := mustLoad(t, p.Profile)
	same(t, out, struct {
		Site    Site  `json:"site"`
		Rules   Rules `json:"rules"`
		Targets struct {
			PerShift []pair `json:"per_shift"`
		} `json:"targets"`
	}{c.Site, c.Rules, struct {
		PerShift []pair `json:"per_shift"`
	}{pairs(c.Targets.PerShift)}})
}

func vecInitialStatus(t *testing.T, in, out json.RawMessage) {
	var p profileIn
	testvec.Decode(t, in, &p)
	got, err := InitialStatus(p.Profile)
	if err != nil {
		t.Fatal(err)
	}
	same(t, out, got)
}

func vecMergeRules(t *testing.T, in, out json.RawMessage) {
	var c overridesIn
	testvec.Decode(t, in, &c)
	got, err := MergeRules(mustLoad(t, c.Profile).Rules, c.Overrides)
	if err != nil && !errors.Is(err, ErrInvalidOverrides) {
		t.Fatalf("unexpected error: %v", err)
	}
	same(t, out, struct {
		Valid bool  `json:"valid"`
		Rules Rules `json:"rules"`
	}{err == nil, got})
}

func vecMergeTargets(t *testing.T, in, out json.RawMessage) {
	var c overridesIn
	testvec.Decode(t, in, &c)
	got, err := MergeTargets(mustLoad(t, c.Profile).Targets.PerShift, c.Overrides)
	if err != nil && !errors.Is(err, ErrInvalidOverrides) {
		t.Fatalf("unexpected error: %v", err)
	}
	same(t, out, struct {
		Valid    bool   `json:"valid"`
		PerShift []pair `json:"per_shift"`
	}{err == nil, pairs(got)})
}

func TestUnknownProfile(t *testing.T) {
	const want = "profil site tidak dikenal: xyz"
	if _, err := Load("xyz"); !errors.Is(err, ErrUnknownProfile) || err.Error() != want {
		t.Errorf("Load: got %v, want %q", err, want)
	}
	if _, err := InitialStatus("xyz"); !errors.Is(err, ErrUnknownProfile) || err.Error() != want {
		t.Errorf("InitialStatus: got %v, want %q", err, want)
	}
}

// Overrides are not applied in place and an absent value changes nothing (the worker passes nil when site_setting has no row).
func TestMergeKeepsBase(t *testing.T) {
	c := mustLoad(t, "bka")
	before := c.Rules.Overspeed.ToleranceKmh
	got, err := MergeRules(c.Rules, json.RawMessage(`{"overspeed":{"tolerance_kmh":9}}`))
	if err != nil || got.Overspeed.ToleranceKmh != 9 || c.Rules.Overspeed.ToleranceKmh != before {
		t.Errorf("merge: got %v (err %v), base now %v, was %v", got.Overspeed.ToleranceKmh, err, c.Rules.Overspeed.ToleranceKmh, before)
	}
	same0, err := MergeRules(c.Rules, nil)
	if err != nil || !reflect.DeepEqual(same0, c.Rules) {
		t.Errorf("nil overrides: err %v, changed %v", err, !reflect.DeepEqual(same0, c.Rules))
	}
	ts, err := MergeTargets(c.Targets.PerShift, nil)
	if err != nil || !reflect.DeepEqual(ts, c.Targets.PerShift) {
		t.Errorf("nil target overrides: %v, %v", ts, err)
	}
	if _, err := MergeTargets(c.Targets.PerShift, json.RawMessage(`{"OB":1} x`)); !errors.Is(err, ErrInvalidOverrides) {
		t.Errorf("trailing text: got %v, want ErrInvalidOverrides", err)
	}
}

// The profile list of Pengaturan shows the region from site.json and the label of the commodity profile (the id when the
// file has no label for it).
func TestProfileTexts(t *testing.T) {
	for _, c := range []struct{ profile, region, commodity, label string }{
		{"bka", "Kutai Kartanegara, Kalimantan Timur", "coal", "Batubara"},
		{"wbn", "Halmahera Tengah, Maluku Utara", "nickel_wbn", "Nikel laterit (WBN)"},
		{"mbma", "Morowali, Sulawesi Tengah", "nickel_mbma", "Nikel saprolit (MBMA hauling)"},
	} {
		cfg := mustLoad(t, c.profile)
		got, err := CommodityLabel(c.profile)
		if cfg.Region != c.region || cfg.CommodityProfile != c.commodity || err != nil || got != c.label {
			t.Errorf("%s: region %q, commodity %q, label %q (%v)", c.profile, cfg.Region, cfg.CommodityProfile, got, err)
		}
	}
	if _, err := CommodityLabel("xyz"); !errors.Is(err, ErrUnknownProfile) {
		t.Errorf("unknown profile: %v", err)
	}
}

// Each profile has a layout file; a profile without one would use the bka file (profilePath).
func TestLayoutFiles(t *testing.T) {
	bka, err := Layout("bka")
	if err != nil || !bytes.HasPrefix(bka, []byte(`{"type":"FeatureCollection","features":[`)) {
		t.Fatalf("bka: %v", err)
	}
	for _, p := range []string{"wbn", "mbma"} {
		if own, err := Layout(p); err != nil || bytes.Equal(bka, own) {
			t.Errorf("%s has its own layout: %v", p, err)
		}
	}
	if _, err := Layout("xyz"); !errors.Is(err, ErrUnknownProfile) {
		t.Errorf("unknown profile: %v", err)
	}
}

// site-meta.json of every profile parses (Meta panics on a broken one) and has the numbers of the old file.
func TestMeta(t *testing.T) {
	bka := SiteMeta{Bounds: [4]float64{116.82, -0.64, 116.877496, -0.597268}, Center: [2]float64{116.848748, -0.618634}, SizeM: &[2]float64{6400, 4725}}
	mbma := SiteMeta{
		Bounds: [4]float64{121.793494, -3.055519, 122.220245, -2.797252}, Center: [2]float64{122.006869, -2.926386},
		SizeM: &[2]float64{47443.9, 28557.7},
	}
	for profile, want := range map[string]SiteMeta{"bka": bka, "mbma": mbma, "": bka, "xyz": bka} {
		if got := Meta(profile); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: %+v (size %v), want %+v", profile, got, got.SizeM, want)
		}
	}
	if got := Meta("wbn").Bounds; got != bka.Bounds {
		t.Errorf("wbn bounds %v", got)
	}
}

// RuleOverrides and TargetOverrides read the stored values like the schemas: in schema order for rules, stored order for
// targets, everything refused as a whole.
func TestOverrideReaders(t *testing.T) {
	hits, err := RuleOverrides(json.RawMessage(`{"offline":{"timeout_s":90},"fuel":{"refuel_reconciliation_pct":7.5},"overspeed":{"min_duration_s":8,"tolerance_kmh":4},"junk":1}`))
	want := []RuleOverride{{"overspeed", "tolerance_kmh", 4}, {"overspeed", "min_duration_s", 8}, {"fuel", "refuel_reconciliation_pct", 7.5}, {"offline", "timeout_s", 90}}
	if err != nil || !reflect.DeepEqual(hits, want) {
		t.Errorf("rules: %v (%v), want %v", hits, err, want)
	}
	for _, bad := range []string{`{"overspeed":{"tolerance_kmh":16}}`, `{"idle":{"min_minutes":1.5}}`, `{"idle":null}`, `[]`, `{"offline":{"timeout_s":"60"}}`} {
		if hits, err := RuleOverrides(json.RawMessage(bad)); !errors.Is(err, ErrInvalidOverrides) || len(hits) != 0 {
			t.Errorf("%s: %v, %v", bad, hits, err)
		}
	}
	ts, err := TargetOverrides(json.RawMessage(`{"NEWM":100,"OB":9000}`))
	if err != nil || !reflect.DeepEqual(ts, []Target{{"NEWM", 100}, {"OB", 9000}}) {
		t.Errorf("targets: %v (%v)", ts, err)
	}
	for _, bad := range []string{`{"ob":1}`, `{"OB":-1}`, `{"OB":1000001}`, `{"OB":"1"}`, `[]`} {
		if _, err := TargetOverrides(json.RawMessage(bad)); !errors.Is(err, ErrInvalidOverrides) {
			t.Errorf("%s: %v", bad, err)
		}
	}
	if !ValidMaterialCode("OB") || !ValidMaterialCode("LIM_2") || ValidMaterialCode("1AB") || ValidMaterialCode("ob") || ValidMaterialCode("A") {
		t.Error("ValidMaterialCode")
	}
}

// RuleBounds is the range table of ruleOverridesSchema, in schema order, with the way to read the site.json value.
func TestRuleBounds(t *testing.T) {
	c := mustLoad(t, "bka")
	var got []string
	for _, b := range RuleBounds() {
		got = append(got, b.Section+"."+b.Key)
		if b.Min >= b.Max || b.Base(c.Rules) < b.Min || b.Base(c.Rules) > b.Max {
			t.Errorf("%s.%s: base %v outside %v..%v", b.Section, b.Key, b.Base(c.Rules), b.Min, b.Max)
		}
	}
	want := []string{"overspeed.tolerance_kmh", "overspeed.min_duration_s", "idle.min_minutes", "fuel.standard_deviation_pct", "fuel.refuel_reconciliation_pct", "offline.timeout_s"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("order %v, want %v", got, want)
	}
}

// ishomaWindowMinutes (S:shift-schedule.ts) of both profiles: duration 60 times 2 groups, for DS and NS.
func TestIshomaWindowMin(t *testing.T) {
	for _, p := range []string{"bka", "wbn", "mbma"} {
		s := mustLoad(t, p).Schedule
		if got := s.IshomaWindowMin(); got != 120 {
			t.Errorf("%s: window %d, want 120", p, got)
		}
		if len(s.Ishoma) != 2 || s.Ishoma[0].Shift != "DS" || s.Ishoma[0].DurationMin != 60 || s.Ishoma[0].StaggeredGroups != 2 {
			t.Errorf("%s: ishoma %+v", p, s.Ishoma)
		}
	}
	if got := (Schedule{}).IshomaWindowMin(); got != 0 {
		t.Errorf("no ishoma: window %d, want 0", got)
	}
}
