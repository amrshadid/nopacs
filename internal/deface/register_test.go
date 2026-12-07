// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"context"
	"testing"
)

// TestRegistrationRecoversPlacement guards the fit: the synthetic head,
// placed in the series by a known map (shifts, rotations up to 20 degrees,
// scales from 0.9 to 1.1), is found again to within 3 mm at points across
// the head, and the plan is to deface it.
func TestRegistrationRecoversPlacement(t *testing.T) {
	for _, tc := range []struct {
		name  string
		place placement
	}{
		{"shifted", placement{shift: [3]float64{8, -12, 6}, scale: [3]float64{1, 1, 1}}},
		{"pitched and scaled", placement{shift: [3]float64{-5, 4, -8}, rotate: [3]float64{20, 0, 0}, scale: [3]float64{1.1, 1.05, 1.1}}},
		{"turned and small", placement{shift: [3]float64{3, 6, 2}, rotate: [3]float64{-8, 10, 12}, scale: [3]float64{0.9, 0.92, 0.95}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := defaultSpec()
			s.place = tc.place
			series := buildSeries(t, s)
			plan, err := Decide(context.Background(), series, Options{Template: phantomTemplate()})
			if err != nil {
				t.Fatal(err)
			}
			truth, _ := tc.place.affine().inverse()
			e := pointError(plan.Transform, truth)
			t.Logf("%s; error %.2f mm; measures %+v", plan, e, plan.Measures)
			if plan.Outcome != Defaced {
				t.Fatalf("the plan is %s", plan)
			}
			if e > 3 {
				t.Fatalf("the fit is off by %.2f mm at a point of the head; at most 3", e)
			}
		})
	}
}
