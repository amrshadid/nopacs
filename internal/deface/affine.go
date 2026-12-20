// SPDX-License-Identifier: Apache-2.0

package deface

import "math"

// Affine is a map of three-dimensional points, p' = M p + T: the first three
// columns of each row are M, the fourth T. Points are in millimeters, in DICOM
// patient coordinates (LPS: x to the patient's left, y posterior, z superior;
// PS3.3 C.7.6.2.1.1) or in a grid's voxel indexes.
type Affine [3][4]float64

// Apply maps p.
func (a Affine) Apply(p [3]float64) [3]float64 {
	var out [3]float64
	for r := range 3 {
		out[r] = dot3([3]float64(a[r][:3]), p) + a[r][3]
	}
	return out
}

// then is the map that applies a, then b.
func (a Affine) then(b Affine) Affine {
	var out Affine
	for r := range 3 {
		for c := range 4 {
			v := dot3([3]float64(b[r][:3]), [3]float64{a[0][c], a[1][c], a[2][c]})
			if c == 3 {
				v += b[r][3]
			}
			out[r][c] = v
		}
	}
	return out
}

// det is the determinant of the linear part: how much the map scales a
// volume.
func (a Affine) det() float64 {
	return dot3([3]float64(a[0][:3]), cross3([3]float64(a[1][:3]), [3]float64(a[2][:3])))
}

// inverse is the map that undoes a, and false when a flattens space and
// cannot be undone.
func (a Affine) inverse() (Affine, bool) {
	d := a.det()
	if d == 0 || math.IsNaN(d) || math.IsInf(d, 0) {
		return Affine{}, false
	}
	var m [3][3]float64
	m[0][0] = (float64(a[1][1]*a[2][2]) - float64(a[1][2]*a[2][1])) / d
	m[0][1] = (float64(a[0][2]*a[2][1]) - float64(a[0][1]*a[2][2])) / d
	m[0][2] = (float64(a[0][1]*a[1][2]) - float64(a[0][2]*a[1][1])) / d
	m[1][0] = (float64(a[1][2]*a[2][0]) - float64(a[1][0]*a[2][2])) / d
	m[1][1] = (float64(a[0][0]*a[2][2]) - float64(a[0][2]*a[2][0])) / d
	m[1][2] = (float64(a[0][2]*a[1][0]) - float64(a[0][0]*a[1][2])) / d
	m[2][0] = (float64(a[1][0]*a[2][1]) - float64(a[1][1]*a[2][0])) / d
	m[2][1] = (float64(a[0][1]*a[2][0]) - float64(a[0][0]*a[2][1])) / d
	m[2][2] = (float64(a[0][0]*a[1][1]) - float64(a[0][1]*a[1][0])) / d
	var out Affine
	for r := range 3 {
		out[r][0], out[r][1], out[r][2] = m[r][0], m[r][1], m[r][2]
		out[r][3] = -dot3(m[r], [3]float64{a[0][3], a[1][3], a[2][3]})
	}
	return out, true
}

// stretch is the ratio of the largest to the smallest factor by which the
// linear part stretches a direction (the square roots of the eigenvalues of
// MᵀM): 1 for a rotation with one scale, larger the more the map shears or
// stretches one way more than another.
func (a Affine) stretch() float64 {
	var g [3][3]float64
	for i := range 3 {
		for j := range 3 {
			for k := range 3 {
				g[i][j] += float64(a[k][i] * a[k][j])
			}
		}
	}
	lo, hi := symmetricEigenRange(g)
	if lo <= 0 {
		return math.Inf(1)
	}
	return math.Sqrt(hi / lo)
}

// turn is the angle, in degrees, between a and no turn at all: the larger of
// the angles by which the inverse of a moves the direction of the patient's
// front and that of the patient's top. It is 180 for a map that cannot be
// undone.
func (a Affine) turn() float64 {
	back, ok := a.inverse()
	if !ok {
		return 180
	}
	var worst float64
	// The second column is where posterior goes, the third where superior does.
	for _, c := range [2]int{1, 2} {
		to := [3]float64{back[0][c], back[1][c], back[2][c]}
		worst = math.Max(worst, acosOf(to[c]/math.Sqrt(dot3(to, to))))
	}
	return worst
}

// symmetricEigenRange is the smallest and largest eigenvalue of a symmetric
// 3 by 3 matrix, by the closed form for its characteristic polynomial.
func symmetricEigenRange(m [3][3]float64) (float64, float64) {
	off := [3]float64{m[0][1], m[0][2], m[1][2]}
	p1 := dot3(off, off)
	if p1 == 0 {
		lo := min(m[0][0], m[1][1], m[2][2])
		hi := max(m[0][0], m[1][1], m[2][2])
		return lo, hi
	}
	q := (m[0][0] + m[1][1] + m[2][2]) / 3
	on := [3]float64{m[0][0] - q, m[1][1] - q, m[2][2] - q}
	p2 := dot3(on, on) + float64(2*p1)
	p := math.Sqrt(p2 / 6)
	var b [3][3]float64
	for i := range 3 {
		for j := range 3 {
			b[i][j] = m[i][j] / p
			if i == j {
				b[i][j] -= q / p
			}
		}
	}
	phi := acosOf(dot3(b[0], cross3(b[1], b[2]))/2) / 3
	_, most := sincosOf(phi)
	_, least := sincosOf(phi + 120)
	return q + float64(2*p*least), q + float64(2*p*most)
}
