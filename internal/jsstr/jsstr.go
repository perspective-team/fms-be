// Package jsstr holds the JS String behaviour the old zod schemas and controllers relied on: trim, length and
// slice count UTF-16 code units and use the JS whitespace set. Pure, no IO.
package jsstr

import (
	"strings"
	"unicode"
	"unicode/utf16"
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

// Len is String.prototype.length: UTF-16 code units (what zod's min and max count).
func Len(s string) int {
	n := 0
	for _, r := range s {
		n += unitLen(r)
	}
	return n
}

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
