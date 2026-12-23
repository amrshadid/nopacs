// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"context"
	"math"
	"slices"
	"strconv"
	"strings"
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

// TestABlockMovedBetweenEndsThatLookAlikeIsSeen guards a block of pictures
// moved from one end of the stack to the other, either way, where the two
// old ends that meet at the cut look alike, as the two sides of a sagittal
// MR do: no neighbors differ more than the others, but the two new ends are
// neighbors cut apart. The same stack in order, whose ends show anatomy and
// differ a little (a head the field of view cuts on both sides), is taken,
// and so is a padded stack whose head a shift kept whole.
func TestABlockMovedBetweenEndsThatLookAlikeIsSeen(t *testing.T) {
	const n, pixels = 40, 64
	// A head cut by the field of view on both sides: each slice shows most in
	// the middle and nearly as much at either end, and its pattern drifts from
	// one slice to the next, so slices farther apart differ more.
	head := make([][]float32, n)
	for k := range head {
		head[k] = make([]float32, pixels)
		level := 40 + 30*math.Sin(math.Pi*(float64(k)+0.5)/n)
		for i := range head[k] {
			head[k][i] = float32(level + 10*math.Sin(2*math.Pi*float64(i)/16+0.06*float64(k)))
		}
	}
	judge := func(stack [][]float32) *refusal {
		o := &sliceOrder{}
		for _, plane := range stack {
			o.add(plane, 8)
		}
		return o.judge()
	}
	// moved gives picture k the place k+by, the last by pictures the first
	// places.
	moved := func(stack [][]float32, by int) [][]float32 {
		out := make([][]float32, len(stack))
		for k := range stack {
			out[(k+by)%len(stack)] = stack[k]
		}
		return out
	}
	if r := judge(head); r != nil {
		t.Fatalf("the stack in order is refused: %v", r)
	}
	for _, by := range []int{4, 10, 20, 30, 36} {
		r := judge(moved(head, by))
		if r == nil || r.reason != ReasonUnevenSpacing || !strings.Contains(r.detail, "the two ends look like neighbors") {
			t.Errorf("the top %d of %d pictures moved to the bottom (the bottom %d to the top): %v; want %s, the ends joined",
				by, n, n-by, r, ReasonUnevenSpacing)
		}
	}
	empty := make([]float32, pixels)
	padded := slices.Concat([][]float32{empty, empty, empty, empty, empty, empty}, head[8:n-8],
		[][]float32{empty, empty, empty, empty, empty, empty})
	for _, by := range []int{3, len(padded) - 3} {
		if r := judge(moved(padded, by)); r != nil {
			t.Errorf("a padded stack shifted by %d with its head whole is refused: %v", by, r)
		}
	}
}

// TestAShiftOfNoiseAloneIsTaken guards a stack padded with the noise a
// scanner gives outside the head, 1 to 2 percent of the head's level: two
// planes of noise differ by chance, as much at the ends as one plane in, so
// ends that show no more than that are not compared, and a shift that moves
// only noise past the end, the head left whole, is taken.
func TestAShiftOfNoiseAloneIsTaken(t *testing.T) {
	const n, side = 28, 64
	seed := uint32(7)
	random := func() float32 {
		seed = seed*1664525 + 1013904223
		return float32(seed>>8) / (1 << 24)
	}
	var stack [][]float32
	for range 6 {
		plane := make([]float32, side*side)
		for i := range plane {
			plane[i] = 0.7 + 0.7*random()
		}
		stack = append(stack, plane)
	}
	for k := range n - 12 {
		plane := make([]float32, side*side)
		level := 40 + 30*math.Sin(math.Pi*(float64(k)+0.5)/float64(n-12))
		for i := range plane {
			plane[i] = float32(level + 10*math.Sin(2*math.Pi*float64(i%side)/16+0.06*float64(k)+float64(i/side)/9))
		}
		stack = append(stack, plane)
	}
	for range 6 {
		plane := make([]float32, side*side)
		for i := range plane {
			plane[i] = 0.7 + 0.7*random()
		}
		stack = append(stack, plane)
	}
	for _, by := range []int{0, 1, 2, 3, 4, 5, n - 5, n - 4, n - 3, n - 2, n - 1} {
		o := &sliceOrder{}
		for k := range stack {
			o.add(stack[(k+n-by)%n], side)
		}
		if r := o.judge(); r != nil {
			t.Errorf("the stack shifted by %d, noise alone moved past its end, is refused: %v", by, r)
		}
	}
}
