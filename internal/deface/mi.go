// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"math"
	"slices"
	"sync"
)

// The joint histogram's size. 32 bins a side is what intensity-based
// registration usually takes for volumes of 10⁵ to 10⁶ samples: fewer blur
// tissue classes together, more leave bins too sparse to estimate.
const (
	fixedBins    = 32
	templateBins = 32
)

// costChunks is how many parts the samples are cut into for the histogram,
// a fixed number so the sums are added in the same order whatever the
// number of processors: the cost, and so the fit, do not depend on it.
const costChunks = 16

// costWorkers is how many goroutines count the parts. A cost takes about a
// millisecond, so more of them spend the processor on being woken.
const costWorkers = 4

// maxSamples bounds the samples a level of the pyramid compares: the
// finest level of a large volume is read on a regular stride above it, so
// the time a step takes does not grow with the series' size.
const maxSamples = 100_000

// similarity is the normalized mutual information of a series' volume and
// the template, (H(F) + H(T)) / H(F,T) (Studholme et al., Pattern
// Recognition 32, 1999), over a joint histogram of the series' samples and
// the template intensity at the place each maps to. Normalized, it does not
// reward a map that shrinks the overlap, as mutual information alone does.
type similarity struct {
	fixed    *grid
	template *grid
	samples  []sample
	hist     [costChunks][fixedBins * templateBins]float64
	// serial computes the parts of a cost one after another on the caller's
	// goroutine, for a caller that fits several starts side by side. The
	// value is the same bits either way.
	serial bool
}

// sample is a voxel of the series that the cost reads: its index, as the
// numbers the map takes, and the first bin of its value's row in the
// histogram. A voxel index is far below what a float32 holds exactly.
type sample struct {
	i, j, k float32
	row     int32
}

// use is what a cost is computed for.
type use int

const (
	// together is one fit at a time: each cost is spread over the processors.
	together use = iota
	// sideways is one of several fits side by side: each cost is computed on
	// its own fit's goroutine.
	sideways
	// searching is sideways for a search's rough starts, whose order is wanted
	// and not their minimum: every other voxel is left out, in a checkerboard.
	searching
)

// newSimilarity samples fixed on a regular stride (all of it when it holds
// no more than maxSamples voxels), binning its values between lo and hi.
func newSimilarity(fixed, template *grid, lo, hi float64, use use) *similarity {
	total := fixed.n[0] * fixed.n[1] * fixed.n[2]
	stride := 1
	for total/(stride*stride*stride) > maxSamples {
		stride++
	}
	s := &similarity{fixed: fixed, template: template, serial: use != together}
	span := hi - lo
	if span <= 0 {
		span = 1
	}
	for k := 0; k < fixed.n[2]; k += stride {
		for j := 0; j < fixed.n[1]; j += stride {
			for i := 0; i < fixed.n[0]; i += stride {
				if use == searching && (i+j+k)%2 == 1 {
					continue
				}
				v := float64(fixed.data[i+fixed.n[0]*(j+fixed.n[1]*k)])
				if math.IsNaN(v) {
					continue
				}
				b := math.Round((v - lo) / span * (fixedBins - 1))
				b = math.Max(0, math.Min(fixedBins-1, b))
				s.samples = append(s.samples, sample{float32(i), float32(j), float32(k), int32(b) * templateBins})
			}
		}
	}
	return s
}

// cost is the negative normalized mutual information for m, the map from
// the series' patient coordinates to the template's: lower is a better
// fit. A sample that maps beyond the template's grid reads air, which is
// what lies around a head; one that maps where the template is not known
// is left out.
func (s *similarity) cost(m Affine) float64 {
	a := s.fixed.toPatient.then(m).then(s.template.toIndex)
	if s.serial {
		for c := range costChunks {
			s.count(a, c)
		}
	} else {
		var wg sync.WaitGroup
		for worker := range costWorkers {
			wg.Go(func() {
				for c := worker; c < costChunks; c += costWorkers {
					s.count(a, c)
				}
			})
		}
		wg.Wait()
	}
	var joint [fixedBins * templateBins]float64
	for c := range costChunks {
		for b, v := range s.hist[c] {
			joint[b] += v
		}
	}
	return -normalizedMI(joint[:])
}

// count fills part c of the histogram, a mapping the series' voxel indexes to
// the template's. It is most of the work of a fit, so the template is read
// here as grid.read does, with the same arithmetic and without its calls.
func (s *similarity) count(a Affine, c int) {
	h := &s.hist[c]
	clear(h[:])
	d := s.template.data
	nx, ny, nz := s.template.n[0], s.template.n[1], s.template.n[2]
	nxy := nx * ny
	endX, endY, endZ := float64(nx-1), float64(ny-1), float64(nz-1)
	n := len(s.samples)
	for _, at := range s.samples[c*n/costChunks : (c+1)*n/costChunks] {
		i, j, k := float64(at.i), float64(at.j), float64(at.k)
		row := int(at.row)
		x := float64(a[0][0]*i) + float64(a[0][1]*j) + float64(a[0][2]*k) + a[0][3]
		y := float64(a[1][0]*i) + float64(a[1][1]*j) + float64(a[1][2]*k) + a[1][3]
		z := float64(a[2][0]*i) + float64(a[2][1]*j) + float64(a[2][2]*k) + a[2][3]
		if !(x >= 0 && x <= endX && y >= 0 && y <= endY && z >= 0 && z <= endZ) {
			// Beyond the grid is air.
			h[row]++
			continue
		}
		var v float64
		if u, t, w := int(x), int(y), int(z); u < nx-1 && t < ny-1 && w < nz-1 {
			fx, fy, fz := x-float64(u), y-float64(t), z-float64(w)
			base := u + nx*(t+ny*w)
			d00, d10 := d[base:base+2:base+2], d[base+nx:base+nx+2:base+nx+2]
			base += nxy
			d01, d11 := d[base:base+2:base+2], d[base+nx:base+nx+2:base+nx+2]
			c000, c010, c001, c011 := float64(d00[0]), float64(d10[0]), float64(d01[0]), float64(d11[0])
			c00 := c000 + float64((float64(d00[1])-c000)*fx)
			c10 := c010 + float64((float64(d10[1])-c010)*fx)
			c01 := c001 + float64((float64(d01[1])-c001)*fx)
			c11 := c011 + float64((float64(d11[1])-c011)*fx)
			c0 := c00 + float64((c10-c00)*fy)
			c1 := c01 + float64((c11-c01)*fy)
			v = c0 + float64((c1-c0)*fz)
			if math.IsNaN(v) {
				continue
			}
		} else {
			// The last plane of the grid.
			var known bool
			if v, known = s.template.read([3]float64{x, y, z}); !known {
				continue
			}
		}
		pos := math.Max(0, math.Min(templateBins-1, v*(templateBins-1)))
		b := int(pos)
		if b >= templateBins-1 {
			h[row+templateBins-1]++
			continue
		}
		w := pos - float64(b)
		h[row+b] += 1 - w
		h[row+b+1] += w
	}
}

// read is the template's value at q, in its voxel indexes: air (zero)
// beyond the grid, and false where the grid holds no known value.
func (g *grid) read(q [3]float64) (float64, bool) {
	for a := range 3 {
		if q[a] < 0 || q[a] > float64(g.n[a]-1) {
			return 0, true
		}
	}
	return g.trilinear(q)
}

// normalizedMI is (H(F) + H(T)) / H(F,T) of a joint histogram, fixedBins
// rows of templateBins, and 0 for an empty one.
func normalizedMI(joint []float64) float64 {
	var total float64
	for _, v := range joint {
		total += v
	}
	if total <= 0 {
		return 0
	}
	var rows [fixedBins]float64
	var cols [templateBins]float64
	var hJoint float64
	for f := range fixedBins {
		for t := range templateBins {
			v := joint[f*templateBins+t]
			rows[f] += v
			cols[t] += v
			if v > 0 {
				p := v / total
				hJoint -= float64(p * logOf(p))
			}
		}
	}
	entropy := func(xs []float64) float64 {
		var h float64
		for _, v := range xs {
			if v > 0 {
				p := v / total
				h -= float64(p * logOf(p))
			}
		}
		return h
	}
	if hJoint <= 0 {
		return 0
	}
	return (entropy(rows[:]) + entropy(cols[:])) / hJoint
}

// percentiles are the values of g below which the shares lo and hi of its
// known values lie.
func percentiles(g *grid, lo, hi float64) (float64, float64) {
	values := make([]float32, 0, len(g.data))
	for _, v := range g.data {
		if !math.IsNaN(float64(v)) {
			values = append(values, v)
		}
	}
	if len(values) == 0 {
		return 0, 1
	}
	slices.Sort(values)
	at := func(share float64) float64 {
		return float64(values[min(len(values)-1, int(share*float64(len(values)-1)))])
	}
	return at(lo), at(hi)
}
