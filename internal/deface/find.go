// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"cmp"
	"context"
	"errors"
	"math"
	"slices"

	"github.com/amrshadid/go-dicom/dataset"
)

// How a head is told from the rest of a body. Two things are looked for:
//
//   - the vault, in CT: planes in which bone closes around soft tissue of a
//     head's size. Nothing else in a body does: ribs are open between each
//     other and close around lung, the pelvis is open at the front and the
//     back. It is found whatever lies against the head.
//   - the outline, in MR, and in CT where the vault is cut off: a piece of
//     tissue that begins below air, deeper than wide, stands free on both
//     sides, and stays of a head's size for minHeadHeight; or, where the top of
//     the view cuts it, one that narrows to a neck and widens to shoulders
//     below.
//
// Where the line is. A view that ends at the shoulders, the neck, the chin or
// the mouth holds no head: every scan of the chest or the cervical spine does
// so, the fit has nothing to hold on to there, and the eyes, without which
// neither a person nor a program finds a face, are not in it. One that reaches
// minAboveNeck above the narrowest part of the neck, an adult's eyes, or that
// holds minVault of the vault, whose base is at their height, holds a head.
const (
	// The size of a head's section in millimeters, from a newborn's to a large
	// adult's with its ears and its nose, turned up to 45 degrees.
	minAcross, maxAcross = 80.0, 215.0
	minDeep, maxDeep     = 95.0, 265.0
	// minDeepToAcross is the least depth of a head for its width: a head is
	// longer from front to back, a trunk from side to side.
	minDeepToAcross = 0.85
	// minFill is the least share of the ellipse of its extent a head's section
	// fills.
	minFill = 0.75
	// shoulderAcross is the width at and beyond which a section is a trunk's,
	// or a head's joined with something beside it.
	shoulderAcross = 230.0
	// minHeadHeight is how much of a head's outline has to stand free, and
	// minBeforeShoulders how far below its top the shoulders begin at the
	// earliest: a shoulder rises some 50 mm beside the neck.
	minHeadHeight      = 60.0
	minBeforeShoulders = 120.0
	// maxHeadHeight is how far down a head is followed, and read for the fit.
	maxHeadHeight = 300.0
	// minAboveNeck is how far above the narrowest part of the neck, which lies
	// some 30 mm under the chin, a view has to reach to hold the eyes, some
	// 110 mm above it.
	minAboveNeck = 130.0
	// minNeck is the least width and depth of an adult's neck: an arm is
	// thinner.
	minNeck = 95.0
	// maxAnkle is the greatest width or depth of an ankle, some 72 mm: the
	// calf, the ankle and the foot narrow and widen as a head, a neck and the
	// shoulders do.
	maxAnkle = 84.0
	// minNarrowing and minWidening are how much larger the head, and what
	// follows the neck, are than the neck.
	minNarrowing, minWidening = 1.25, 1.5
	// doubtHeight is how much of a head's outline has to stand free, before it
	// joins something else, for the view to be one that may hold a head.
	doubtHeight = 24.0
	// boneHU is a CT value, averaged over a cell of the coarse grid, that only
	// bone reaches.
	boneHU = 150.0
	// minVault is how much of the vault has to be seen, and minVaultArea the
	// least area it closes around, in cm²: the base of the skull closes around
	// the cerebellum for less, in a scan of the cervical spine.
	minVault     = 24.0
	minVaultArea = 40.0
	// minSoft is the least share of soft tissue within the vault.
	minSoft = 0.9
	// ringSectors is how many directions from the middle of a section are
	// asked for bone, and minRing the share that have it, where the vault is
	// not closed: after surgery, or in a newborn.
	ringSectors = 24
	minRing     = 0.5
	// smallestHead is, in cm², the least area of the largest section of a head
	// past its first year. In a scan of another part a smaller object that ends
	// in the dark above the bottom of the view is a heart, in an angiography
	// that shows little but vessels.
	smallestHead = 120.0
	// evenSpread is how little the values of an object may spread, as a share
	// of their middle, for it to be a test object filled with one substance.
	evenSpread = 0.35
)

// place is where in the patient a head lies.
type place struct {
	// lo and hi are the corners of the box around it.
	lo, hi [3]float64
	// look is the coarse grid it was found on, and beside the cells of it that
	// belong to something beside the head, as a raised arm.
	look   *grid
	beside []bool
}

// placeOfHead looks for a head in a series labeled part. It refuses a series
// without one as not a head, one that may hold a head it cannot tell from the
// rest, or more than one, as head not found, and one whose images it cannot
// look at by its label.
func placeOfHead(ctx context.Context, series []*dataset.Dataset, modality string, part bodyPart) (*place, error) {
	at, doubt, err := look(ctx, series, modality, part)
	var r *refusal
	switch {
	case errors.As(err, &r) && part == partElsewhere:
		return nil, refuse(ReasonNotAHead, "the Body Part Examined is another part, and no head can be looked for: %s", r.detail)
	case err != nil:
		return nil, err
	case at != nil:
		return at, nil
	case doubt != "":
		return nil, refuse(ReasonHeadNotFoundInView, "%s", doubt)
	case slices.ContainsFunc(series, func(ds *dataset.Dataset) bool { return headParts[textOf(ds, tagBodyPart)] }):
		return nil, refuse(ReasonHeadNotFoundInView, "the Body Part Examined names the head or the neck, and no head stands out in a field of view wider than one")
	}
	return nil, refuse(ReasonNotAHead, "no head is in the field of view")
}

// look looks for a head in each orientation of the series. doubt says why
// there may be one where none is found, "" for no doubt. A head found in one
// orientation is enough: a series of more than one is refused as it is
// assembled, whatever the others hold. One that cannot be read leaves the
// others to be looked at, and is the answer only where they hold none.
func look(ctx context.Context, series []*dataset.Dataset, modality string, part bodyPart) (at *place, doubt string, err error) {
	infos, r := pixelsOf(series)
	if r != nil {
		return nil, "", r
	}
	groups, skipped, err := lookGroups(ctx, series, infos)
	if err != nil {
		return nil, "", err
	}
	if skipped && part >= partSpine {
		doubt = "the images lie in more orientations than are looked at"
	}
	var failed error
	reader := &frames{series: series, infos: infos}
	for _, group := range groups {
		g, err := group.lookAt(ctx, reader)
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		if err != nil {
			failed = cmp.Or(failed, err)
			continue
		}
		if g == nil {
			continue
		}
		found, why := findHead(modality, g, part)
		if found != nil {
			return found, "", nil
		}
		doubt = cmp.Or(doubt, why)
	}
	if doubt != "" {
		return nil, doubt, nil
	}
	return nil, "", failed
}

// findHead finds the head in g, a grid whose axes are the patient's, and says
// why there may be one where none is found. Only one head can be fitted, and
// the series is said to be defaced as a whole, so a second one, or what may be
// one, leaves the first not found.
func findHead(modality string, g *grid, part bodyPart) (at *place, doubt string) {
	var tissue []bool
	if modality == "CT" {
		if !inHounsfieldUnits(g) {
			if part >= partSpine {
				return nil, "the CT values do not read as Hounsfield units"
			}
			return nil, ""
		}
		tissue = above(g, ctTissueHU)
	} else {
		threshold := tissueThreshold(thinnedGrid(g))
		tissue = above(g, threshold)
		if level, deviation, ok := background(g); ok && level > threshold {
			tissue = departing(g, level, departure*deviation)
		}
	}
	s := sectionsOf(modality, g, tissue)
	paths := s.paths(g)
	var found headsFound
	if modality == "CT" {
		for _, v := range vaultsOf(g) {
			found.add(foundHead{at: s.placeOfVault(g, v, paths), middle: middleOf(v), sure: true})
		}
	}
	for _, p := range paths {
		switch s.judge(modality, g, p, part) {
		case isHead:
			found.add(foundHead{at: s.placeOf(g, p, p.headLike()), middle: middleOf(p.headLike()), sure: true})
		case mayBeHead:
			of := p.slabOfHead()
			if len(of) == 0 {
				of = p.headLike()
			}
			found.add(foundHead{middle: middleOf(of)})
		}
	}
	switch {
	case len(found) > 1:
		return nil, "more than one piece of tissue may be a head"
	case len(found) == 1 && found[0].sure:
		return found[0].at, ""
	case len(found) == 1:
		return nil, "what may be a head is joined to what lies beside it, or goes on beyond the view"
	}
	return nil, ""
}

// thinnedGrid is g with at most some 200,000 of its values, enough for its
// percentiles.
func thinnedGrid(g *grid) *grid {
	const enough = 200_000
	step := len(g.data)/enough + 1
	out := &grid{n: [3]int{(len(g.data) + step - 1) / step, 1, 1}}
	for at := 0; at < len(g.data); at += step {
		out.data = append(out.data, g.data[at])
	}
	return out
}

// path is a piece of tissue followed down from its top, a section a plane.
type path struct {
	sections []*section
	// cut says the top of the view cuts it: nothing is known above it.
	cut bool
	// ends says it ends above the bottom of the view, with something known to
	// lie below it.
	ends bool
}

// paths are the pieces of tissue of s, each followed from its top down by the
// section that lies most under it, as far as a head reaches.
func (s *sections) paths(g *grid) []path {
	var out []path
	for k := s.n[2] - 1; k >= 0; k-- {
		for _, top := range s.planes[k] {
			if next, _ := s.beside(top, k+1, g); next != nil {
				continue
			}
			p := path{sections: []*section{top}}
			_, known := s.beside(top, k+1, g)
			p.cut = !known
			for len(p.sections) < int(maxHeadHeight/lookSpacing) {
				last := p.sections[len(p.sections)-1]
				next, known := s.beside(last, last.plane-1, g)
				if next == nil {
					p.ends = known
					break
				}
				p.sections = append(p.sections, next)
			}
			out = append(out, p)
		}
	}
	return out
}

// beside is the section of plane k that lies most over from, nil for none,
// and whether the plane is known there.
func (s *sections) beside(from *section, k int, g *grid) (*section, bool) {
	if k < 0 || k >= s.n[2] {
		return nil, false
	}
	counts := make([]int, len(s.planes[k])+1)
	known := 0
	for j := from.lo[1]; j <= from.hi[1]; j++ {
		for i := from.lo[0]; i <= from.hi[0]; i++ {
			if s.at(i, j, from.plane) != from.label {
				continue
			}
			counts[s.at(i, j, k)]++
			if !math.IsNaN(float64(g.data[i+s.n[0]*(j+s.n[1]*k)])) {
				known++
			}
		}
	}
	best := 0
	for label := 1; label < len(counts); label++ {
		if counts[label] > 0 && (best == 0 || counts[label] > counts[best]) {
			best = label
		}
	}
	if best == 0 {
		return nil, 2*known > from.cells
	}
	return s.planes[k][best-1], true
}

// headSized reports whether the section may be one across a head that stands
// free on both sides.
func (s *section) headSized() bool {
	across, deep := s.size()
	ellipse := math.Pi / 4 * float64((s.hi[0]-s.lo[0]+1)*(s.hi[1]-s.lo[1]+1))
	return across >= minAcross && across <= maxAcross && deep >= minDeep && deep <= maxDeep &&
		deep >= minDeepToAcross*across && float64(s.cells) >= minFill*ellipse && !s.open()
}

// shoulders is how many sections of the path come before the shoulders, or
// before the head joins something beside it; all of them when neither does.
func (p path) shoulders() int {
	for i, s := range p.sections {
		if across, _ := s.size(); across > shoulderAcross {
			return i
		}
	}
	return len(p.sections)
}

// headLike are the sections of the path, above the shoulders, that may be a
// head's.
func (p path) headLike() []*section {
	var out []*section
	for _, s := range p.sections[:p.shoulders()] {
		if s.headSized() {
			out = append(out, s)
		}
	}
	return out
}

// verdict is what a path is.
type verdict int

const (
	noHead verdict = iota
	mayBeHead
	isHead
)

// judge tells whether p is a head, by its outline.
func (s *sections) judge(modality string, g *grid, p path, part bodyPart) verdict {
	height := float64(len(p.headLike())) * lookSpacing
	shoulders := p.shoulders()
	joined := shoulders < len(p.sections)
	if part >= partNear && len(p.slabOfHead()) > 0 {
		return mayBeHead
	}
	if p.cut {
		// Between the eyes and the chin bone lies on every side; in a calf on
		// one.
		if height >= minHeadHeight && p.neckBelow() && (modality != "CT" || s.solid(g, p) && s.ringed(g, p)) {
			return isHead
		}
		return noHead
	}
	switch stands := height >= minHeadHeight && (!joined || float64(shoulders)*lookSpacing >= minBeforeShoulders); {
	case stands && modality == "CT":
		// Its vault is in view, and did not close: a phantom has none, a
		// shoulder bone on one side.
		if s.ringed(g, p) {
			return mayBeHead
		}
	case stands && p.ends && (s.even(g, p) || part == partElsewhere && p.largest() < smallestHead):
		return noHead
	case stands:
		return isHead
	case modality == "MR" && joined && height >= doubtHeight && !s.neckBeside(p, shoulders):
		if part >= partSpine || s.neckUnder(p) {
			return mayBeHead
		}
	}
	return noHead
}

// largest is the area of the largest of the path's sections that may be a
// head's, in cm².
func (p path) largest() float64 {
	most := 0.0
	for _, s := range p.headLike() {
		most = max(most, s.area())
	}
	return most
}

// neckBelow reports whether a path cut at the top of the view narrows to a
// neck far enough below it, and widens again.
func (p path) neckBelow() bool {
	before := p.sections[:p.shoulders()]
	if len(before) == 0 {
		return false
	}
	neck := 0
	for i, s := range before {
		if s.area() < before[neck].area() {
			neck = i
		}
	}
	if across, deep := before[neck].size(); float64(neck)*lookSpacing < minAboveNeck || min(across, deep) < maxAnkle {
		return false
	}
	narrow := before[neck].area()
	wider := func(all []*section, times float64) bool {
		return slices.ContainsFunc(all, func(s *section) bool { return s.area() >= times*narrow })
	}
	return wider(before[:neck], minNarrowing) && wider(p.sections[neck:], minWidening)
}

// neckBeside reports whether, where the path joins something, another piece
// of a neck's size stands beside it and goes on above it: the path is a
// shoulder.
func (s *sections) neckBeside(p path, joins int) bool {
	top := p.sections[0]
	for _, other := range s.planes[top.plane] {
		across, deep := other.size()
		if other != top && across <= maxAcross && min(across, deep) >= minNeck && top.plane+1 < s.n[2] {
			for _, over := range s.planes[top.plane+1] {
				if over.lo[0] <= other.hi[0] && other.lo[0] <= over.hi[0] && over.lo[1] <= other.hi[1] && other.lo[1] <= over.hi[1] {
					return true
				}
			}
		}
	}
	return false
}

// eachCell calls f with every cell of the sections given: its place in its
// plane and its value.
func (s *sections) eachCell(g *grid, of []*section, f func(in *section, i, j int, v float64)) {
	for _, in := range of {
		for j := in.lo[1]; j <= in.hi[1]; j++ {
			for i := in.lo[0]; i <= in.hi[0]; i++ {
				if s.at(i, j, in.plane) == in.label {
					f(in, i, j, float64(g.data[i+s.n[0]*(j+s.n[1]*in.plane)]))
				}
			}
		}
	}
}

// solid reports whether the path, in CT, is tissue and not a chest around its
// lungs.
func (s *sections) solid(g *grid, p path) bool {
	var all, tissue int
	s.eachCell(g, p.headLike(), func(_ *section, _, _ int, v float64) {
		all++
		if v >= ctTissueHU {
			tissue++
		}
	})
	return float64(tissue) >= 0.8*float64(all)
}

// even reports whether what the path holds is one substance.
func (s *sections) even(g *grid, p path) bool {
	var values []float64
	s.eachCell(g, p.headLike(), func(_ *section, _, _ int, v float64) { values = append(values, v) })
	if len(values) == 0 {
		return false
	}
	slices.Sort(values)
	at := func(share float64) float64 { return values[int(share*float64(len(values)-1))] }
	return at(0.9)-at(0.1) < evenSpread*math.Abs(at(0.5))
}

// ringed reports whether bone lies most of the way around the path, in as
// many planes as minVault holds.
func (s *sections) ringed(g *grid, p path) bool {
	planes := 0
	for _, in := range p.headLike() {
		var sectors [ringSectors]bool
		rx, ry := float64(in.hi[0]-in.lo[0]+1)/2, float64(in.hi[1]-in.lo[1]+1)/2
		for j := max(0, in.lo[1]-cutSteps); j <= min(s.n[1]-1, in.hi[1]+cutSteps); j++ {
			for i := max(0, in.lo[0]-cutSteps); i <= min(s.n[0]-1, in.hi[0]+cutSteps); i++ {
				if !(float64(g.data[i+s.n[0]*(j+s.n[1]*in.plane)]) >= boneHU) {
					continue
				}
				x, y := (float64(i)-in.center[0])/rx, (float64(j)-in.center[1])/ry
				if float64(x*x)+float64(y*y) >= 0.25 {
					sectors[sectorOf(x, y)] = true
				}
			}
		}
		count := 0
		for _, bone := range sectors {
			if bone {
				count++
			}
		}
		if count >= minRing*ringSectors {
			planes++
		}
	}
	return float64(planes)*lookSpacing >= minVault
}

// sectorOf is which of ringSectors equal shares of a turn holds the direction
// (x, y), told by the slopes of their edges: math.Atan2 may differ by a last
// bit from one processor to another.
func sectorOf(x, y float64) int {
	quarter := 0
	for !(x > 0 && y >= 0) {
		if x == 0 && y == 0 {
			return 0
		}
		x, y = y, -x
		quarter++
	}
	const each = ringSectors / 4
	sector := 0
	for step := 1; step < each; step++ {
		if sin, cos := sincosOf(90 * float64(step) / each); float64(y*cos) >= float64(x*sin) {
			sector = step
		}
	}
	return quarter*each + sector
}
