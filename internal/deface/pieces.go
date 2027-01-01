// SPDX-License-Identifier: Apache-2.0

package deface

import "math"

// leftPiece is what one piece of tissue a fill leaves comes to.
type leftPiece struct {
	size int
	// side is its volume, in cubic millimeters, when it is the rest of an ear,
	// and fold when it is a face drawn at the back edge of an MR; 0 otherwise.
	side, fold float64
}

// leftovers are the volumes, in cubic millimeters, of the largest piece of an
// ear and of the largest folded piece of a face among the pieces the fill
// leaves apart from the head, which is the largest piece of all. before is the
// tissue, and gone what was filled of it. A piece is measured as it is walked
// and only what may be an ear is kept, so a grid of any size takes little more
// than a flag for each of its voxels.
//
// spared reports whether a point of the template's coordinates was left for its
// nearness to the brain: no leftover lies there.
func leftovers(h *head, before, gone []bool, toTemplate Affine, lines gridLines, spared func([3]float64) bool) (side, fold float64) {
	g := h.working
	w := newPieceWalk(h, before, gone, toTemplate, lines)
	w.spared = spared
	done := make([]bool, len(before))
	var stack []int32
	var head leftPiece
	for start := range before {
		if !before[start] || gone[start] || done[start] {
			continue
		}
		w.begin()
		done[start] = true
		stack = append(stack[:0], int32(start)) // #nosec G115 -- a grid holds fewer voxels than 2³¹ (maxVoxels).
		for len(stack) > 0 {
			at := int(stack[len(stack)-1])
			stack = stack[:len(stack)-1]
			w.add(at)
			neighbors(g.n, at, func(b int) {
				if before[b] && !gone[b] && !done[b] {
					done[b] = true
					stack = append(stack, int32(b)) // #nosec G115 -- as above.
				}
			})
		}
		piece := w.end()
		if piece.size > head.size {
			piece, head = head, piece
		}
		side, fold = max(side, piece.side), max(fold, piece.fold)
	}
	return side, fold
}

// pieceWalk measures the pieces of a working grid, one after another.
type pieceWalk struct {
	g            *grid
	modality     string
	before, gone []bool
	toTemplate   Affine
	spared       func([3]float64) bool
	// voxel is the volume of a voxel, in cubic millimeters, and most how many
	// of them an ear holds at most.
	voxel float64
	most  int
	// axis is the stack's axis nearest the patient's front and back, front and
	// back the grid's index of its two edges, inward the step from the front
	// into the image, and folds whether the grid holds both edges of an MR.
	axis, front, back, inward int
	folds                     bool

	// What is known of the piece walked: how many voxels it has, the first of
	// them up to most, where they lie, how many lie at the cut, and how many
	// voxels they were cut from, with the sum of their values.
	size                    int
	kept                    []int32
	middle, least, greatest [3]float64
	cut, from               int
	sum                     float64
	folded                  bool
}

func newPieceWalk(h *head, before, gone []bool, toTemplate Affine, lines gridLines) *pieceWalk {
	g := h.working
	w := &pieceWalk{g: g, modality: h.modality, before: before, gone: gone, toTemplate: toTemplate, inward: 1}
	s := g.spacing()
	w.voxel = float64(float64(s[0]*s[1]) * s[2])
	w.most = int(maxEar / w.voxel)
	for a := range 3 {
		if math.Abs(toTemplate[1][a]) > math.Abs(toTemplate[1][w.axis]) {
			w.axis = a
		}
	}
	w.front, w.back = lines[w.axis][0], lines[w.axis][len(lines[w.axis])-1]
	if toTemplate[1][w.axis] < 0 {
		w.front, w.back, w.inward = w.back, w.front, -1
	}
	// The edges are the stack's own: a grid that does not hold both, being a
	// part of it, shows no such piece.
	w.folds = h.modality == "MR" && w.front >= 0 && w.back >= 0
	return w
}

// begin starts a piece.
func (w *pieceWalk) begin() {
	inf := math.Inf(1)
	w.size, w.kept, w.cut, w.from, w.sum, w.folded = 0, w.kept[:0], 0, 0, 0, false
	w.middle, w.least, w.greatest = [3]float64{}, [3]float64{inf, inf, inf}, [3]float64{-inf, -inf, -inf}
}

// add measures a voxel of the piece.
func (w *pieceWalk) add(at int) {
	w.size++
	if w.folds && !w.folded {
		w.folded = w.foldedAt(at)
	}
	if w.size > w.most {
		return
	}
	w.kept = append(w.kept, int32(at)) // #nosec G115 -- a grid holds fewer voxels than 2³¹ (maxVoxels).
	was := w.from
	neighbors(w.g.n, at, func(b int) {
		if w.before[b] && w.gone[b] {
			w.from++
			w.sum += float64(w.g.data[b])
		}
	})
	if w.from > was {
		w.cut++
	}
	p := w.toTemplate.Apply(indexOf(w.g.n, at))
	for a := range 3 {
		w.middle[a] += p[a]
		w.least[a], w.greatest[a] = min(w.least[a], p[a]), max(w.greatest[a], p[a])
	}
}

// end is what the piece comes to.
func (w *pieceWalk) end() leftPiece {
	out := leftPiece{size: w.size, side: w.ear()}
	if w.folded {
		out.fold = float64(w.size) * w.voxel
	}
	return out
}

// foldedAt reports whether the voxel lies at the back edge of the stack in a
// column where tissue reaches its front edge: where the tip of a face that the
// front edge cuts is drawn.
func (w *pieceWalk) foldedAt(at int) bool {
	n := w.g.n
	stride := [3]int{1, n[0], n[0] * n[1]}[w.axis]
	index := at / stride % n[w.axis]
	if index != w.back && index != w.back-w.inward {
		return false
	}
	// The two voxels at the front edge of the same column.
	edge := at + (w.front-index)*stride
	if !w.before[edge] && !w.before[edge+w.inward*stride] {
		return false
	}
	p := w.toTemplate.Apply(indexOf(n, edge))
	return math.Abs(p[0]) <= foldHalf && p[2] >= foldLow && p[2] <= foldHigh
}

// ear is the volume of the piece when it is the rest of an ear: one cut from
// tissue that was filled (minCutShare), no longer than an ear, with its middle
// where the ears are, and no part of something larger. Only its solid voxels
// count: the outermost voxels of a surface blend with air, and alone are a
// film that shows no ear. Nor do those spared for the brain: the fill stops
// short of it over the ears, and where a skull as dark as air parts the scalp
// left there from the head, that scalp is a piece of its own.
func (w *pieceWalk) ear() float64 {
	if w.size > w.most || w.from == 0 || float64(w.cut) < minCutShare*float64(w.size) {
		return 0
	}
	if max(w.greatest[0]-w.least[0], w.greatest[1]-w.least[1], w.greatest[2]-w.least[2]) > maxEarPiece {
		return 0
	}
	n := float64(w.size)
	if x, y, z := w.middle[0]/n, w.middle[1]/n, w.middle[2]/n; math.Abs(x) < sideFrom ||
		y < earFront || y > earBack || z < earLow || z > earHigh {
		return 0
	}
	solid := fleshHU
	if w.modality != "CT" {
		solid = w.sum / float64(2*w.from)
	}
	count := 0
	for _, at := range w.kept {
		if float64(w.g.data[at]) >= solid && !w.spared(w.toTemplate.Apply(indexOf(w.g.n, int(at)))) {
			count++
		}
	}
	size := float64(count) * w.voxel
	if size > maxSideLeft && w.larger() {
		return 0
	}
	return size
}

// larger reports whether the piece, with what it was cut from beside the head
// (standsFrom), holds more than an ear.
func (w *pieceWalk) larger() bool {
	seen := make(map[int32]bool, w.most)
	stack := make([]int32, 0, len(w.kept))
	for _, at := range w.kept {
		seen[at] = true
		stack = append(stack, at)
	}
	for len(stack) > 0 && len(seen) <= w.most {
		at := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		neighbors(w.g.n, int(at), func(b int) {
			next := int32(b) // #nosec G115 -- a grid holds fewer voxels than 2³¹ (maxVoxels).
			if seen[next] || !w.before[b] || !w.gone[b] || math.Abs(w.toTemplate.Apply(indexOf(w.g.n, b))[0]) < standsFrom {
				return
			}
			seen[next] = true
			stack = append(stack, next)
		})
	}
	return len(seen) > w.most
}
