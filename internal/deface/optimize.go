// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"context"
	"fmt"
	"math"
)

// Nelder–Mead's coefficients, the standard ones (Nelder and Mead, The
// Computer Journal 7, 1965): reflection, expansion, contraction, shrink.
const (
	nmReflect  = 1.0
	nmExpand   = 2.0
	nmContract = 0.5
	nmShrink   = 0.5
)

// minimize finds parameters near start that make f small, by the
// Nelder–Mead simplex method: a simplex of len(start)+1 points, start and
// start moved by steps[i] along each axis, reflected, expanded and shrunk
// toward the lowest value. It needs no gradient, which a cost read from a
// histogram does not have in closed form, and it draws nothing at random:
// the same start gives the same result. It stops after budget evaluations,
// when the simplex's values differ by less than tolerance, or when ctx is
// done (returning ctx's error).
func minimize(ctx context.Context, f func([]float64) float64, start, steps []float64,
	budget int, tolerance float64) ([]float64, float64, error) {
	n := len(start)
	if len(steps) != n {
		return nil, 0, fmt.Errorf("deface: %d steps for %d parameters", len(steps), n)
	}
	points := make([][]float64, n+1)
	values := make([]float64, n+1)
	for p := range points {
		points[p] = append([]float64(nil), start...)
	}
	for i, step := range steps {
		points[i+1][i] += step
	}
	for p := range points {
		values[p] = f(points[p])
	}
	evaluations := n + 1
	centroid := make([]float64, n)
	trial := make([]float64, n)
	extra := make([]float64, n)
	for evaluations < budget {
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
		// Order by value; ties keep their order, so the result does not
		// depend on how a sort breaks them.
		for a := 1; a <= n; a++ {
			for b := a; b > 0 && values[b] < values[b-1]; b-- {
				values[b], values[b-1] = values[b-1], values[b]
				points[b], points[b-1] = points[b-1], points[b]
			}
		}
		if math.Abs(values[n]-values[0]) <= tolerance {
			break
		}
		for c := range centroid {
			centroid[c] = 0
			for p := range n {
				centroid[c] += points[p][c]
			}
			centroid[c] /= float64(n)
		}
		along := func(out []float64, t float64) {
			for c := range out {
				out[c] = centroid[c] + float64(t*(points[n][c]-centroid[c]))
			}
		}
		along(trial, -nmReflect)
		reflected := f(trial)
		evaluations++
		switch {
		case reflected < values[0]:
			along(extra, -nmExpand)
			expanded := f(extra)
			evaluations++
			if expanded < reflected {
				copy(points[n], extra)
				values[n] = expanded
			} else {
				copy(points[n], trial)
				values[n] = reflected
			}
		case reflected < values[n-1]:
			copy(points[n], trial)
			values[n] = reflected
		default:
			if reflected < values[n] {
				along(extra, -nmContract)
			} else {
				along(extra, nmContract)
			}
			contracted := f(extra)
			evaluations++
			if contracted < math.Min(reflected, values[n]) {
				copy(points[n], extra)
				values[n] = contracted
				continue
			}
			for p := 1; p <= n; p++ {
				for c := range points[p] {
					points[p][c] = points[0][c] + float64(nmShrink*(points[p][c]-points[0][c]))
				}
				values[p] = f(points[p])
				evaluations++
			}
		}
	}
	best := 0
	for p := 1; p <= n; p++ {
		if values[p] < values[best] {
			best = p
		}
	}
	return points[best], values[best], nil
}
