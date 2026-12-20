// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"cmp"
	"context"
	"math"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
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
	paramSimilarity = 7
	paramAffine     = 12
)

// The search at the coarsest level: every combination of these starts is
// tried at each of startScales, then the best of startsRefined different yaws
// are fitted as a turn, a shift and one scale, and all of those go on. The head's pitch
// (rotation about the patient's left-right axis) varies by up to about
// twenty degrees between scans and its roll by less; a head may lie turned
// to a side in the scanner, most of all on an emergency CT, so the yaw is
// searched to 45 degrees. Where the top of the head is can be off when the
// field of view cuts it.
var (
	searchPitch = [...]float64{-20, -10, 0, 10, 20}
	searchRoll  = [...]float64{-10, 0, 10}
	searchYaw   = [...]float64{-45, -30, -15, 0, 15, 30, 45}
	searchShift = [...]float64{-20, 0, 20}
)

// startScales are the scales tried, in hundredths. The template, an average
// in the space of a larger head, is about a tenth larger than an adult head
// along each axis, so a start at its own size alone leaves the fit to find
// that tenth by turning or stretching the head. One at the head's size alone
// puts a head whose top the field of view cuts too high, from where the fit
// may shrink the template into what is left of it.
var startScales = [...]float64{10, 0}

// The work each stage may do, in evaluations of the cost, and the change
// of cost below which it stops. The budgets bound the time a series takes;
// the coarse stages do the most since they are the cheapest.
const (
	startsRefined   = 3
	rigidBudget     = 300
	affineBudget8   = 800
	affineBudget4   = 800
	affineBudget2   = 500
	affineRounds    = 2
	stageTolerance  = 1e-5
	coarseTolerance = 1e-4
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
	similarity float64
	// within is the similarity over the voxels of the series' head (withinHead),
	// and margin how much more that is than for the template laid any other way
	// (rivalOf); infinite when no other way gives a head's shape.
	within, margin float64
	// agreement is the share of the starts whose fit, each found on its own,
	// ended at this one (sameFit).
	agreement   float64
	evaluations int
}

// mapOf is the map a parameter vector describes, about the centers cf in
// the series and ct in the template:
// p' = ct + t + R·S·H·(p − cf), with R = Rz·Ry·Rx.
func mapOf(p []float64, cf, ct [3]float64) Affine {
	var v [paramAffine]float64
	copy(v[:], p)
	sx, cx := sincosOf(v[3])
	sy, cy := sincosOf(v[4])
	sz, cz := sincosOf(v[5])
	rx := [3][3]float64{{1, 0, 0}, {0, cx, -sx}, {0, sx, cx}}
	ry := [3][3]float64{{cy, 0, sy}, {0, 1, 0}, {-sy, 0, cy}}
	rz := [3][3]float64{{cz, -sz, 0}, {sz, cz, 0}, {0, 0, 1}}
	scale := [3][3]float64{{expOf(v[6] / 100), 0, 0}, {0, expOf(v[7] / 100), 0}, {0, 0, expOf(v[8] / 100)}}
	shear := [3][3]float64{{1, v[9] / 100, v[10] / 100}, {0, 1, v[11] / 100}, {0, 0, 1}}
	l := mul3(rz, mul3(ry, mul3(rx, mul3(scale, shear))))
	var a Affine
	for r := range 3 {
		a[r][0], a[r][1], a[r][2] = l[r][0], l[r][1], l[r][2]
		a[r][3] = ct[r] + v[r] - dot3(l[r], cf)
	}
	return a
}

func mul3(a, b [3][3]float64) [3][3]float64 {
	var out [3][3]float64
	for i := range 3 {
		for j := range 3 {
			for k := range 3 {
				out[i][j] += float64(a[i][k] * b[k][j])
			}
		}
	}
	return out
}

// levels are the series and the template at each level of the pyramid, and
// the count of the cost's evaluations.
type levels struct {
	fixed, template map[float64]*grid
	cf, ct          [3]float64
	lo, hi          float64
	// head is the series' head outline at the finest level.
	head        []bool
	evaluations *atomic.Int64
}

// cost is the cost of a parameter vector at a level, computed for the use
// given. It may be called by one goroutine at a time.
func (l *levels) cost(level float64, use use) func([]float64) float64 {
	s := newSimilarity(l.fixed[level], l.template[level], l.lo, l.hi, use)
	return func(p []float64) float64 {
		l.evaluations.Add(1)
		return s.cost(mapOf(p, l.cf, l.ct))
	}
}

// alike is the parameter vector of a turn, a shift and one scale.
func alike(p []float64) []float64 {
	return append(append([]float64(nil), p...), p[6], p[6], 0, 0, 0)
}

// equalSteps are steps of one size along every parameter.
func equalSteps(step float64) []float64 {
	return slices.Repeat([]float64{step}, paramAffine)
}

// candidate is a parameter vector and its cost.
type candidate struct {
	p    []float64
	cost float64
}

// inParallel calls f for every i below n, as many at a time as there are
// processors, and returns the first error in the order of i.
func inParallel(n int, f func(i int) error) error {
	errs := make([]error, n)
	var next atomic.Int64
	var wg sync.WaitGroup
	for range min(n, runtime.GOMAXPROCS(0)) {
		wg.Go(func() {
			for i := int(next.Add(1)) - 1; i < n; i = int(next.Add(1)) - 1 {
				errs[i] = f(i)
			}
		})
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

// sideBySide is what f gives for every i below n, in order (inParallel).
func sideBySide(n int, f func(i int) (candidate, error)) ([]candidate, error) {
	out := make([]candidate, n)
	err := inParallel(n, func(i int) (err error) {
		out[i], err = f(i)
		return err
	})
	return out, err
}

// coarseFit fits all twelve parameters at the coarsest level, from several
// starts: every start of the search is tried, then, for each scale, the best
// starts of the refined yaws that came closest are fitted as a turn, a shift
// and one scale, then in all parameters. It returns one fit for each of them.
// What is fitted side by side does not depend on each other, so the result is
// the same on any number of processors.
func (l *levels) coarseFit(ctx context.Context, refined, rigid, affine int, use use) ([]candidate, error) {
	starts, err := sideBySide(len(startScales)*len(searchYaw), func(i int) (candidate, error) {
		scale, yaw := startScales[i/len(searchYaw)], searchYaw[i%len(searchYaw)]
		cost := l.cost(pyramidLevels[0], searching)
		best := candidate{cost: math.Inf(1)}
		for _, pitch := range searchPitch {
			if err := ctx.Err(); err != nil {
				return best, err
			}
			for _, roll := range searchRoll {
				for _, shift := range searchShift {
					p := []float64{0, 0, shift, pitch, roll, yaw, scale}
					if c := cost(alike(p)); c < best.cost {
						best = candidate{p, c}
					}
				}
			}
		}
		return best, nil
	})
	if err != nil {
		return nil, err
	}
	for s := range startScales {
		slices.SortStableFunc(starts[s*len(searchYaw):(s+1)*len(searchYaw)], byCost)
	}
	steps := []float64{rigidStepShift, rigidStepShift, rigidStepShift, rigidStepRotate, rigidStepRotate, rigidStepRotate, affineStep}
	return sideBySide(len(startScales)*refined, func(i int) (candidate, error) {
		start := starts[i/refined*len(searchYaw)+i%refined]
		cost := l.cost(pyramidLevels[0], searching)
		p, _, err := minimize(ctx, func(p []float64) float64 { return cost(alike(p)) }, start.p, steps, rigid, coarseTolerance)
		if err != nil {
			return candidate{}, err
		}
		p, c, err := minimize(ctx, l.cost(pyramidLevels[0], use), alike(p), equalSteps(affineStep), affine, coarseTolerance)
		return candidate{p, c}, err
	})
}

// finerFit carries every fit of the coarsest level to the next: the coarsest
// blurs the difference between two fits a few millimeters apart.
func (l *levels) finerFit(ctx context.Context, fits []candidate) ([]candidate, error) {
	return sideBySide(len(fits), func(i int) (candidate, error) {
		return affineFit(ctx, l.cost(pyramidLevels[1], sideways), fits[i].p, affineStep/2, affineBudget4)
	})
}

// byCost orders candidates, the best fit first.
func byCost(a, b candidate) int { return cmp.Compare(a.cost, b.cost) }

// affineFit fits all twelve parameters from start. A simplex that has
// collapsed along a direction stops short of the minimum, so it is built
// again where it stopped, its steps the other way.
func affineFit(ctx context.Context, cost func([]float64) float64, start []float64, step float64, budget int) (candidate, error) {
	best := candidate{p: start}
	for range affineRounds {
		var err error
		if best.p, best.cost, err = minimize(ctx, cost, best.p, equalSteps(step), budget, stageTolerance); err != nil {
			return candidate{}, err
		}
		step = -step
	}
	return best, nil
}

// sameFit is how far apart, in millimeters of the template, two fits may put
// a point of the head and be the same one, stopped at another place.
const sameFit = 12.0

// farthest is the greatest distance between where a and b put a point of the
// head whose middle is at: the corners of a box about its size.
func farthest(a, b Affine, at [3]float64) float64 {
	var worst float64
	for corner := range 8 {
		p := at
		for axis, half := range [3]float64{60, 80, 70} {
			if corner>>axis&1 == 0 {
				half = -half
			}
			p[axis] += half
		}
		q, r := a.Apply(p), b.Apply(p)
		d := [3]float64{q[0] - r[0], q[1] - r[1], q[2] - r[2]}
		worst = math.Max(worst, math.Sqrt(dot3(d, d)))
	}
	return worst
}

// agreement is the share of fits that are the same as chosen (sameFit).
func agreement(fits []Affine, chosen Affine, at [3]float64) float64 {
	same := 0
	for _, m := range fits {
		if farthest(m, chosen, at) <= sameFit {
			same++
		}
	}
	return float64(same) / float64(len(fits))
}

// register fits the template to the series: fixed is the series averaged to
// 2 mm and head its head outline, cf and ct the points of the series and the
// template that start matched (the anchors), lo and hi the range of the
// series' values the histogram bins. It is deterministic: a fixed start, a
// fixed pyramid, a fixed search, no sampling at random. shaped
// tells whether a map gives the head a head's shape and outline (judgeShape).
func register(ctx context.Context, fixed *grid, head []bool, tpl *Template, cf, ct [3]float64, lo, hi float64, shaped func(Affine) bool) (fit, error) {
	l := &levels{fixed: map[float64]*grid{2: near(fixed, head)}, template: map[float64]*grid{2: tpl.intensity},
		cf: cf, ct: ct, lo: lo, hi: hi, head: head, evaluations: new(atomic.Int64)}
	for _, level := range []float64{4, 8} {
		l.fixed[level] = pool(l.fixed[level/2], level)
		l.template[level] = pool(l.template[level/2], level)
	}
	fits, err := l.coarseFit(ctx, startsRefined, rigidBudget, affineBudget8, sideways)
	if err != nil {
		return fit{}, err
	}
	within := withinHead(fixed, head, tpl, lo, hi)
	fits, err = l.finerFit(ctx, fits)
	if err != nil {
		return fit{}, err
	}
	// The best of them is the one most alike within the head: over all that is
	// near it, the outline weighs more than what is inside, and a fit that
	// follows the outline alone may leave the eyes. One that is no head's shape
	// is taken only where none is: a template shrunk into a part of the head
	// is compared with that part alone, and may be more alike.
	for i, c := range fits {
		m := mapOf(c.p, cf, ct)
		fits[i].cost = -within(m)
		if !shaped(m) {
			fits[i].cost += 2
		}
	}
	pick := slices.MinFunc(fits, byCost)
	chosen := mapOf(pick.p, cf, ct)
	maps := make([]Affine, len(fits))
	for i, c := range fits {
		maps[i] = mapOf(c.p, cf, ct)
	}
	best, err := affineFit(ctx, l.cost(pyramidLevels[2], together), pick.p, affineStep/4, affineBudget2)
	if err != nil {
		return fit{}, err
	}
	f := fit{m: mapOf(best.p, cf, ct), similarity: -best.cost, margin: math.Inf(1)}
	f.within, f.agreement = within(f.m), agreement(maps, chosen, cf)
	if shaped(f.m) && f.m.turn() <= maxTurn && f.agreement >= minAgreement {
		// A fit turned down as it is needs no comparing with others.
		other, err := l.rivalOf(ctx, f.m, within, shaped)
		if err != nil {
			return fit{}, err
		}
		if other > 0 {
			f.margin = f.within - other
		}
	}
	f.evaluations = int(l.evaluations.Load())
	return f, nil
}
