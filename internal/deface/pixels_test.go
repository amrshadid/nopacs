// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"math/rand/v2"
	"testing"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"
)

// TestPixelsAreReadAsTheLibraryReadsThem guards the engine's own reading of
// pixels, written for speed, over every layout it takes: 8, 16 and 32 bits
// allocated, all or fewer of them stored, with and without a sign, and other
// data in the bits that are not stored. Each value is the one the library
// gives, and the physical one is it under the rescale.
func TestPixelsAreReadAsTheLibraryReadsThem(t *testing.T) {
	noise := rand.New(rand.NewPCG(3, 4)) // #nosec G404 -- a test's noise, the same every time.
	for _, tc := range []struct{ allocated, stored int }{{8, 8}, {8, 6}, {16, 16}, {16, 12}, {16, 10}, {32, 32}, {32, 24}} {
		for _, sign := range []int{0, 1} {
			name := fmt.Sprintf("%d bits in %d, sign %d", tc.stored, tc.allocated, sign)
			const rows, cols = 16, 16
			px := make([]byte, rows*cols*tc.allocated/8)
			for at := range px {
				px[at] = byte(noise.UintN(256)) // #nosec G115 -- below 256.
			}
			s := seriesSpec{modality: "CT", rows: rows, cols: cols, pixel: 2, spacing: 2, ctIntercept: -1024}
			ds := sliceDataset(t, s, 0, nil)
			for at, v := range map[uint32]int{0x00280100: tc.allocated, 0x00280101: tc.stored, 0x00280102: tc.stored - 1, 0x00280103: sign} {
				ds.Remove(tag.Tag(at))
				addTo(t, ds, at, dataelem.US, binary.LittleEndian.AppendUint16(nil, uint16(v))) // #nosec G115 -- at most 32.
			}
			setText(t, ds, tag.New(0x0028, 0x1053), dataelem.DS, "0.5")
			addTo(t, ds, 0x7FE00010, dataelem.OW, px)
			infos, r := pixelsOf([]*dataset.Dataset{ds})
			if r != nil {
				t.Fatalf("%s: %v", name, r)
			}
			want, err := ds.StoredValues(0)
			if err != nil {
				t.Fatal(err)
			}
			physical, stored := make([]float32, rows*cols), make([]int64, rows*cols)
			reader := &frames{series: []*dataset.Dataset{ds}, infos: infos}
			if err := reader.physical(0, 0, physical, stored); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			below := 0
			for at, v := range want {
				if float64(stored[at]) != v || physical[at] != float32(v*0.5-1024) {
					t.Fatalf("%s: pixel %d is read as %d (%g); the library reads %g", name, at, stored[at], physical[at], v)
				}
				if v < 0 {
					below++
				}
			}
			if (below > 0) != (sign == 1) {
				t.Errorf("%s: %d values are below zero", name, below)
			}
		}
	}
}

// TestNoiseOutsideTheHeadIsTakenAsAir guards the fit of an image whose
// background is noise among the tissue's values: what is compared with the
// template holds air around the head, not the noise, and the head as it was.
// Left in, the noise shares the tissue's bins, and the same fit is like the
// template by 1.30, not 1.48.
func TestNoiseOutsideTheHeadIsTakenAsAir(t *testing.T) {
	t.Parallel()
	s := defaultSpec()
	s.ratio = true
	series := buildSeries(t, s)
	plan := decide(t, series, nil)
	if plan.Outcome != Defaced {
		t.Fatalf("the plan is %s (%+v)", plan, plan.Measures)
	}
	if plan.Measures.Similarity < 1.4 {
		t.Errorf("the fit is like the template by %.3f; want 1.4 or more", plan.Measures.Similarity)
	}
	h, err := assemble(context.Background(), series)
	if err != nil {
		t.Fatal(err)
	}
	head, _ := outline("MR", h.working)
	for at, v := range airOutside(h.working, head, 7).data {
		if was := h.working.data[at]; head[at] && v != was || !head[at] && v != 7 && !math.IsNaN(float64(was)) {
			t.Fatalf("voxel %d, in the head %t, is %g; it was %g", at, head[at], v, was)
		}
	}
}
