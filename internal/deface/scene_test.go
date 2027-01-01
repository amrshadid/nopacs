// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"encoding/binary"
	"math"
	"math/rand/v2"
	"strconv"
	"sync"
	"testing"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"
)

// scene is a made-up patient: the embedded template's own head with a skull
// around its brain, a neck, a trunk with lungs, ribs and a spine, arms and a
// table, each where asked for. Lengths are in the template's millimeters,
// about a tenth more than the patient's.
type scene struct {
	// trunk adds the shoulders and the trunk under the neck, and arms where the
	// arms are: "" none, "up" stretched above the head apart from it,
	// "beside" lying against it, "hands" bent, the hands held at the ears.
	trunk bool
	arms  string
	// table is where a table lies, in the patient's millimeters: its normal
	// (away from the patient) and its distance along it; nil for none.
	table *[3]float64
	// holder adds a head holder, a shell around the back of the head.
	holder bool
	// ball is an object of one substance alone, of this radius.
	ball float64
	// shoulder is one shoulder alone, its end a ball, going on toward the trunk.
	shoulder bool
	// second is where a second head and neck lie, from the first, in
	// millimeters; nil for none.
	second *[3]float64
	// legs is how many legs are in view, from the foot up, alone; 0 for none.
	legs int
	// vessels makes the patient one whose vessels alone are bright in MR, as
	// in an angiography: a heart, and tissue nearly as dark as air.
	vessels bool
	// back is a trunk wider than any view, this deep from front to back above
	// z 0 and below it, in millimeters, the step between over the third.
	back *[3]float64
}

// sceneHead is how the template's head lies in the patient.
var sceneHead = placement{rotate: [3]float64{4, -3, 8}, scale: [3]float64{0.9, 0.9, 0.88}}

// sceneToTemplate is its inverse, computed once.
var sceneToTemplate = sync.OnceValue(func() Affine {
	m, _ := sceneHead.affine().inverse()
	return m
})

// What a point of a scene is, as its CT value and its MR signal.
type matter struct{ ct, mr float64 }

var (
	inAir    = matter{-1000, 0}
	inBone   = matter{900, 0.05}
	inMuscle = matter{50, 0.5}
	inLung   = matter{-850, 0.02}
	inFoam   = matter{-930, 0}
	inShell  = matter{300, 0}
)

// at is what the scene holds at p, in the patient's coordinates.
func (s scene) at(tpl *Template, p [3]float64) matter {
	if s.ball > 0 {
		if dot3(p, p) <= s.ball*s.ball {
			return matter{10, 0.6}
		}
		return inAir
	}
	if s.shoulder {
		return shoulderAt(p)
	}
	if s.back != nil {
		return backAt(p, *s.back)
	}
	if s.legs > 0 {
		return legsAt(p, s.legs)
	}
	if s.second != nil {
		if m := (scene{}).at(tpl, [3]float64{p[0] - s.second[0], p[1] - s.second[1], p[2] - s.second[2]}); m != inAir {
			return m
		}
	}
	q := sceneToTemplate().Apply(p)
	i := tpl.intensity.toIndex.Apply(q)
	if v, known := tpl.intensity.trilinear(i); known && v > 0.1 {
		if d, _ := tpl.clearance().trilinear(i); d > 3 && d < 10 && q[2] > -45 {
			return inBone
		}
		return matter{100 * v, v}
	}
	if m, ok := s.bodyAt(q); ok {
		if s.vessels {
			if (ellipsoid{[3]float64{0, -15, -355}, [3]float64{62, 64, 62}}).contains(q) {
				return matter{40, 0.7 + 0.3*math.Sin(q[0]/12)*math.Cos(q[2]/14)}
			}
			m.mr *= 0.06
		}
		return m
	}
	if s.holder {
		if r := math.Hypot(q[0], q[1]-20); r > 122 && r < 126 && q[1] > 20 {
			return inShell
		}
	}
	if s.table != nil {
		switch d := dot3(p, unitOf(*s.table)) - math.Sqrt(dot3(*s.table, *s.table)); {
		case d >= 0 && d < 3 || d > 27 && d < 30:
			return inShell
		case d >= 3 && d <= 27:
			return inFoam
		}
	}
	return inAir
}

// bodyAt is the jaw, the neck, the trunk and the arms at q, in the template's
// coordinates, in which the chin lies near z -150 and the shoulders begin at
// -185. Each is a little different from slice to slice, as in a body.
func (s scene) bodyAt(q [3]float64) (matter, bool) {
	x, y, z := q[0], q[1], q[2]
	within := func(cx, cy, rx, ry float64) bool {
		u, v := (x-cx)/rx, (y-cy)/ry
		return u*u+v*v <= 1
	}
	drift := 1 + 0.0006*z
	muscle := matter{50 + 0.05*z, 0.5 * drift}
	if (s.arms == "up" || s.arms == "beside") && z > -230 && z < 260 {
		at, r := 175.0, 42-0.02*(z+230)
		if s.arms == "beside" {
			at = 82 + r
		}
		if within(at, 0, r, r) || within(-at, 0, r, r) {
			if within(at, 0, 12, 12) || within(-at, 0, 12, 12) {
				return inBone, true
			}
			return muscle, true
		}
	}
	if s.arms == "hands" {
		for _, side := range [2]float64{-1, 1} {
			hand := ellipsoid{[3]float64{117 * side, 10, -15}, [3]float64{14, 45, 52}}
			if hand.contains(q) || z < -50 && z > -230 && within((125+0.25*(-50-z))*side, 10, 27, 30) {
				return muscle, true
			}
		}
	}
	jaw := (ellipsoid{[3]float64{0, -35, -85}, [3]float64{60, 52, 66}}).contains(q)
	trunk := s.trunk && z < -185
	rx := 56 + 0.0016*(z+160)*(z+160)
	ry := rx + 4
	if z > -90 {
		rx, ry = min(rx, 62), min(ry, 66)
	}
	if trunk {
		grown := math.Sqrt(min(1, (-185-z)/45))
		rx, ry = 57+163*grown, 61+49*grown
		if z < -430 {
			fall := min(1, (-430-z)/100)
			rx, ry = 220-40*fall, 110+5*fall
		}
	}
	neck := z < -45 && (s.trunk || z > -185)
	if !jaw && !(neck && within(0, 15, rx, ry)) {
		return inAir, false
	}
	switch {
	case neck && within(0, 45, 16+math.Sin(z/5), 16):
		return inBone, true
	case z > -240 && within(0, -10, 9, 9):
		return inAir, true
	case trunk && z < -225 && z > -460 && !within(0, 15, 0.84*rx, 0.84*ry) && math.Mod(-z+0.6*y+300, 26) < 9:
		return inBone, true
	case trunk && z < -230 && z > -460 && (within(95, 15, lungAt(z), 1.2*lungAt(z)) || within(-95, 15, lungAt(z), 1.2*lungAt(z))):
		return inLung, true
	case trunk && z < -590 && z > -730 && (within(110, 40, 50, 14) || within(-110, 40, 50, 14)):
		return inBone, true
	}
	return muscle, true
}

// lungAt is half the width of a lung at the height z.
func lungAt(z float64) float64 {
	u := (z + 345) / 116
	return 64 * math.Sqrt(max(0, 1-u*u))
}

// shoulderAt is the left shoulder of a patient, arm down: round where it
// ends, and going on toward the trunk.
func shoulderAt(p [3]float64) matter {
	x, y, z := p[0]-200, p[1], p[2]
	if x*x+y*y+z*z <= 25*25 {
		return inBone
	}
	round := x*x/(75*75)+y*y/(85*85)+z*z/(85*85) <= 1
	arm := z < 0 && x*x/(60*60)+y*y/(75*75) <= 1
	trunk := x < 0 && z < 40 && y*y <= 80*80
	if round || arm || trunk {
		return inMuscle
	}
	return inAir
}

// backAt is the back: skin, muscle and a spine, from y -depth+60 to 60.
func backAt(p [3]float64, back [3]float64) matter {
	below := max(0, min(1, 0.5-p[2]/max(back[2], 1)))
	depth := back[0] + below*(back[1]-back[0])
	switch x, y := p[0], p[1]-20; {
	case p[1] > 60 || p[1] < 60-depth:
		return inAir
	case x*x+y*y < 18*18 && math.Mod(p[2]+1000, 30) < 24:
		return inBone
	case p[1] > 52 || p[1] < 68-depth:
		return matter{-100, 0.9}
	}
	return matter{50, 0.5 + 0.1*math.Sin(p[0]/11)*math.Cos(p[2]/13)}
}

// legsAt is count legs, the ankles at z 0: a foot toward the front, an ankle
// of 72 mm, a calf of 114 mm some 300 mm above it and a knee at 420 mm.
func legsAt(p [3]float64, count int) matter {
	x, y, z := p[0], p[1], p[2]
	if count == 2 {
		x = math.Abs(x) - 85
	}
	r := 36.0
	switch {
	case z > 300:
		r = 57 + 6*math.Sin((z-300)/60)
	case z > 30:
		r = 36 + 21*math.Sin((z-30)/270*math.Pi/2)
	}
	foot := z < -30 && z > -80 && math.Abs(x) < 46 && y > -190 && y < 50
	if !foot && (z <= -60 || x*x+y*y > r*r) {
		return inAir
	}
	if z > -60 && ((x-8)*(x-8)+(y+14)*(y+14) < 13*13 || (x+20)*(x+20)+(y-12)*(y-12) < 6*6) || z > 385 && z < 450 && x*x+y*y < 42*42 {
		return inBone
	}
	return matter{50, 0.5 + 0.1*math.Sin(x/9)*math.Cos(y/7)}
}

// view is how a scene is scanned.
type view struct {
	modality, part string
	// lo and hi are the corners of the field of view in the patient.
	lo, hi [3]float64
	// pixel and spacing are the pixels' size and the slices' distance.
	pixel, spacing float64
	// row and column are the directions of the images' rows and columns, axial
	// when zero.
	row, column [3]float64
	// reversed gives the slices from the last to the first.
	reversed bool
}

// wideView is an axial view of 500 mm a side from z lowest to highest.
func wideView(modality, part string, lowest, highest float64) view {
	return view{modality: modality, part: part, lo: [3]float64{-250, -250, lowest}, hi: [3]float64{250, 250, highest}, pixel: 4, spacing: 5}
}

// scan renders sc as v sees it, one data set a slice. A view whose images are
// oblique covers the box given and some of what lies around it.
func scan(t testing.TB, sc scene, v view) []*dataset.Dataset {
	t.Helper()
	tpl, err := Embedded()
	if err != nil {
		t.Fatal(err)
	}
	tpl.clearance()
	if v.row == ([3]float64{}) {
		v.row, v.column = [3]float64{1, 0, 0}, [3]float64{0, 1, 0}
	}
	normal := cross3(v.row, v.column)
	// The extent of the box along each direction of the images.
	var middle, half [3]float64
	for a := range 3 {
		middle[a] = (v.lo[a] + v.hi[a]) / 2
	}
	for w, way := range [3][3]float64{v.row, v.column, normal} {
		for a := range 3 {
			half[w] += math.Abs(way[a]) * (v.hi[a] - v.lo[a]) / 2
		}
	}
	s := seriesSpec{modality: v.modality, pixel: v.pixel, spacing: v.spacing, ctIntercept: -1024,
		cols: int(2 * half[0] / v.pixel), rows: int(2 * half[1] / v.pixel), slices: int(2 * half[2] / v.spacing)}
	point := func(i, j, k float64) [3]float64 {
		p := middle
		for a := range 3 {
			p[a] += (i+0.5)*v.pixel*v.row[a] - half[0]*v.row[a] + (j+0.5)*v.pixel*v.column[a] - half[1]*v.column[a] + (k+0.5)*v.spacing*normal[a] - half[2]*normal[a]
		}
		return p
	}
	out := make([]*dataset.Dataset, s.slices)
	var wg sync.WaitGroup
	pixels := make([][]byte, s.slices)
	for worker := range 4 {
		wg.Go(func() {
			for k := worker; k < s.slices; k += 4 {
				px := make([]byte, 2*s.rows*s.cols)
				noise := rand.New(rand.NewPCG(7, uint64(k))) // #nosec G404,G115 -- a test's noise, the same every time.
				for j := range s.rows {
					for i := range s.cols {
						m := sc.at(tpl, point(float64(i), float64(j), float64(k)))
						stored := math.Round(math.Abs(1000*m.mr + 12*noise.NormFloat64()))
						if v.modality == "CT" {
							stored = math.Round(max(0, m.ct+1024+12*noise.NormFloat64()))
						}
						binary.LittleEndian.PutUint16(px[2*(j*s.cols+i):], uint16(stored))
					}
				}
				pixels[k] = px
			}
		})
	}
	wg.Wait()
	number := func(v [3]float64) string {
		text := ""
		for a, x := range v {
			if a > 0 {
				text += `\`
			}
			text += strconv.FormatFloat(math.Round(x*1e6)/1e6, 'f', -1, 64)
		}
		return text
	}
	for k := range out {
		ds := sliceDataset(t, s, k, pixels[k])
		setText(t, ds, tag.New(0x0020, 0x0032), dataelem.DS, number(point(0, 0, float64(k))))
		setText(t, ds, tag.New(0x0020, 0x0037), dataelem.DS, number(v.row)+`\`+number(v.column))
		if v.part != "" {
			setText(t, ds, tagBodyPart, dataelem.CS, v.part)
		}
		at := k
		if v.reversed {
			at = len(out) - 1 - k
		}
		out[at] = ds
	}
	return out
}
