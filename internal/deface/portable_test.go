// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"testing"
)

// TestPortableFunctionsAreAccurate guards the logarithm, the exponential and
// the trigonometric functions the fit computes with its own code: they are
// package math's to within a few last bits, and exact at quarter turns.
func TestPortableFunctionsAreAccurate(t *testing.T) {
	near := func(name string, x, got, want float64) {
		t.Helper()
		if math.Abs(got-want) > 4e-15*math.Max(1, math.Abs(want)) {
			t.Errorf("%s(%v) is %v; package math says %v", name, x, got, want)
		}
	}
	for i := range 4001 {
		x := float64(i-2000) * 0.1837
		near("sin", x, first(sincosOf(x)), math.Sin(x*math.Pi/180))
		near("cos", x, second(sincosOf(x)), math.Cos(x*math.Pi/180))
		if y := x / 50; math.Abs(y) < 5 {
			if got, want := expOf(y), math.Exp(y); math.Abs(got/want-1) > 1e-15 {
				t.Errorf("exp(%v) is %v; package math says %v", y, got, want)
			}
		}
		if y := float64(i+1) / 4001; true {
			near("log", y, logOf(y), math.Log(y))
			if got, want := acosOf(2*y-1), math.Acos(2*y-1)*180/math.Pi; math.Abs(got-want) > 1e-6 {
				t.Errorf("acos(%v) is %v degrees; package math says %v", 2*y-1, got, want)
			}
		}
	}
	for quarters := -4; quarters <= 4; quarters++ {
		sin, cos := sincosOf(float64(90 * quarters))
		if want := float64([4]int{0, 1, 0, -1}[(quarters+4)%4]); sin != want {
			t.Errorf("the sine of %d quarter turns is %v; want %v", quarters, sin, want)
		}
		if want := float64([4]int{1, 0, -1, 0}[(quarters+4)%4]); cos != want {
			t.Errorf("the cosine of %d quarter turns is %v; want %v", quarters, cos, want)
		}
	}
}

func first(a, _ float64) float64  { return a }
func second(_, b float64) float64 { return b }

// TestPlanIsTheSameOnEveryMachine guards that one series gives one plan
// whatever machine makes it, one whose processor joins a product and a sum or
// one whose does not: the plan of a head with a part cut off, down to the last
// bit of the fit, every measure and every masked run, is the one whose hash is
// written here. A change of the fit or the mask changes it too, and it is
// written anew then.
func TestPlanIsTheSameOnEveryMachine(t *testing.T) {
	t.Parallel()
	place := placement{rotate: [3]float64{-7, 4, 19}, scale: [3]float64{0.92, 0.9, 0.87}}
	toTemplate, _ := place.affine().inverse()
	series := viewOfTemplate(t, "MR", toTemplate, [3]float64{-128, -128, -90}, [3]float64{128, 128, 60})
	plan, err := Decide(context.Background(), series, Options{})
	if err != nil {
		t.Fatal(err)
	}
	wantPlanHash(t, plan, "1285dd5a04bf3a29")
}

// TestPlanOfAWideViewIsTheSameOnEveryMachine guards the same of the look for
// a head: where it is found decides what is fitted, so a processor that rounds
// its own way there would give another fit and other bytes.
func TestPlanOfAWideViewIsTheSameOnEveryMachine(t *testing.T) {
	t.Parallel()
	plan := decideEmbedded(t, scan(t, onTable, turnedView(neckView("CT", "CSPINE", 3), [3]float64{1, 0, 0}, [3]float64{0, 0.9396926, 0.3420201}, false)))
	wantPlanHash(t, plan, "4d80a80b20f3ea61")
}

// wantPlanHash fails the test unless plan, a defaced series', hashes to want.
func wantPlanHash(t *testing.T, plan *Plan, want string) {
	t.Helper()
	if plan.Outcome != Defaced {
		t.Fatalf("the plan is %s", plan)
	}
	// Go writes a float64 with the fewest digits that tell it from any other.
	sum := sha256.Sum256(fmt.Appendf(nil, "%v %+v %+v", plan.Transform, plan.Measures, plan.Edits))
	if got := hex.EncodeToString(sum[:8]); got != want {
		t.Errorf("the plan is %s; want %s: %+v", got, want, plan.Measures)
	}
}
