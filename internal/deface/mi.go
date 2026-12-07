// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"math"
	"sort"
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
// number of processors: the cost, and so the fit, are the same bytes on
// every machine.
const costChunks = 16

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
	// samples are voxel indexes of fixed, three to a sample, and bins the
	// histogram bin of each sample's value.
	samples []int32
	bins    []uint8
	hist    [costChunks][fixedBins * templateBins]float64
}

// newSimilarity samples fixed on a regular stride (all of it when it holds
// no more than maxSamples voxels), binning its values between lo and hi.
func newSimilarity(fixed, template *grid, lo, hi float64) *similarity {
	total := fixed.n[0] * fixed.n[1] * fixed.n[2]
	stride := 1
	for total/(stride*stride*stride) > maxSamples {
		stride++
	}
	s := &similarity{fixed: fixed, template: template}
	span := hi - lo
	if span <= 0 {
		span = 1
	}
	for k := 0; k < fixed.n[2]; k += stride {
		for j := 0; j < fixed.n[1]; j += stride {
			for i := 0; i < fixed.n[0]; i += stride {
				v := float64(fixed.data[i+fixed.n[0]*(j+fixed.n[1]*k)])
				if math.IsNaN(v) {
					continue
				}
				b := math.Round((v - lo) / span * (fixedBins - 1))
				b = math.Max(0, math.Min(fixedBins-1, b))
				s.samples = append(s.samples, int32(i), int32(j), int32(k))
				s.bins = append(s.bins, uint8(b))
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
	n := len(s.bins)
	var wg sync.WaitGroup
	for c := range costChunks {
		wg.Add(1)
		go func() {
			defer wg.Done()
			h := &s.hist[c]
			clear(h[:])
			for at := c * n / costChunks; at < (c+1)*n/costChunks; at++ {
				i := float64(s.samples[3*at])
				j := float64(s.samples[3*at+1])
				k := float64(s.samples[3*at+2])
				q := [3]float64{
					a[0][0]*i + a[0][1]*j + a[0][2]*k + a[0][3],
					a[1][0]*i + a[1][1]*j + a[1][2]*k + a[1][3],
					a[2][0]*i + a[2][1]*j + a[2][2]*k + a[2][3],
				}
				v, known := s.template.read(q)
				if !known {
					continue
				}
				row := int(s.bins[at]) * templateBins
				pos := v * (templateBins - 1)
				pos = math.Max(0, math.Min(templateBins-1, pos))
				b := int(pos)
				if b >= templateBins-1 {
					h[row+templateBins-1]++
					continue
				}
				w := pos - float64(b)
				h[row+b] += 1 - w
				h[row+b+1] += w
			}
		}()
	}
	wg.Wait()
	var joint [fixedBins * templateBins]float64
	for c := range costChunks {
		for b, v := range s.hist[c] {
			joint[b] += v
		}
	}
	return -normalizedMI(joint[:])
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
				hJoint -= p * math.Log(p)
			}
		}
	}
	entropy := func(xs []float64) float64 {
		var h float64
		for _, v := range xs {
			if v > 0 {
				p := v / total
				h -= p * math.Log(p)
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
	sort.Slice(values, func(a, b int) bool { return values[a] < values[b] })
	at := func(share float64) float64 {
		return float64(values[min(len(values)-1, int(share*float64(len(values)-1)))])
	}
	return at(lo), at(hi)
}
