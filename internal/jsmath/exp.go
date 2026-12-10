package jsmath

import "math"

// fdlibm e_exp.c constants, as in V8 13.6 src/base/ieee754.cc (P1 is fdlibm's, not Go's math.exp one).
const (
	expLn2Hi     = 6.93147180369123816490e-01
	expLn2Lo     = 1.90821492927058770002e-10
	expInvLn2    = 1.44269504088896338700e+00
	expOverflow  = 7.09782712893383973096e+02
	expUnderflow = -7.45133219101941108420e+02
	expP1        = 1.66666666666666019037e-01
	expP2        = -2.77777777770155933842e-03
	expP3        = 6.61375632143793436117e-05
	expP4        = -1.65339022054652515390e-06
	expP5        = 4.13813679705723846039e-08
	expTwo       = 2
	expHalfLn2   = 0x3FD62E42 // high word of 0.5*ln2
	expOneHalf   = 0x3FF0A2B2 // high word of 1.5*ln2
	expTiny      = 0x3E300000 // high word of 2^-28
	expHighShift = 32
	expAbsMask   = 0x7FFFFFFF
)

// Exp is JS Math.exp as Node 24 on arm64 computes it: V8's fdlibm exp, built by clang with -ffp-contract=on, so the
// a*b+c in the k and polynomial expressions are fused. math.FMA keeps that on every GOARCH. A Node built without
// fusion (x64) differs by one ulp on about 1 in 2000 inputs; Go's math.Exp differs on about 3%.
func Exp(x float64) float64 {
	switch {
	case math.IsNaN(x):
		return x
	case x > expOverflow:
		return math.Inf(1)
	case x < expUnderflow:
		return 0
	}
	hx := uint32(math.Float64bits(x)>>expHighShift) & expAbsMask
	var hi, lo float64
	k := 0
	switch {
	case hx > expHalfLn2 && hx < expOneHalf:
		if x == 1 {
			return math.E
		}
		if x > 0 {
			hi, lo, k = x-expLn2Hi, expLn2Lo, 1
		} else {
			hi, lo, k = x+expLn2Hi, -expLn2Lo, -1
		}
		x = hi - lo
	case hx > expHalfLn2:
		halfSigned := half
		if x < 0 {
			halfSigned = -half
		}
		k = int(math.FMA(expInvLn2, x, halfSigned))
		t := float64(k)
		hi = math.FMA(-t, expLn2Hi, x)
		lo = float64(t * expLn2Lo)
		x = hi - lo
	case hx < expTiny:
		return 1 + x
	}
	t := float64(x * x)
	p := math.FMA(t, expP5, expP4)
	p = math.FMA(t, p, expP3)
	p = math.FMA(t, p, expP2)
	p = math.FMA(t, p, expP1)
	c := math.FMA(-t, p, x)
	if k == 0 {
		return 1 - (float64(x*c)/(c-expTwo) - x)
	}
	y := 1 - ((lo - float64(x*c)/(expTwo-c)) - hi)
	return math.Ldexp(y, k)
}
