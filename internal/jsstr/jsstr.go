// Package jsstr holds the JS String behaviour the old zod schemas and controllers relied on: trim, the zod length
// count (code points) and slice (UTF-16 units), with the JS whitespace set. Pure, no IO.
package jsstr

import (
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// Characters of JS WhiteSpace and LineTerminator that are not in Zs.
const (
	byteOrderMark      rune = 0xFEFF
	lineSeparator      rune = 0x2028
	paragraphSeparator rune = 0x2029
)

// IsSpace reports whether String.prototype.trim removes r: the Unicode Zs spaces, tab, vertical tab, form feed,
// no-break space, BOM and the line terminators. unicode.IsSpace differs (it has U+0085, not the BOM).
func IsSpace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', byteOrderMark, lineSeparator, paragraphSeparator:
		return true
	}
	return unicode.Is(unicode.Zs, r)
}

// Trim is String.prototype.trim.
func Trim(s string) string { return strings.TrimFunc(s, IsSpace) }

// unitLen is the UTF-16 length of r; invalid UTF-8 decodes to U+FFFD, one unit.
func unitLen(r rune) int { return max(utf16.RuneLen(r), 1) }

// CodePoints is what zod 4 min, max and length checks count on strings: Unicode code points, not UTF-16 units
// (zod/v4/core/checks.js $ZodCheckMaxLength, util.codePointLength). A lone surrogate decodes to U+FFFD, one point.
func CodePoints(s string) int { return utf8.RuneCountInString(s) }

// Slice is String.prototype.slice(0, n): the first n UTF-16 code units. A surrogate pair cut in half is dropped
// whole (JS would keep a lone surrogate, which jsonb then rejects).
func Slice(s string, n int) string {
	units := 0
	for i, r := range s {
		w := unitLen(r)
		if units+w > n {
			return s[:i]
		}
		units += w
	}
	return s
}
