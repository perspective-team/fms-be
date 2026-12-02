// Package jsmath reproduces JavaScript number primitives bit for bit, so ported domain
// code gives the same numbers and strings as the old TypeScript backend.
package jsmath

import (
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
)

const (
	// toFixedLimit is the magnitude from which JS toFixed falls back to String(x).
	toFixedLimit = 1e21
	// maxFixedDigits is the largest digits argument JS toFixed accepts.
	maxFixedDigits = 100
	half           = 0.5
	decimalBase    = 10
)

// Round is JS Math.round: ties go toward +Infinity, and a zero result keeps the sign of x.
// Go math.Round differs for negative ties, and floor(x+0.5) is wrong for 0.49999999999999994.
func Round(x float64) float64 {
	x = float64(x) // explicit conversion rounds: stops arm64 fusing a caller's a*b into x-f below
	f := math.Floor(x)
	if x-f >= half {
		f++
	}
	if f == 0 {
		return math.Copysign(0, x)
	}
	return f
}

// ToFixed is JS Number.prototype.toFixed. It rounds the exact decimal value of the double,
// ties to the larger magnitude. Like the RangeError in JS, digits outside 0..100 panic.
func ToFixed(x float64, digits int) string {
	if digits < 0 || digits > maxFixedDigits {
		panic(fmt.Sprintf("jsmath.ToFixed: digits %d outside 0..%d", digits, maxFixedDigits))
	}
	switch {
	case math.IsNaN(x):
		return "NaN"
	case math.IsInf(x, 1):
		return "Infinity"
	case math.IsInf(x, -1):
		return "-Infinity"
	case math.Abs(x) >= toFixedLimit:
		return strconv.FormatFloat(x, 'g', -1, 64)
	}
	sign := ""
	if x < 0 { // -0 is not < 0, so it prints without a sign, like JS
		sign = "-"
		x = -x
	}
	r := new(big.Rat).SetFloat64(x)
	r.Mul(r, new(big.Rat).SetInt(new(big.Int).Exp(big.NewInt(decimalBase), big.NewInt(int64(digits)), nil)))
	n, rem := new(big.Int).QuoRem(r.Num(), r.Denom(), new(big.Int))
	if new(big.Int).Lsh(rem, 1).Cmp(r.Denom()) >= 0 {
		n.Add(n, big.NewInt(1))
	}
	s := n.String()
	if digits == 0 {
		return sign + s
	}
	if len(s) <= digits {
		s = strings.Repeat("0", digits-len(s)+1) + s
	}
	return sign + s[:len(s)-digits] + "." + s[len(s)-digits:]
}

// Hypot is V8 Math.hypot for two numbers (MathHypot in src/builtins/math.tq):
// Infinity beats NaN, then the values are scaled by the largest and summed with Kahan
// compensation. It can differ from Go math.Hypot in the last bit.
func Hypot(a, b float64) float64 {
	a, b = float64(a), float64(b) // explicit conversion rounds: no FMA fusion with a caller's product
	vals := [2]float64{a, b}
	hasNaN := false
	maxAbs := 0.0
	for i, v := range vals {
		if math.IsNaN(v) {
			hasNaN = true
			vals[i] = 0
			continue
		}
		vals[i] = math.Abs(v)
		maxAbs = max(maxAbs, vals[i])
	}
	switch {
	case math.IsInf(maxAbs, 1):
		return maxAbs
	case hasNaN:
		return math.NaN()
	case maxAbs == 0:
		return 0
	}
	sum, compensation := 0.0, 0.0
	for _, v := range vals {
		n := v / maxAbs
		// float64() stops the compiler fusing n*n-c into one FMA, which V8 does not do.
		summand := float64(n*n) - compensation
		preliminary := sum + summand
		compensation = (preliminary - sum) - summand
		sum = preliminary
	}
	return math.Sqrt(sum) * maxAbs
}
