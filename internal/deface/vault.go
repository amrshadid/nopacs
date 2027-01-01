// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"cmp"
	"math"
	"slices"
)

// vaultsOf finds the runs of planes in which bone closes around a head's worth
// of soft tissue, those of minVault and more, the longest first.
func vaultsOf(g *grid) [][]*section {
	size := g.n[0] * g.n[1]
	p := newPlane(g.n[0], g.n[1])
	bone := make([]bool, size)
	labels := make([]int16, size)
	var runs [][]*section
	for k := g.n[2] - 1; k >= 0; k-- {
		data := g.data[k*size : (k+1)*size]
		some := false
		for at, v := range data {
			bone[at] = float64(v) >= boneHU
			some = some || bone[at]
		}
		if !some {
			continue
		}
		for _, inside := range p.vaults(bone, data, labels, k) {
			// One plane may miss a run: a suture, a thick slice.
			at := slices.IndexFunc(runs, func(run []*section) bool {
				last := run[len(run)-1]
				gap := last.plane - k
				return (gap == 1 || gap == 2) && math.Abs(last.center[0]-inside.center[0]) <= cutSteps*2 && math.Abs(last.center[1]-inside.center[1]) <= cutSteps*2
			})
			if at < 0 {
				runs = append(runs, []*section{inside})
				continue
			}
			runs[at] = append(runs[at], inside)
		}
	}
	runs = slices.DeleteFunc(runs, func(run []*section) bool { return float64(len(run))*lookSpacing < minVault })
	slices.SortStableFunc(runs, func(a, b []*section) int { return cmp.Compare(len(b), len(a)) })
	return runs
}

// vaults are the pieces of soft tissue of a head's size that bone closes
// around in one plane.
func (p *plane) vaults(bone []bool, data []float32, labels []int16, k int) []*section {
	wall := p.grow(bone, false)
	inside := p.filled(wall)
	for at := range inside {
		inside[at] = inside[at] && !wall[at]
	}
	clear(labels)
	var out []*section
	for _, s := range p.pieces(inside, data, labels, k) {
		// The wall was grown by a cell inward.
		across, deep := float64(s.hi[0]-s.lo[0]+3)*lookSpacing, float64(s.hi[1]-s.lo[1]+3)*lookSpacing
		if float64(s.cells)*lookSpacing*lookSpacing/100 < minVaultArea || across > maxAcross || deep > maxDeep || deep < minDeepToAcross*across {
			continue
		}
		soft := 0
		for at, label := range labels {
			if label == s.label && data[at] > -150 {
				soft++
			}
		}
		if float64(soft) >= minSoft*float64(s.cells) {
			out = append(out, s)
		}
	}
	return out
}
