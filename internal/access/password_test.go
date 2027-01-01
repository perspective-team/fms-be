package access

import (
	"strings"
	"testing"
)

func TestPasswordProblem(t *testing.T) {
	for pw, want := range map[string]string{
		strings.Repeat("a", 11): "minimal 12 karakter",
		strings.Repeat("a", 12): "",
		strings.Repeat("a", 72): "",
		strings.Repeat("a", 73): "maksimal 72 byte",
		strings.Repeat("é", 36): "",
		strings.Repeat("é", 37): "maksimal 72 byte",
	} {
		if got := PasswordProblem(pw); got != want {
			t.Errorf("%q = %q, want %q", pw, got, want)
		}
	}
}

func TestValidUsername(t *testing.T) {
	for id, want := range map[string]bool{
		"abc": true, "budi.s_1-a": true, strings.Repeat("a", 32): true,
		"ab": false, "Budi": false, "a b c": false, strings.Repeat("a", 33): false, "": false, "abc\n": false,
	} {
		if got := ValidUsername(id); got != want {
			t.Errorf("%q = %v, want %v", id, got, want)
		}
	}
}
