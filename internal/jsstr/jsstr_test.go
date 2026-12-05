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

func TestLenAndSlice(t *testing.T) {
	s := "ab\U0001F600c" // the emoji is 2 UTF-16 units
	if n := Len(s); n != 5 {
		t.Errorf("Len = %d, want 5", n)
	}
	for n, want := range map[int]string{0: "", 2: "ab", 3: "ab", 4: "ab\U0001F600", 5: s, 9: s} {
		if got := Slice(s, n); got != want {
			t.Errorf("Slice(%d) = %q, want %q", n, got, want)
		}
	}
}
