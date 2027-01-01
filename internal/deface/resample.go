// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"math"
)

// grid is a volume of values on a regular lattice: a series' pixels averaged
// down, or a layer of the template. Index (i, j, k) is at
// data[i + n[0]*(j + n[1]*k)]. A value that is not known (the template
// beyond its published field of view) is NaN, and every sample that would
// read it is left out.
type grid struct {
	n [3]int
	// toPatient maps a voxel index to the patient coordinates of its center,
	// and toIndex back.
	toPatient, toIndex Affine
	data               []float32
}

// newGrid is a grid of n voxels, all zero, placed by toPatient.
func newGrid(n [3]int, toPatient Affine) (*grid, bool) {
	toIndex, ok := toPatient.inverse()
	if !ok {
		return nil, false
	}
	return &grid{n: n, toPatient: toPatient, toIndex: toIndex, data: make([]float32, n[0]*n[1]*n[2])}, true
}

// spacing is the distance between neighbors along each index axis, in
// millimeters.
func (g *grid) spacing() [3]float64 {
	var s [3]float64
	for c := range 3 {
		step := [3]float64{g.toPatient[0][c], g.toPatient[1][c], g.toPatient[2][c]}
		s[c] = math.Sqrt(dot3(step, step))
	}
	return s
}

// at is the position in the grid's data of the voxel nearest q, in voxel
// indexes, and false when q is outside the grid or the voxel is not known.
func (g *grid) at(q [3]float64) (int, bool) {
	i, j, k := math.Floor(q[0]+0.5), math.Floor(q[1]+0.5), math.Floor(q[2]+0.5)
	if !(i >= 0 && j >= 0 && k >= 0 && i < float64(g.n[0]) && j < float64(g.n[1]) && k < float64(g.n[2])) {
		return 0, false
	}
	at := int(i) + g.n[0]*(int(j)+g.n[1]*int(k))
	return at, !math.IsNaN(float64(g.data[at]))
}

// trilinear is the value at q, in voxel indexes, interpolated from its eight
// neighbors, and false when q is outside the grid or a neighbor is not known.
func (g *grid) trilinear(q [3]float64) (float64, bool) {
	x, y, z := q[0], q[1], q[2]
	if !(x >= 0 && y >= 0 && z >= 0) {
		return 0, false
	}
	i, j, k := int(x), int(y), int(z)
	nx, ny, nz := g.n[0], g.n[1], g.n[2]
	if i >= nx-1 || j >= ny-1 || k >= nz-1 {
		// The last plane is reached only exactly; a point on it is read
		// from the plane before with a weight of one on the far side.
		if i > nx-1 || j > ny-1 || k > nz-1 || x > float64(nx-1) || y > float64(ny-1) || z > float64(nz-1) {
			return 0, false
		}
		i, j, k = min(i, max(nx-2, 0)), min(j, max(ny-2, 0)), min(k, max(nz-2, 0))
		if nx < 2 || ny < 2 || nz < 2 {
			return 0, false
		}
	}
	fx, fy, fz := x-float64(i), y-float64(j), z-float64(k)
	base := i + nx*(j+ny*k)
	sx, sxy := 1, nx
	sz := nx * ny
	d := g.data
	c000, c100 := float64(d[base]), float64(d[base+sx])
	c010, c110 := float64(d[base+sxy]), float64(d[base+sxy+sx])
	c001, c101 := float64(d[base+sz]), float64(d[base+sz+sx])
	c011, c111 := float64(d[base+sz+sxy]), float64(d[base+sz+sxy+sx])
	c00 := c000 + float64((c100-c000)*fx)
	c10 := c010 + float64((c110-c010)*fx)
	c01 := c001 + float64((c101-c001)*fx)
	c11 := c011 + float64((c111-c011)*fx)
	c0 := c00 + float64((c10-c00)*fy)
	c1 := c01 + float64((c11-c01)*fy)
	v := c0 + float64((c1-c0)*fz)
	if math.IsNaN(v) {
		return 0, false
	}
	return v, true
}

// pooler averages the voxels of a fine lattice into the cells of a coarser
// one whose index axes are the same: cell t of an axis holds the voxels i
// with t <= i/r < t+1, r being the ratio of the cell's size to the voxel's.
// The work is a sum and a count per cell, so a series is pooled a slice at
// a time and never held at full size.
type pooler struct {
	n, cells [3]int
	ratio    [3]float64
	sum      []float64
	count    []int32
}

// newPooler pools a lattice of n voxels with spacing spacing into cells of
// at least target millimeters a side; an axis whose spacing is already
// coarser keeps its own.
func newPooler(n [3]int, spacing [3]float64, target float64) *pooler {
	p := &pooler{n: n}
	total := 1
	for a := range 3 {
		p.ratio[a] = math.Max(target, spacing[a]) / spacing[a]
		p.cells[a] = int(float64(n[a]-1)/p.ratio[a]) + 1
		total *= p.cells[a]
	}
	p.sum = make([]float64, total)
	p.count = make([]int32, total)
	return p
}

// cellOf is the cell along axis a that voxel i falls in.
func (p *pooler) cellOf(a, i int) int {
	return min(int(float64(i)/p.ratio[a]), p.cells[a]-1)
}

// addPlane adds plane k of the fine lattice, n[0] by n[1] values, x fastest.
func (p *pooler) addPlane(k int, values []float32) {
	tk := p.cellOf(2, k)
	cx, cy := p.cells[0], p.cells[1]
	for j := range p.n[1] {
		tj := p.cellOf(1, j)
		row := values[j*p.n[0] : (j+1)*p.n[0]]
		base := cx * (tj + cy*tk)
		for i, v := range row {
			at := base + p.cellOf(0, i)
			p.sum[at] += float64(v)
			p.count[at]++
		}
	}
}

// result is the pooled grid; fine places the fine lattice in the patient.
// A cell no voxel reached is NaN, as is one a NaN voxel reached.
func (p *pooler) result(fine Affine) (*grid, bool) {
	// The center of cell t is, in fine indexes, the mean of the voxels it
	// holds: t*r + (r-1)/2.
	var scale Affine
	for a := range 3 {
		scale[a][a] = p.ratio[a]
		scale[a][3] = (p.ratio[a] - 1) / 2
	}
	g, ok := newGrid(p.cells, scale.then(fine))
	if !ok {
		return nil, false
	}
	for at := range g.data {
		if p.count[at] == 0 {
			g.data[at] = float32(math.NaN())
			continue
		}
		g.data[at] = float32(p.sum[at] / float64(p.count[at]))
	}
	return g, true
}

// pool is g averaged into cells of at least target millimeters a side.
func pool(g *grid, target float64) *grid {
	p := newPooler(g.n, g.spacing(), target)
	plane := g.n[0] * g.n[1]
	for k := range g.n[2] {
		p.addPlane(k, g.data[k*plane:(k+1)*plane])
	}
	out, ok := p.result(g.toPatient)
	if !ok {
		// Pooling only scales the axes of an invertible map.
		panic("deface: a pooled grid cannot be placed")
	}
	return out
}
