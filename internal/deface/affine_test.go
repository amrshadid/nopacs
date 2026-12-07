// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"context"
	"math"
	"testing"
)

// TestAffineInverseAndShape guards the map arithmetic the fit and the mask
// rely on: a map and its inverse compose to nothing, det is the volume's
// scale, stretch is 1 for a rotation with one scale and the ratio of the
// scales otherwise, and a flat map has no inverse.
func TestAffineInverseAndShape(t *testing.T) {
	a := mapOf([]float64{5, -3, 7, 12, -8, 20, 10, -5, 3, 4, 2, -1}, [3]float64{1, 2, 3}, [3]float64{-4, 0, 9})
	inv, ok := a.inverse()
	if !ok {
		t.Fatal("an invertible map has no inverse")
	}
	p := [3]float64{30, -40, 55}
	q := a.then(inv).Apply(p)
	for c := range 3 {
		if math.Abs(q[c]-p[c]) > 1e-9 {
			t.Fatalf("a then its inverse sends %v to %v", p, q)
		}
	}
	scaled := mapOf([]float64{0, 0, 0, 30, 10, 0, 100 * math.Log(1.2), 100 * math.Log(1.2), 100 * math.Log(1.2), 0, 0, 0},
		[3]float64{}, [3]float64{})
	if d := scaled.det(); math.Abs(d-1.728) > 1e-9 {
		t.Errorf("det of a scale of 1.2 is %g; want 1.728", d)
	}
	if s := scaled.stretch(); math.Abs(s-1) > 1e-9 {
		t.Errorf("a rotation with one scale stretches %g; want 1", s)
	}
	uneven := Affine{{2, 0, 0, 0}, {0, 1, 0, 0}, {0, 0, 1.5, 0}}
	if s := uneven.stretch(); math.Abs(s-2) > 1e-9 {
		t.Errorf("scales of 2, 1 and 1.5 stretch %g; want 2", s)
	}
	if _, ok := (Affine{{1, 0, 0, 0}, {0, 1, 0, 0}, {0, 0, 0, 0}}).inverse(); ok {
		t.Error("a flat map has an inverse")
	}
}

// TestTrilinearAndPooling guards sampling: trilinear interpolation is exact
// on a linear field and refuses a point beside an unknown value or beyond
// the grid; pooling averages the voxels of each cell and places the cell at
// their mean.
func TestTrilinearAndPooling(t *testing.T) {
	g, _ := newGrid([3]int{6, 5, 4}, Affine{{1, 0, 0, 10}, {0, 1, 0, 20}, {0, 0, 1, 30}})
	for k := range 4 {
		for j := range 5 {
			for i := range 6 {
				g.data[i+6*(j+5*k)] = float32(i + 10*j + 100*k)
			}
		}
	}
	if v, ok := g.trilinear([3]float64{2.5, 1.25, 2.75}); !ok || math.Abs(v-(2.5+12.5+275)) > 1e-4 {
		t.Errorf("trilinear at (2.5, 1.25, 2.75) is %g, %v", v, ok)
	}
	if v, ok := g.trilinear([3]float64{5, 4, 3}); !ok || v != 5+40+300 {
		t.Errorf("trilinear at the last corner is %g, %v", v, ok)
	}
	if _, ok := g.trilinear([3]float64{5.01, 0, 0}); ok {
		t.Error("trilinear beyond the grid is a value")
	}
	if v, ok := g.read([3]float64{-1, 0, 0}); !ok || v != 0 {
		t.Errorf("read beyond the grid is %g, %v; want air", v, ok)
	}
	pooled := pool(g, 2)
	if pooled.n != [3]int{3, 3, 2} {
		t.Fatalf("pooled to %v", pooled.n)
	}
	// Cell (0, 0, 0) holds i 0-1, j 0-1, k 0-1: mean 0.5 + 5 + 50.
	if v := pooled.data[0]; math.Abs(float64(v)-55.5) > 1e-4 {
		t.Errorf("the first cell is %g; want 55.5", v)
	}
	if c := pooled.toPatient.Apply([3]float64{0, 0, 0}); c != [3]float64{10.5, 20.5, 30.5} {
		t.Errorf("the first cell's center is %v", c)
	}
	g.data[1] = float32(math.NaN())
	if _, ok := g.trilinear([3]float64{0.5, 0.5, 0.5}); ok {
		t.Error("trilinear beside an unknown value is a value")
	}
	if !math.IsNaN(float64(pool(g, 2).data[0])) {
		t.Error("a cell holding an unknown value is known")
	}
}

// TestMinimizeFindsAMinimum guards the optimizer: Nelder–Mead finds the
// minimum of a skewed quadratic bowl in four dimensions, the same point on
// every run, and stops when its context is done.
func TestMinimizeFindsAMinimum(t *testing.T) {
	f := func(p []float64) float64 {
		return (p[0]-3)*(p[0]-3) + 2*(p[1]+1)*(p[1]+1) + (p[2]-p[0])*(p[2]-p[0]) + 0.5*(p[3]-7)*(p[3]-7)
	}
	start, steps := []float64{0, 0, 0, 0}, []float64{1, 1, 1, 1}
	a, va, err := minimize(context.Background(), f, start, steps, 4000, 1e-12)
	if err != nil {
		t.Fatal(err)
	}
	b, _, _ := minimize(context.Background(), f, start, steps, 4000, 1e-12)
	want := []float64{3, -1, 3, 7}
	for c := range want {
		if math.Abs(a[c]-want[c]) > 1e-3 || a[c] != b[c] {
			t.Fatalf("the minimum found is %v (%g), then %v; want %v", a, va, b, want)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := minimize(ctx, f, start, steps, 4000, 1e-12); err == nil {
		t.Error("a done context did not stop the optimizer")
	}
}

// TestGateThresholds guards each threshold of the gate on measures just
// either side of it.
func TestGateThresholds(t *testing.T) {
	good := Measures{HeadOverlap: 0.95, FaceOverlap: 0.9, FaceVoxels: 2000, VolumeScale: 1, Stretch: 1.05}
	if judgeFit(good) != nil || judgeMask(good) != nil {
		t.Fatalf("good measures are refused")
	}
	for _, tc := range []struct {
		change func(*Measures)
		reason Reason
	}{
		{func(m *Measures) { m.VolumeScale = minVolumeScale - 0.01 }, ReasonFitTooPoor},
		{func(m *Measures) { m.VolumeScale = maxVolumeScale + 0.01 }, ReasonFitTooPoor},
		{func(m *Measures) { m.Stretch = maxStretch + 0.01 }, ReasonFitTooPoor},
		{func(m *Measures) { m.HeadOverlap = minHeadOverlap - 0.01 }, ReasonFitTooPoor},
		{func(m *Measures) { m.VoxelsInBrain = 1 }, ReasonMaskInBrain},
		{func(m *Measures) { m.FaceOverlap = minFaceOverlap - 0.01 }, ReasonMaskOutsideHead},
	} {
		m := good
		tc.change(&m)
		r := judgeFit(m)
		if r == nil {
			r = judgeMask(m)
		}
		if r == nil || r.reason != tc.reason {
			t.Errorf("%+v is %v; want %s", m, r, tc.reason)
		}
	}
	few := good
	few.FaceOverlap, few.FaceVoxels = 0.1, minFaceVoxels-1
	if r := judgeMask(few); r != nil {
		t.Errorf("a face overlap over %d voxels is judged: %v", few.FaceVoxels, r)
	}
}
