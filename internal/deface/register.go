// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"context"
	"math"
)

// The pyramid's levels, coarse to fine, in millimeters: the first finds the
// head's place, the last its shape to the template's 2 mm.
var pyramidLevels = [...]float64{8, 4, 2}

// The parameters of the map, in the order of a parameter vector: shifts in
// millimeters; rotations in degrees; scales and shears in hundredths
// (a scale parameter s scales by e^(s/100), a shear h shears by h/100). The
// units make a step of one move a point near the edge of a head by about a
// millimeter in every parameter, so one step size suits them all.
const (
	paramRigid  = 6
	paramAffine = 12
)

// The rigid search at the coarsest level: the head's pitch (rotation about
// the patient's left-right axis) varies most between scans, by up to about
// twenty degrees, then roll and yaw; and where the top of the head is can
// be off when the field of view cuts it.
var (
	searchPitch = [...]float64{-20, -10, 0, 10, 20}
	searchRoll  = [...]float64{-10, 0, 10}
	searchYaw   = [...]float64{-10, 0, 10}
	searchShift = [...]float64{-20, 0, 20}
)

// The work each stage may do, in evaluations of the cost, and the change
// of cost below which it stops. The budgets bound the time a series takes;
// the coarse stages do the most since they are the cheapest.
const (
	rigidBudget     = 600
	affineBudget8   = 1500
	affineBudget4   = 1000
	affineBudget2   = 600
	stageTolerance  = 1e-5
	rigidStepShift  = 8.0
	rigidStepRotate = 8.0
	affineStep      = 4.0
)

// fit is the map found from a series' patient coordinates to the
// template's, and how well it fits.
type fit struct {
	// m maps the series' patient coordinates to the template's.
	m Affine
	// similarity is the normalized mutual information at the finest level,
	// from 1 (nothing shared) to 2.
	similarity  float64
	evaluations int
}

// mapOf is the map a parameter vector describes, about the centers cf in
// the series and ct in the template:
// p' = ct + t + R·S·H·(p − cf), with R = Rz·Ry·Rx.
func mapOf(p []float64, cf, ct [3]float64) Affine {
	var v [paramAffine]float64
	copy(v[:], p)
	rad := math.Pi / 180
	cx, sx := math.Cos(v[3]*rad), math.Sin(v[3]*rad)
	cy, sy := math.Cos(v[4]*rad), math.Sin(v[4]*rad)
	cz, sz := math.Cos(v[5]*rad), math.Sin(v[5]*rad)
	rx := [3][3]float64{{1, 0, 0}, {0, cx, -sx}, {0, sx, cx}}
	ry := [3][3]float64{{cy, 0, sy}, {0, 1, 0}, {-sy, 0, cy}}
	rz := [3][3]float64{{cz, -sz, 0}, {sz, cz, 0}, {0, 0, 1}}
	scale := [3][3]float64{{math.Exp(v[6] / 100), 0, 0}, {0, math.Exp(v[7] / 100), 0}, {0, 0, math.Exp(v[8] / 100)}}
	shear := [3][3]float64{{1, v[9] / 100, v[10] / 100}, {0, 1, v[11] / 100}, {0, 0, 1}}
	l := mul3(rz, mul3(ry, mul3(rx, mul3(scale, shear))))
	var a Affine
	for r := range 3 {
		a[r][0], a[r][1], a[r][2] = l[r][0], l[r][1], l[r][2]
		a[r][3] = ct[r] + v[r] - (l[r][0]*cf[0] + l[r][1]*cf[1] + l[r][2]*cf[2])
	}
	return a
}

func mul3(a, b [3][3]float64) [3][3]float64 {
	var out [3][3]float64
	for i := range 3 {
		for j := range 3 {
			for k := range 3 {
				out[i][j] += a[i][k] * b[k][j]
			}
		}
	}
	return out
}

// register fits the template to the series: fixed is the series averaged to
// 2 mm, cf and ct the points of the series and the template that start
// matched (the anchors), lo and hi the range of the series' values the
// histogram bins. It is deterministic: a fixed start, a fixed pyramid, a
// fixed search, no sampling at random.
func register(ctx context.Context, fixed *grid, tpl *Template, cf, ct [3]float64, lo, hi float64) (fit, error) {
	fixedLevels := map[float64]*grid{2: fixed}
	tplLevels := map[float64]*grid{2: tpl.intensity}
	for _, level := range []float64{4, 8} {
		fixedLevels[level] = pool(fixedLevels[level/2], level)
		tplLevels[level] = pool(tplLevels[level/2], level)
	}
	evaluations := 0
	costAt := func(level float64) func([]float64) float64 {
		s := newSimilarity(fixedLevels[level], tplLevels[level], lo, hi)
		return func(p []float64) float64 {
			evaluations++
			return s.cost(mapOf(p, cf, ct))
		}
	}

	// The rigid search: the best of a fixed set of starts.
	coarse := costAt(pyramidLevels[0])
	best := make([]float64, paramAffine)
	bestCost := math.Inf(1)
	trial := make([]float64, paramAffine)
	for _, pitch := range searchPitch {
		for _, roll := range searchRoll {
			for _, yaw := range searchYaw {
				for _, shift := range searchShift {
					if err := ctx.Err(); err != nil {
						return fit{}, err
					}
					clear(trial)
					trial[2], trial[3], trial[4], trial[5] = shift, pitch, roll, yaw
					if c := coarse(trial); c < bestCost {
						bestCost = c
						copy(best, trial)
					}
				}
			}
		}
	}

	// Rigid, then affine, at the coarsest level.
	steps := make([]float64, paramAffine)
	for i := range 3 {
		steps[i] = rigidStepShift
		steps[i+3] = rigidStepRotate
	}
	rigid, _, err := minimize(ctx, coarse, best[:paramRigid], steps[:paramRigid], rigidBudget, stageTolerance)
	if err != nil {
		return fit{}, err
	}
	params := make([]float64, paramAffine)
	copy(params, rigid)
	step := affineStep
	budgets := map[float64]int{8: affineBudget8, 4: affineBudget4, 2: affineBudget2}
	var last float64
	for _, level := range pyramidLevels {
		for i := range steps {
			steps[i] = step
		}
		params, last, err = minimize(ctx, costAt(level), params, steps, budgets[level], stageTolerance)
		if err != nil {
			return fit{}, err
		}
		step /= 2
	}
	return fit{m: mapOf(params, cf, ct), similarity: -last, evaluations: evaluations}, nil
}
