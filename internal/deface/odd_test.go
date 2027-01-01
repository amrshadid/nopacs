// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"encoding/binary"
	"math/rand/v2"
	"slices"
	"strconv"
	"testing"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"
)

// TestOddVolumesEndInAReason guards the engine against what no scanner sends
// and anyone may: a single image, a view that is all tissue or none, tissue
// open to every side or to some, tiny and very uneven voxels, positions that
// are equal, not numbers or beyond any patient. None may make it panic, which
// would end the server, and each ends in a reason nopacs knows. The seed is
// fixed, so a failure comes again.
func TestOddVolumesEndInAReason(t *testing.T) {
	r := rand.New(rand.NewPCG(11, 2)) // #nosec G404 -- a test's own series, the same every time.
	pick := func(of ...float64) float64 { return of[r.IntN(len(of))] }
	parts := []string{"", "SPINE", "CSPINE", "WHOLEBODY", "CHEST", "HEAD", "KNEE"}
	seen := map[Reason]int{}
	for n := range 400 {
		modality := []string{"CT", "MR"}[n%2]
		s := seriesSpec{modality: modality, ctIntercept: -1024, cols: int(pick(1, 2, 9, 40, 64)), rows: int(pick(1, 2, 9, 40, 64)),
			slices: int(pick(1, 2, 9, 40, 64)), pixel: pick(0.01, 1, 4, 8, 12, 300), spacing: pick(0.01, 1, 5, 8, 60)}
		if n%4 > 1 {
			// A view as large as a head's or larger, which is looked at whole.
			s.cols, s.rows, s.slices = int(pick(20, 30, 50)), int(pick(30, 40, 60)), int(pick(30, 50, 70))
			s.pixel, s.spacing = pick(6, 8, 10), pick(5, 8)
		}
		shape := r.IntN(6)
		half := [3]float64{pick(0.3, 0.6, 1, 2), pick(0.2, 0.5, 1, 2), pick(0.5, 1, 2)}
		tissue := func(x, y, z float64) bool {
			switch shape {
			case 0:
				return true
			case 1:
				return false
			case 2:
				return r.IntN(2) == 0
			case 3: // A box, open where it is wider than the view.
				return max(x, -x) < half[0] && max(y, -y) < half[1] && max(z, -z) < half[2]
			case 4: // Shallower below than above.
				return max(y, -y) < half[1]*(0.7+0.3*z)
			}
			return x*x+y*y+z*z < half[0]
		}
		across := func(i, n int) float64 { return (2*float64(i)+1)/float64(n) - 1 }
		part, position, odd := parts[r.IntN(len(parts))], r.IntN(8), r.IntN(max(1, s.slices))
		series := make([]*dataset.Dataset, s.slices)
		for k := range series {
			px := make([]byte, 2*s.rows*s.cols)
			for j := range s.rows {
				for i := range s.cols {
					if tissue(across(i, s.cols), across(j, s.rows), across(k, s.slices)) {
						binary.LittleEndian.PutUint16(px[2*(j*s.cols+i):], uint16(1040+r.IntN(40))) // #nosec G115 -- under 1100.
					}
				}
			}
			ds := sliceDataset(t, s, k, px)
			if part != "" {
				setText(t, ds, tagBodyPart, dataelem.CS, part)
			}
			at := ""
			switch {
			case position == 1:
				at = `0\0\0`
			case position == 2 && k == odd:
				at = `NaN\0\0`
			case position == 3 && k == odd:
				at = `0\0\1e300`
			case position == 4:
				at = `1e15\-1e15\` + strconv.Itoa(k)
			case position == 5 && k == odd:
				at = `0\Inf\0`
			}
			if at != "" {
				setText(t, ds, tag.New(0x0020, 0x0032), dataelem.DS, at)
			}
			series[k] = ds
		}
		func() {
			defer func() {
				if v := recover(); v != nil {
					t.Errorf("volume %d (%+v, %s, shape %d, position %d) panics: %v", n, s, part, shape, position, v)
				}
			}()
			plan := decideEmbedded(t, series)
			seen[plan.Reason]++
			if plan.Outcome != Defaced && !slices.Contains(Reasons(), plan.Reason) {
				t.Errorf("volume %d ends in %s", n, plan)
			}
		}()
	}
	if seen[ReasonNotAHead] == 0 || seen[ReasonHeadNotFoundInView] == 0 {
		t.Errorf("the volumes end in %v; some are to be looked at", seen)
	}
}
