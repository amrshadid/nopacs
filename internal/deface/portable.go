// SPDX-License-Identifier: Apache-2.0

package deface

import "math"

// The same series has to give the same plan on every machine, so every
// number that goes into one is computed the same way on each. Two things are
// not the same: Go may join a product and a sum into one operation, rounded
// once, where the processor has it (arm64 has, amd64 does not by default;
// the Go specification, "Floating-point operators"), and package math
// computes the logarithm, the exponential and the trigonometric functions
// with code of each processor's own. A last bit that differs turns the
// search for the fit another way, and the mask ends elsewhere. So in this
// package a product that is added to something is written float64(a*b),
// which the specification keeps from being joined, and the functions are the
// ones below. Addition, subtraction, multiplication, division and the
// square root are exact to the last bit everywhere (IEEE 754).

// The parts of ln 2, the high one short enough for a multiple of it to be
// exact, and the coefficients of the approximations of FreeBSD's msun
// (e_log.c and e_exp.c), which package math uses as well.
const (
	ln2Hi = 6.93147180369123816490e-01
	ln2Lo = 1.90821492927058770002e-10
)

// dot3 is a·b.
func dot3(a, b [3]float64) float64 {
	return float64(a[0]*b[0]) + float64(a[1]*b[1]) + float64(a[2]*b[2])
}

// cross3 is a × b.
func cross3(a, b [3]float64) [3]float64 {
	return [3]float64{
		float64(a[1]*b[2]) - float64(a[2]*b[1]),
		float64(a[2]*b[0]) - float64(a[0]*b[2]),
		float64(a[0]*b[1]) - float64(a[1]*b[0]),
	}
}

// logOf is the natural logarithm of x, a positive number that is not
// subnormal.
func logOf(x float64) float64 {
	f1, exponent := math.Frexp(x)
	if f1 < math.Sqrt2/2 {
		f1 *= 2
		exponent--
	}
	f, k := f1-1, float64(exponent)
	s := f / (2 + f)
	s2 := s * s
	s4 := s2 * s2
	odd := 1.818357216161805012e-01 + float64(s4*1.479819860511658591e-01)
	odd = 2.857142874366239149e-01 + float64(s4*odd)
	odd = 6.666666666666735130e-01 + float64(s4*odd)
	even := 2.222219843214978396e-01 + float64(s4*1.531383769920937332e-01)
	even = 3.999999999940941908e-01 + float64(s4*even)
	r := float64(s2*odd) + float64(s4*even)
	half := float64(0.5 * float64(f*f))
	return float64(k*ln2Hi) - ((half - (float64(s*(half+r)) + float64(k*ln2Lo))) - f)
}

// expOf is e to the x, for x between -700 and 700.
func expOf(x float64) float64 {
	k := math.Round(x / math.Ln2)
	hi, lo := x-float64(k*ln2Hi), float64(k*ln2Lo)
	r := hi - lo
	t := r * r
	p := -1.65339022054652515390e-06 + float64(t*4.13813679705723846039e-08)
	p = 6.61375632143793436117e-05 + float64(t*p)
	p = -2.77777777770155933842e-03 + float64(t*p)
	p = 1.66666666666666019037e-01 + float64(t*p)
	c := r - float64(t*p)
	return math.Ldexp(1-((lo-float64(r*c)/(2-c))-hi), int(k))
}

// sincosOf is the sine and the cosine of an angle in degrees. A whole number
// of quarter turns gives exactly 0, 1 or -1.
func sincosOf(degrees float64) (sin, cos float64) {
	quarters := math.Round(degrees / 90)
	x := (degrees - float64(quarters*90)) * (math.Pi / 180)
	// Within an eighth of a turn the Taylor series reach the last bit in
	// eight terms.
	x2 := x * x
	s, c := 1.0, 1.0
	for n := 16.0; n >= 2; n -= 2 {
		s = 1 - float64(x2*s)/(n*(n+1))
		c = 1 - float64(x2*c)/(n*(n-1))
	}
	s *= x
	switch math.Mod(math.Mod(quarters, 4)+4, 4) {
	case 1:
		return c, -s
	case 2:
		return -s, -c
	case 3:
		return -c, s
	}
	return s, c
}

// acosOf is the angle between 0 and 180 degrees whose cosine is c, found by
// halving: it is wanted a few times a fit.
func acosOf(c float64) float64 {
	lo, hi := 0.0, 180.0
	for range 60 {
		middle := (lo + hi) / 2
		if _, at := sincosOf(middle); at > c {
			lo = middle
		} else {
			hi = middle
		}
	}
	return (lo + hi) / 2
}
