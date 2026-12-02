package testvec

import (
	"encoding/json"
	"math"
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
	r = &recorder{}
	Abs(r, "x", 5, math.NaN(), 0.1)
	if !r.failed {
		t.Error("Abs passed NaN")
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
