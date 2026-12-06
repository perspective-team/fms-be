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

// ishomaWindowMinutes (S:shift-schedule.ts) of both profiles: duration 60 times 2 groups, for DS and NS.
func TestIshomaWindowMin(t *testing.T) {
	for _, p := range []string{"bka", "wbn"} {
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
