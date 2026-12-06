package material

import (
	"cmp"
	"strings"
	"unicode"
)

// punctOrder is the order of ASCII punctuation in the ICU root collation, which is below digits and letters.
const punctOrder = " _-,;:!?.'\"()[]{}@*/\\&#%`^+<=>|~$"

// Primary ranks: ASCII punctuation is 0..len(punctOrder), then digits, letters, everything else by code point.
const (
	digitRank  = 100
	letterRank = 200
	otherRank  = 1000
)

func primaryRank(r rune) int {
	switch {
	case r >= '0' && r <= '9':
		return digitRank + int(r-'0')
	case r >= 'a' && r <= 'z':
		return letterRank + int(r-'a')
	case r >= 'A' && r <= 'Z':
		return letterRank + int(r-'A')
	}
	if i := strings.IndexRune(punctOrder, r); i >= 0 {
		return i
	}
	return otherRank + int(r)
}

// localeCompare is JS `a.localeCompare(b)` (ICU root collation) for the ASCII model ids: punctuation, then digits, then
// letters ignoring case, and on a tie lowercase before uppercase. The payload list of a material is sorted with it
// (materials.service.ts:35).
// shortcut: same copy as internal/sitectx (which keeps its own unexported); exact only for ASCII, upgrade both with
// golang.org/x/text/collate if a model id ever has accents.
func localeCompare(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	for i := range min(len(ra), len(rb)) {
		if d := cmp.Compare(primaryRank(ra[i]), primaryRank(rb[i])); d != 0 {
			return d
		}
	}
	if d := cmp.Compare(len(ra), len(rb)); d != 0 {
		return d
	}
	for i := range ra {
		if ra[i] != rb[i] {
			if unicode.IsLower(ra[i]) {
				return -1
			}
			return 1
		}
	}
	return 0
}
