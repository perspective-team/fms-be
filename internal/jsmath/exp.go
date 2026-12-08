package jsmath

import "math"

// fdlibm e_exp.c constants (the ones V8's base::ieee754::exp and Go's pure math.exp use).
const (
	expLn2Hi     = 6.93147180369123816490e-01
	expLn2Lo     = 1.90821492927058770002e-10
	expLog2e     = 1.44269504088896338700e+00
	expOverflow  = 7.09782712893383973096e+02
	expUnderflow = -7.45133219101941108420e+02
	expNearZero  = 0x1p-28
	expP1        = 1.66666666666666657415e-01
	expP2        = -2.77777777770155933842e-03
	expP3        = 6.61375632143793436117e-05
	expP4        = -1.65339022054652515390e-06
	expP5        = 4.13813679705723846039e-08
	expTwo       = 2
)

// Exp is JS Math.exp (V8 uses fdlibm). Go math.Exp has assembly on amd64 and arm64 (the arm64 one fuses
// multiply-adds), so its last bit can differ; this is Go's pure fdlibm port with every product rounded on its own.
func Exp(x float64) float64 {
	switch {
	case math.IsNaN(x):
		return x
	case x > expOverflow:
		return math.Inf(1)
	case x < expUnderflow:
		return 0
	case -expNearZero < x && x < expNearZero:
		return 1 + x
	}
	var k int
	switch {
	case x < 0:
		k = int(float64(expLog2e*x) - half)
	case x > 0:
		k = int(float64(expLog2e*x) + half)
	}
	hi := x - float64(float64(k)*expLn2Hi)
	lo := float64(float64(k) * expLn2Lo)
	r := hi - lo
	t := float64(r * r)
	p := expP4 + float64(t*expP5)
	p = expP3 + float64(t*p)
	p = expP2 + float64(t*p)
	p = expP1 + float64(t*p)
	c := r - float64(t*p)
	y := 1 - ((lo - float64(r*c)/(expTwo-c)) - hi)
	return math.Ldexp(y, k)
}
