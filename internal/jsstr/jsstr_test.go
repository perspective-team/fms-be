package jsstr

import (
	"math"
	"testing"
)

// The expected values are what node prints for Number(s).
func TestToNumber(t *testing.T) {
	for s, want := range map[string]float64{
		"": 0, " ": 0, "7": 7, " 7 ": 7, " 7　": 7, "1e1": 10, "1E1": 10, ".5": 0.5, "5.": 5, "+5": 5, "-5": -5, "+.5e1": 5,
		"00": 0, "010": 10, "0x5": 5, "0XfF": 255, "0o7": 7, "0o17": 15, "0b11": 3, "1e3": 1000, "1e400": math.Inf(1), "-1e400": math.Inf(-1),
		"Infinity": math.Inf(1), "+Infinity": math.Inf(1), "-Infinity": math.Inf(-1),
	} {
		if got := ToNumber(s); got != want {
			t.Errorf("ToNumber(%q) = %v, want %v", s, got, want)
		}
	}
	for _, s := range []string{"abc", "8abc", "1_0", "0x", "0x1g", "0x1_0", "-0x5", "+0x5", "infinity", "Inf", "NaN", "1e", ".", "1,5", "0b2", "0o8", "-0x10", "--1", "1 2"} {
		if got := ToNumber(s); !math.IsNaN(got) {
			t.Errorf("ToNumber(%q) = %v, want NaN", s, got)
		}
	}
}

func TestTrim(t *testing.T) {
	// BOM, NBSP, ideographic space and line separator are trimmed; U+0085 is not (JS keeps it)
	if got := Trim(string(rune(0xFEFF)) + "\u00A0\u3000 a b" + string(rune(0x2028)) + "\t"); got != "a b" {
		t.Errorf("Trim = %q", got)
	}
	if got := Trim("\u0085a"); got != "\u0085a" {
		t.Errorf("Trim(U+0085 a) = %q", got)
	}
}

func TestCodePointsAndSlice(t *testing.T) {
	s := "ab\U0001F600c" // the emoji is 1 code point (zod length) but 2 UTF-16 units (slice)
	if n := CodePoints(s); n != 4 {
		t.Errorf("CodePoints = %d, want 4", n)
	}
	for n, want := range map[int]string{0: "", 2: "ab", 3: "ab", 4: "ab\U0001F600", 5: s, 9: s} {
		if got := Slice(s, n); got != want {
			t.Errorf("Slice(%d) = %q, want %q", n, got, want)
		}
	}
}
