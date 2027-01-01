// SPDX-License-Identifier: Apache-2.0

package deface

import "math"

// What may be a head without being one that can be fitted.
const (
	// headsApartAcross and the others are how far apart, in millimeters, the middles of two heads lie at the least, along one of them:
	// nearer, what was found twice is one head. Two heads side by side are a
	// head's width apart, one behind the other its depth, and one below the
	// other its height with some neck.
	headsApartAcross, headsApartDeep, headsApartHigh = 90.0, 130.0, 200.0
	// minSlabDeep is the least depth of a section of a head seen in a slab
	// narrower than it: from the brow to the back of the skull an adult's is
	// some 190 mm, and a neck's some 120. maxNeckDeep is the greatest of a
	// neck: a waist is deeper.
	minSlabDeep = 150.0
	maxNeckDeep = 155.0
	// maxNeckToHead is the greatest depth of a neck for the head's over it,
	// and headToNeck the millimeters above the neck's shallowest part within
	// which the head is that much deeper: there the jaw and the back of the
	// skull already are.
	maxNeckToHead = 0.7
	headToNeck    = 80.0
	// aboveAnyHU is a value, averaged over a cell, that little of a body
	// reaches in HU, teeth and the densest bone alone, and all of it does
	// where 1024 was not taken off. belowFat is under water's value and over
	// fat's: a body has fat.
	aboveAnyHU = 600.0
	belowFat   = -30.0
	// fewShare is the share of a view that is next to nothing of it, and
	// muchShare one that is more than bone.
	fewShare, muchShare = 0.01, 0.1
)

// foundHead is a piece of tissue that is a head, or may be one.
type foundHead struct {
	at     *place
	middle [3]float64
	sure   bool
}

// headsFound are the separate ones found in a view.
type headsFound []foundHead

// add keeps c unless it is one already found, which is then sure if either
// is.
func (all *headsFound) add(c foundHead) {
	for i, had := range *all {
		if math.Abs(had.middle[0]-c.middle[0]) < headsApartAcross && math.Abs(had.middle[1]-c.middle[1]) < headsApartDeep &&
			math.Abs(had.middle[2]-c.middle[2]) < headsApartHigh {
			if c.sure && !had.sure {
				(*all)[i] = c
			}
			return
		}
	}
	*all = append(*all, c)
}

// middleOf is the middle of the sections from left to right and from front to
// back, and the height of the first, in the grid's millimeters; zero for none.
func middleOf(of []*section) [3]float64 {
	var out [3]float64
	if len(of) == 0 {
		return out
	}
	for _, s := range of {
		out[0] += s.center[0]
		out[1] += s.center[1]
	}
	out[0], out[1] = out[0]/float64(len(of))*lookSpacing, out[1]/float64(len(of))*lookSpacing
	out[2] = float64(of[0].plane) * lookSpacing
	return out
}

// inHounsfieldUnits reports whether the values of g, a CT's, may be HU (PS3.3
// C.11.1.1.2). Air is -1000 there, and a view with none of it still holds fat,
// while one stored from 0 up holds neither, or is far above water throughout.
func inHounsfieldUnits(g *grid) bool {
	var known, air, fat, high float64
	for _, v := range g.data {
		x := float64(v)
		switch {
		case math.IsNaN(x):
			continue
		case x < ctTissueHU:
			air++
		case x < belowFat:
			fat++
		case x > aboveAnyHU:
			high++
		}
		known++
	}
	return air >= fewShare*known || fat >= fewShare*known && high < muchShare*known
}

// slabOfHead returns the sections of the path that may be a head's seen in a
// slab narrower than it, nil for none: pieces as deep as a head that go on
// beyond the view on both sides, reaching the eyes above the shallowest part of
// what follows them, when that is a neck. A back is such a piece too, in every
// scan of the spine, and gets shallower where it curves or the waist begins,
// but never by as much, nor in so short a way.
func (p path) slabOfHead() []*section {
	before := p.sections[:p.shoulders()]
	var slab []*section
	from, deepest := 0, 0.0
	for i, s := range before {
		_, deep := s.size()
		if s.openLeft < openShare || s.openRight < openShare || deep < minSlabDeep || deep > maxDeep {
			continue
		}
		if slab = append(slab, s); deep > deepest {
			deepest, from = deep, i
		}
	}
	if float64(len(slab))*lookSpacing < minHeadHeight {
		return nil
	}
	neck, shallow := from, math.Inf(1)
	for i, s := range before[from:] {
		if _, deep := s.size(); deep < shallow {
			neck, shallow = from+i, deep
		}
	}
	step := neck - int(headToNeck/lookSpacing)
	if shallow < maxAnkle || shallow > maxNeckDeep || float64(slab[0].plane-before[neck].plane)*lookSpacing < minAboveNeck || step < 0 {
		return nil
	}
	if _, above := before[step].size(); shallow > maxNeckToHead*deepest || shallow > maxNeckToHead*above {
		return nil
	}
	return slab
}

// neckUnder reports whether, as far under the top of the path as the eyes lie
// above a neck or more, a piece of a neck's size stands free under it with a
// trunk below: what joins the path to what lies beside it ends above the
// neck, as an arm held against the head does, and as a shoulder, whose trunk
// follows at once and to one side, does not.
func (s *sections) neckUnder(p path) bool {
	top := p.sections[0]
	least := top.plane - int(maxHeadHeight/lookSpacing)
	under := func(k int, least, most float64) bool {
		for _, in := range s.planes[k] {
			across, deep := in.size()
			if across >= least && across <= most && min(across, deep) >= maxAnkle && math.Abs(in.center[0]-top.center[0])*lookSpacing <= besideHead/2 {
				return true
			}
		}
		return false
	}
	for k := top.plane - int(minBeforeShoulders/lookSpacing); k >= max(0, least); k-- {
		if !under(k, maxAnkle, maxNeckDeep) {
			continue
		}
		for below := k - 1; below >= max(0, least-int(minHeadHeight/lookSpacing)); below-- {
			if under(below, shoulderAcross, math.Inf(1)) {
				return true
			}
		}
		return false
	}
	return false
}
