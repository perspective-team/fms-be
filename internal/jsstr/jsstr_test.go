package jsstr

import "testing"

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
