package testvec

import (
	"encoding/json"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestNumDecodesSpecials(t *testing.T) {
	var got []Num
	if err := json.Unmarshal([]byte(`[1.5, "NaN", "Infinity", "-Infinity", "-0", 0]`), &got); err != nil {
		t.Fatal(err)
	}
	want := []float64{1.5, math.NaN(), math.Inf(1), math.Inf(-1), math.Copysign(0, -1), 0}
	if len(got) != len(want) {
		t.Fatalf("len %d, want %d", len(got), len(want))
	}
	for i := range want {
		Exact(t, "num", want[i], float64(got[i]))
	}
	var n Num
	if err := json.Unmarshal([]byte(`"nope"`), &n); err == nil {
		t.Error("unknown string decoded without error")
	}
}

// recorder notes a failure instead of failing the test; only the methods the checks call are real.
type recorder struct {
	testing.TB
	failed bool
}

func (r *recorder) Helper()               {}
func (r *recorder) Errorf(string, ...any) { r.failed = true }
func (r *recorder) Fatalf(string, ...any) { r.failed = true }

func TestExactSeparatesNegativeZero(t *testing.T) {
	negZero := math.Copysign(0, -1)
	cases := []struct {
		name      string
		want, got float64
		fail      bool
	}{
		{"zero vs -0", 0, negZero, true},
		{"-0 vs -0", negZero, negZero, false},
		{"NaN vs NaN", math.NaN(), math.NaN(), false},
		{"NaN vs 0", math.NaN(), 0, true},
		{"1 vs next", 1, math.Nextafter(1, 2), true},
		{"inf vs inf", math.Inf(1), math.Inf(1), false},
	}
	for _, c := range cases {
		r := &recorder{}
		Exact(r, "x", c.want, c.got)
		if r.failed != c.fail {
			t.Errorf("%s: failed=%v, want %v", c.name, r.failed, c.fail)
		}
	}
}

func TestRelAbs(t *testing.T) {
	r := &recorder{}
	Rel(r, "x", 100, 100.0000001, 1e-6)
	Abs(r, "x", 5, 5.05, 0.1)
	Rel(r, "x", math.NaN(), math.NaN(), 1e-6)
	if r.failed {
		t.Error("close values failed")
	}
	r = &recorder{}
	Rel(r, "x", 100, 101, 1e-6)
	if !r.failed {
		t.Error("Rel passed a 1% difference")
	}
	inf, nan := math.Inf(1), math.NaN()
	mismatches := []struct{ want, got float64 }{
		{5, nan}, {inf, 5}, {inf, -inf}, {nan, 1}, {5, inf}, {-inf, inf},
	}
	for _, m := range mismatches {
		r = &recorder{}
		Rel(r, "x", m.want, m.got, 1e-6)
		if !r.failed {
			t.Errorf("Rel passed want %v got %v", m.want, m.got)
		}
		r = &recorder{}
		Abs(r, "x", m.want, m.got, 0.1)
		if !r.failed {
			t.Errorf("Abs passed want %v got %v", m.want, m.got)
		}
	}
}

func TestDecode(t *testing.T) {
	var v struct{ X Num }
	r := &recorder{}
	Decode(r, json.RawMessage(`{"x":"-0"}`), &v)
	if r.failed || !math.Signbit(float64(v.X)) {
		t.Errorf("valid input: failed=%v x=%v", r.failed, v.X)
	}
	for _, raw := range []string{`{"x":1,"extra":2}`, `{"x":`, `{"x":"nope"}`} {
		r = &recorder{}
		Decode(r, json.RawMessage(raw), &v)
		if !r.failed {
			t.Errorf("%s decoded without failing", raw)
		}
	}
}

func TestThrows(t *testing.T) {
	if msg, ok := Throws(json.RawMessage(`{"throws":"boom"}`)); !ok || msg != "boom" {
		t.Errorf("got %q %v", msg, ok)
	}
	for _, out := range []string{`1`, `"x"`, `{"a":1}`, `null`, `[1]`} {
		if _, ok := Throws(json.RawMessage(out)); ok {
			t.Errorf("%s reported as throws", out)
		}
	}
}

func TestCheckHandlers(t *testing.T) {
	h := func(*testing.T, json.RawMessage, json.RawMessage) {}
	handlers := map[string]func(*testing.T, json.RawMessage, json.RawMessage){"round": h, "unused": h}
	err := checkHandlers([]string{"round", "missing", "round"}, handlers)
	if err == nil {
		t.Fatal("no error")
	}
	for _, name := range []string{"missing", "unused"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("error %q does not name %q", err, name)
		}
	}
	if err := checkHandlers([]string{"round"}, map[string]func(*testing.T, json.RawMessage, json.RawMessage){"round": h}); err != nil {
		t.Errorf("unexpected error %v", err)
	}
}

// testedModules are the vector files some package test runs through Run. Add the module here when
// adding testdata/vectors/<module>.json, in the same change as the package test that runs it.
var testedModules = []string{
	"access", "assignment", "channels", "detectors", "dispatch", "dxf", "fit-check", "fleet-draft", "fleet-plan", "fleet-text",
	"format", "geo", "graph", "haul-report", "i18n-data",
	"interpreter", "jsjson", "jsmath", "live-filter", "messages", "mining", "mining-worker", "p2h", "period", "shift-rules",
	"shift", "siteconfig", "sta-location", "unit-period", "urgent", "user-admin", "ingest", "gps-units",
}

func TestEveryVectorFileHasATest(t *testing.T) {
	files, err := filepath.Glob("../../testdata/vectors/*.json")
	if err != nil || len(files) == 0 {
		t.Fatalf("no vector files found: %v", err)
	}
	var have []string
	for _, f := range files {
		have = append(have, strings.TrimSuffix(filepath.Base(f), ".json"))
	}
	slices.Sort(have)
	want := slices.Sorted(slices.Values(testedModules))
	if !slices.Equal(have, want) {
		t.Errorf("vector files %v, tested modules %v: update testedModules and add a package test that calls testvec.Run", have, want)
	}
}
