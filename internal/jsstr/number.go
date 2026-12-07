package jsstr

import (
	"math"
	"regexp"
	"strconv"
	"strings"
)

// decimalRe is a decimal literal JS Number reads: sign, digits with an optional dot, exponent.
var decimalRe = regexp.MustCompile(`^[+-]?(\d+\.?\d*|\.\d+)([eE][+-]?\d+)?$`)

// prefixBase is the radix of the literals 0x, 0o and 0b (no sign allowed, unlike decimals).
var prefixBase = map[byte]int{'x': 16, 'X': 16, 'o': 8, 'O': 8, 'b': 2, 'B': 2} //nolint:mnd // radix of the prefix

// ToNumber is JS Number(s) of a string, what `z.coerce.number()` does to a query value: trimmed (JS whitespace), ""
// is 0, decimals with a sign, a dot and an exponent, Infinity with an optional plus or minus, and the 0x, 0o and 0b
// literals parse; anything else is NaN. A decimal out of range is ±Inf, like JS.
// shortcut: a 0x, 0o or 0b literal over 64 bits is NaN here (JS gives a float); nobody sends one.
func ToNumber(raw string) float64 {
	s := Trim(raw)
	switch s {
	case "":
		return 0
	case "Infinity", "+Infinity":
		return math.Inf(1)
	case "-Infinity":
		return math.Inf(-1)
	}
	if len(s) > 2 && s[0] == '0' { //nolint:mnd // "0x" and at least one digit
		if base, ok := prefixBase[s[1]]; ok {
			u, err := strconv.ParseUint(s[2:], base, 64)
			if err != nil || strings.ContainsRune(s[2:], '_') {
				return math.NaN()
			}
			return float64(u)
		}
	}
	if decimalRe.MatchString(s) {
		f, _ := strconv.ParseFloat(s, 64) // out of range gives ±Inf, like JS
		return f
	}
	return math.NaN()
}
