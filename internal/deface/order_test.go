// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"context"
	"slices"
	"strconv"
	"testing"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/tag"
)

// TestPicturesOutOfOrderAreRefused guards a series whose positions make a
// whole stack while its pictures were given to them in another order, as a
// program that sorts file names as text does (1, 10, 11, 2), or exchanged in
// pairs: the mask would fill slices that hold no face and leave it in others.
// The same series in order is taken.
func TestPicturesOutOfOrderAreRefused(t *testing.T) {
	t.Parallel()
	position := tag.New(0x0020, 0x0032) // Image Position (Patient), PS3.3 C.7.6.2.1.1.
	for _, modality := range []string{"CT", "MR"} {
		series, _ := templateSeries(t, modality, 8, -70)
		n := len(series)
		at := make([]string, n)
		for k, ds := range series {
			var err error
			if at[k], err = ds.GetTextValue(position); err != nil {
				t.Fatal(err)
			}
		}
		names := make([]string, n)
		for k := range names {
			names[k] = strconv.Itoa(k + 1)
		}
		slices.Sort(names)
		for _, tc := range []struct {
			name    string
			from    func(k int) int
			refused bool
		}{
			{"in order", func(k int) int { return k }, false},
			{"places by file name", func(k int) int { i, _ := strconv.Atoi(names[k]); return i - 1 }, true},
			{"pictures by file name", func(k int) int { return slices.Index(names, strconv.Itoa(k+1)) }, true},
			{"neighbors exchanged", func(k int) int { return min(k^1, n-1) }, true},
		} {
			for k, ds := range series {
				setText(t, ds, position, dataelem.DS, at[tc.from(k)])
			}
			h, err := assemble(context.Background(), series)
			if !tc.refused {
				if err != nil || h == nil {
					t.Errorf("%s, %s: %v", modality, tc.name, err)
				}
				continue
			}
			plan, err := Decide(context.Background(), series, Options{})
			if err != nil {
				t.Fatal(err)
			}
			if plan.Reason != ReasonUnevenSpacing {
				t.Errorf("%s, %s: %s %s %s; want it refused as %s", modality, tc.name, plan.Outcome, plan.Reason, plan.Detail, ReasonUnevenSpacing)
			}
		}
	}
}

// TestAPartOfTheStackMovedIsSeen guards a stack cut in two and joined the
// other way round: two slices at the seam differ far more than those around
// them do, while a stack that only begins or ends with empty slices does not.
func TestAPartOfTheStackMovedIsSeen(t *testing.T) {
	// A slice shows more the further up it lies, the empty ones nothing.
	judge := func(shows []float32) *refusal {
		o := &sliceOrder{}
		for _, v := range shows {
			plane := make([]float32, 64)
			for i := range plane {
				plane[i] = v
			}
			o.add(plane, 8)
		}
		return o.judge()
	}
	if r := judge([]float32{0, 0, 0, 50, 52, 54, 56, 58, 60, 62, 64, 66, 68, 0, 0}); r != nil {
		t.Errorf("a padded stack is refused: %v", r)
	}
	if r := judge([]float32{60, 62, 64, 66, 68, 70, 72, 30, 32, 34, 36, 38, 40, 42}); r == nil || r.reason != ReasonUnevenSpacing {
		t.Errorf("a stack with a part moved is %v; want %s", r, ReasonUnevenSpacing)
	}
}
