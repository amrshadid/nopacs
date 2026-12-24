// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"math"
	"slices"
)

// What tells a stack whose pictures are not in the order of their positions.
const (
	// orderStride is which pixels of a slice are compared, every fourth along
	// its rows and columns: enough to tell one slice from another.
	orderStride = 4
	// orderReach is how many differences on each side one is judged by.
	orderReach = 3
	// maxStranger is how many times its difference from the slice after the
	// next a slice's difference from the next one may be. Over 41 public head
	// CT and MR series it reached 1.11; with neighboring slices exchanged in
	// pairs it was 1.4 at least, and with the picture of each place taken from
	// a list of file names sorted as text (1, 10, 11, 2) 2.9.
	maxStranger = 1.3
	// maxAstray is how many times its difference from the slice most like it
	// elsewhere in the stack a slice's difference from the most like of those
	// beside it may be. Those series reached 1.11 in order, and 2.5 at least
	// with each picture of the sorted list given the next place: the slices
	// then taken out of their runs differ little more from those beside them
	// than these do from each other, but their own neighbors lie elsewhere.
	maxAstray = 1.7
	// besideReach is how far from a slice those beside it lie.
	besideReach = 2
	// astraySamples is about how many pixels of a slice are compared with
	// every other slice.
	astraySamples = 2048
	// maxSliceJump is how many times the differences around it the difference
	// between two neighboring slices may be: a part of the stack moved puts
	// the top of the head beside its base. Those series reached 2.9 in order
	// and, thin CT with a part moved, 25 at least; on thick CT (5 and more)
	// and on MR it is not always seen, since there the two old ends that meet
	// look alike (maxEndsJoined sees those).
	maxSliceJump = 6.0
	// maxEndsJoined is how many times the difference of the first and the
	// last slice the difference of the second and the second to last may be,
	// when both ends show something. A block of pictures moved from one end
	// of the stack to the other leaves at the two ends two pictures that were
	// neighbors: the four around the cut, last two and first two, are then
	// consecutive, and the two of them three steps apart differ much more
	// than the two side by side. Over 30 public head CT and MR series with a
	// tenth to nine tenths of the stack moved, either way (150 stacks), it
	// was 1.11 to 2.95, and at least 1.34 on the 81 that no other test here
	// saw. Two true ends (the top and the base of a head, or its two sides)
	// differ about as much either way: 0.88 to 1.00 on the 13 of those series
	// whose ends both show something, 0.80 to 1.11 on 148 copies of them cut
	// short at both ends, as much on both sides or not, as a field of view
	// that cuts the head does. The IXI T1 series are sagittal, so 60 of those
	// copies are heads cut on both sides, whose two ends are the two sides of
	// one face: 0.93 to 1.11, all taken. A made-up head exactly the same on
	// both sides reaches 2.2 and is refused: its two ends are one picture, as
	// a moved block's are, and no measure here tells them apart without
	// letting some moved blocks through.
	maxEndsJoined = 1.2
	// maxEndsApart is how much the first and the last slice may differ, as a
	// share of what the two show together, for the ends to be compared at
	// all: two pictures that were neighbors look alike, two true ends need
	// not. In the same 150 moved stacks it was at most 0.35; the two ends of
	// a template head cut at the neck, a dim one at the top and a dim one at
	// the base, differ 0.85 to 0.89 and differ less than slices 1 and the
	// second to last (1.65 times), since both show little.
	maxEndsApart = 0.5
	// emptyShare is how little a slice shows, against the fullest one, to be an
	// empty one at an end of the stack.
	emptyShare = 0.2
	// blankShare is how little an end slice shows, against the fullest one,
	// for the ends not to be compared: air and noise alone. A slice that shows
	// the edge of an ear is compared, since a part moved past it may hold
	// the rest of the ear.
	blankShare = 0.05
)

// sliceOrder finds neighboring slices that do not belong together. The
// positions of a stack may be whole while its pictures were given out in
// another order, by a program that sorted names as text: the head is then a
// shuffled one, which a fit can still take for a head, and the mask fills
// parts of slices that hold no face while the face stays in others.
type sliceOrder struct {
	ct bool
	// before is the slice before previous.
	previous, before []float32
	// apart is the mean difference of each slice from the next, and holds how
	// much each slice shows: its mean above air, or of an MR's signal.
	apart, holds []float64
	// across is the difference of each slice from the one after the next.
	across []float64
	// small is every slice in few pixels.
	small [][]float32
}

// add takes the next slice of the stack, rows of columns physical values.
func (o *sliceOrder) add(plane []float32, columns int) {
	var now []float32
	held := 0.0
	for start := 0; start < len(plane); start += columns * orderStride {
		for i := start; i < start+columns; i += orderStride {
			v := plane[i]
			if o.ct {
				// From air to dense tissue: metal and the padding outside the
				// scanned circle say nothing of the order.
				v = min(max(v, fillCT), 300) - fillCT
			}
			now = append(now, v)
			held += math.Abs(float64(v))
		}
	}
	o.holds = append(o.holds, held/float64(len(now)))
	if o.previous != nil {
		o.apart = append(o.apart, meanApart(now, o.previous))
	}
	if o.before != nil {
		o.across = append(o.across, meanApart(now, o.before))
	}
	o.previous, o.before = now, o.previous
	var few []float32
	for i := 0; i < len(now); i += max(1, len(now)/astraySamples) {
		few = append(few, now[i])
	}
	o.small = append(o.small, few)
}

// meanApart is the mean difference of two slices.
func meanApart(a, b []float32) float64 {
	sum := 0.0
	for i, v := range a {
		sum += math.Abs(float64(v) - float64(b[i]))
	}
	return sum / float64(len(a))
}

// strangest is the greatest difference of a slice from its neighbor as a
// multiple of what the slices on both sides of the one or the other differ by,
// and the first slice of the two. In a stack in order a slice is more like the
// next than the one after it, whatever the anatomy does; one that belongs
// elsewhere stands between two that are alike.
func (o *sliceOrder) strangest() (times float64, at int) {
	for i, d := range o.apart {
		for _, j := range []int{i - 1, i} {
			if j < 0 || j >= len(o.across) || o.across[j] == 0 {
				continue
			}
			if r := d / o.across[j]; r > times {
				times, at = r, i
			}
		}
	}
	return times, at
}

// astray is the greatest difference of a slice from the most like of those
// beside it, as a multiple of its difference from the most like of all others,
// and that slice. Empty slices are like one another wherever they are, so none
// is judged.
func (o *sliceOrder) astray() (times float64, at int) {
	least := emptyShare * slices.Max(o.holds)
	for i, a := range o.small {
		if o.holds[i] < least {
			continue
		}
		beside, elsewhere := math.Inf(1), math.Inf(1)
		for j, b := range o.small {
			switch {
			case j == i:
			case max(i-j, j-i) <= besideReach:
				beside = min(beside, meanApart(a, b))
			default:
				elsewhere = min(elsewhere, meanApart(a, b))
			}
		}
		if elsewhere == 0 {
			continue // One and the same slice twice: a made object, as a ball is, no scan.
		}
		if r := beside / elsewhere; r > times {
			times, at = r, i
		}
	}
	return times, at
}

// largest is the greatest difference between two neighboring slices, as a
// multiple of the median of those around it, and the first slice of the two.
// The empty slices a stack begins or ends with are left out, and so is the
// step at either end of what is left: a padded stack goes from nothing to the
// anatomy in one step.
func (o *sliceOrder) largest() (jump float64, at int) {
	least := emptyShare * slices.Max(o.holds)
	first, last := 0, len(o.holds)-1
	for first < last && o.holds[first] < least {
		first++
	}
	for last > first && o.holds[last] < least {
		last--
	}
	apart := o.apart[first:last]
	for i := 1; i < len(apart)-1; i++ {
		around := slices.Concat(apart[max(0, i-orderReach):i], apart[i+1:min(len(apart), i+1+orderReach)])
		slices.Sort(around)
		middle := (around[(len(around)-1)/2] + around[len(around)/2]) / 2
		if middle == 0 {
			continue // Slices that are one and the same.
		}
		if r := apart[i] / middle; r > jump {
			jump, at = r, first+i
		}
	}
	return jump, at
}

// joinedEnds is how many times the difference of the first and the last
// slice the difference of the second and the second to last is (see
// maxEndsJoined), or 0 when it is not judged: a stack of fewer than four
// slices, an end that shows nothing but air (a stack padded with empty
// slices, or a head that a shift kept whole within the stack, which the fit
// takes where it lies), two ends that do not look alike (maxEndsApart), or
// two ends that are one and the same picture.
func (o *sliceOrder) joinedEnds() float64 {
	n := len(o.small)
	if n < 4 {
		return 0
	}
	least := blankShare * slices.Max(o.holds)
	if o.holds[0] < least || o.holds[n-1] < least {
		return 0
	}
	ends := meanApart(o.small[0], o.small[n-1])
	shown := 0.0
	for i, v := range o.small[0] {
		shown += math.Abs(float64(v)) + math.Abs(float64(o.small[n-1][i]))
	}
	shown /= float64(len(o.small[0]))
	if ends == 0 || ends > maxEndsApart*shown {
		return 0
	}
	return meanApart(o.small[1], o.small[n-2]) / ends
}

// judge is why the stack's order cannot be trusted, or nil.
func (o *sliceOrder) judge() *refusal {
	const order = "the pictures do not seem to be in the order of their positions"
	if times, at := o.strangest(); times > maxStranger {
		return refuse(ReasonUnevenSpacing, "slices %d and %d differ %.1f times as much as the slices on both sides of one of them, at most %g: %s",
			at, at+1, times, maxStranger, order)
	}
	if times, at := o.astray(); times > maxAstray {
		return refuse(ReasonUnevenSpacing, "slice %d differs %.1f times as much from those beside it as from one elsewhere, at most %g: %s",
			at, times, maxAstray, order)
	}
	if jump, at := o.largest(); jump > maxSliceJump {
		return refuse(ReasonUnevenSpacing, "slices %d and %d differ %.1f times as much as the slices around them, at most %g: %s",
			at, at+1, jump, maxSliceJump, order)
	}
	if joined := o.joinedEnds(); joined > maxEndsJoined {
		n := len(o.small)
		return refuse(ReasonUnevenSpacing, "slices 1 and %d differ %.1f times as much as the first and the last, at most %g: "+
			"the two ends look like neighbors, a part of the stack moved from one end to the other; %s",
			n-2, joined, maxEndsJoined, order)
	}
	return nil
}
