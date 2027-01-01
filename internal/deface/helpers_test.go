// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"encoding/binary"
	"fmt"
	"math"
	"math/rand/v2"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"
)

// slowBuild says a fit takes many times as long in this build (the race
// detector, or a 32-bit processor's instructions): the tests of many
// placements of one head then run one of them. The 64-bit builds run all.
const slowBuild = raceEnabled || strconv.IntSize == 32

// ellipsoid is a solid ellipsoid in patient coordinates (millimeters).
type ellipsoid struct {
	center, semi [3]float64
}

func (e ellipsoid) contains(p [3]float64) bool {
	var s float64
	for a := range 3 {
		d := (p[a] - e.center[a]) / e.semi[a]
		s += d * d
	}
	return s <= 1
}

// grown is e with each semi-axis longer by margin.
func (e ellipsoid) grown(margin float64) ellipsoid {
	return ellipsoid{e.center, [3]float64{e.semi[0] + margin, e.semi[1] + margin, e.semi[2] + margin}}
}

// The synthetic head, in its own coordinates (LPS: x to the left, y
// posterior, z superior; the face is toward negative y). A scalp ellipsoid,
// a dark skull shell, a brain in the upper part with ventricles, eyes, a
// nose, a chin and two ears; a bright spot on the left breaks the mirror
// symmetry.
var (
	phHead       = ellipsoid{[3]float64{0, 0, 0}, [3]float64{75, 95, 105}}
	phSkull      = ellipsoid{[3]float64{0, 3, 18}, [3]float64{70, 88, 78}}
	phBrain      = ellipsoid{[3]float64{0, 5, 22}, [3]float64{62, 80, 66}}
	phVentricleL = ellipsoid{[3]float64{12, 5, 28}, [3]float64{6, 25, 12}}
	phVentricleR = ellipsoid{[3]float64{-12, 5, 28}, [3]float64{6, 25, 12}}
	phSpot       = ellipsoid{[3]float64{25, 30, 45}, [3]float64{8, 8, 8}}
	phEyeL       = ellipsoid{[3]float64{30, -74, -12}, [3]float64{12, 12, 12}}
	phEyeR       = ellipsoid{[3]float64{-30, -74, -12}, [3]float64{12, 12, 12}}
	phNose       = ellipsoid{[3]float64{0, -96, -30}, [3]float64{12, 18, 24}}
	phChin       = ellipsoid{[3]float64{0, -72, -88}, [3]float64{30, 26, 22}}
	phEarL       = ellipsoid{[3]float64{78, 5, -10}, [3]float64{9, 15, 25}}
	phEarR       = ellipsoid{[3]float64{-78, 5, -10}, [3]float64{9, 15, 25}}
)

// phantomOptions change the synthetic head for the tests that need another.
type phantomOptions struct {
	// drift is how much a CT's tissue changes a millimeter up the body, in
	// Hounsfield units: ellipsoids are the same above and below their middle,
	// as no head is, and slices that alike are taken for ones out of order.
	drift float64
	// noFace leaves out the nose and chin and cuts the head in front of and
	// below the plane of the face mask: a head with no face where the
	// template has one.
	noFace bool
	// sphere is a ball of this radius in place of the head.
	sphere float64
	// brainGrow makes the brain larger by this many millimeters along each
	// semi-axis, over the skull: a real brain that reaches beyond where an
	// affine fit of the template puts the template's brain.
	brainGrow float64
}

// phantomMR is the synthetic head's MR value at p: 0 is air.
func phantomMR(p [3]float64, o phantomOptions) float64 {
	if o.sphere > 0 {
		if p[0]*p[0]+p[1]*p[1]+p[2]*p[2] <= o.sphere*o.sphere {
			return 0.6
		}
		return 0
	}
	if o.noFace && phantomFacePlane(p) {
		return 0
	}
	switch {
	case phSpot.contains(p):
		return 1.0
	case phVentricleL.contains(p) || phVentricleR.contains(p):
		return 0.25
	case phBrain.grown(o.brainGrow).contains(p):
		return 0.8
	case phSkull.contains(p):
		return 0.12
	case phEyeL.contains(p) || phEyeR.contains(p):
		return 0.35
	case phHead.contains(p):
		return 0.55
	case !o.noFace && (phNose.contains(p) || phChin.contains(p)):
		return 0.55
	case phEarL.contains(p) || phEarR.contains(p):
		return 0.5
	}
	return 0
}

// phantomCT is the synthetic head's CT value at p, in Hounsfield units.
func phantomCT(p [3]float64, o phantomOptions) float64 {
	switch phantomMR(p, o) {
	case 0:
		return -1000
	case 0.12:
		return 1200 // bone
	case 0.25:
		return 5 // fluid
	case 0.8, 1.0:
		return 35
	case 0.35:
		return 10
	default:
		return 45
	}
}

// phantomFacePlane is the half-space the synthetic face mask takes: in front
// of and below the plane through the brow (y -84, z +30) and a point under
// the brain behind the jaw (y +10, z -110).
func phantomFacePlane(p [3]float64) bool {
	by, bz := -84.0, 30.0
	qy, qz := 10.0, -110.0
	// The normal toward the front (negative y) of the line from brow to Q.
	ny, nz := -(qz - bz), qy-by
	if ny > 0 {
		ny, nz = -ny, -nz
	}
	return ny*(p[1]-by)+nz*(p[2]-bz) > 0
}

// phantomFace is the synthetic head's face mask at p: the face plane's
// half-space, the nose, the chin and the ears, never within 6 mm of the
// brain.
func phantomFace(p [3]float64) bool {
	if phBrain.grown(6).contains(p) {
		return false
	}
	// The ears with room around them, as the embedded template's are drawn: a
	// mask that ends at their surface leaves their rim under a fit 2 mm off.
	return phantomFacePlane(p) || phNose.contains(p) || phChin.contains(p) ||
		phEarL.grown(5).contains(p) || phEarR.grown(5).contains(p)
}

var (
	phantomOnce sync.Once
	phantomTpl  *Template
)

// phantomTemplate is the synthetic head as a template at 2 mm: its MR
// values, the share of each voxel that is face and that is brain (eight
// points a voxel), and no known intensity below z = -120, as the real
// template has none below its field of view.
func phantomTemplate() *Template {
	phantomOnce.Do(func() { phantomTpl = buildPhantomTemplate(phantomFace) })
	return phantomTpl
}

// buildPhantomTemplate is phantomTemplate with the face mask given.
func buildPhantomTemplate(face func([3]float64) bool) *Template {
	n := [3]int{101, 121, 131}
	toPatient := Affine{{2, 0, 0, -100}, {0, 2, 0, -130}, {0, 0, 2, -140}}
	layers := make([]*grid, 3)
	for l := range layers {
		layers[l], _ = newGrid(n, toPatient)
	}
	for k := range n[2] {
		for j := range n[1] {
			for i := range n[0] {
				at := i + n[0]*(j+n[1]*k)
				p := toPatient.Apply([3]float64{float64(i), float64(j), float64(k)})
				if p[2] < -120 {
					layers[0].data[at] = float32(math.NaN())
				} else {
					layers[0].data[at] = float32(phantomMR(p, phantomOptions{}))
				}
				var f, b int
				for _, d := range [8][3]float64{{-.5, -.5, -.5}, {.5, -.5, -.5}, {-.5, .5, -.5}, {.5, .5, -.5},
					{-.5, -.5, .5}, {.5, -.5, .5}, {-.5, .5, .5}, {.5, .5, .5}} {
					s := [3]float64{p[0] + d[0], p[1] + d[1], p[2] + d[2]}
					if face(s) {
						f++
					}
					if phBrain.contains(s) {
						b++
					}
				}
				layers[1].data[at] = float32(f) / 8
				layers[2].data[at] = float32(b) / 8
			}
		}
	}
	return &Template{intensity: layers[0], face: layers[1], brain: layers[2]}
}

// placement is where the synthetic head lies in a series: the map from the
// head's coordinates to the series' patient coordinates.
type placement struct {
	shift  [3]float64
	rotate [3]float64 // degrees about x, y, z
	scale  [3]float64
}

func (pl placement) affine() Affine {
	p := []float64{pl.shift[0], pl.shift[1], pl.shift[2], pl.rotate[0], pl.rotate[1], pl.rotate[2],
		100 * math.Log(pl.scale[0]), 100 * math.Log(pl.scale[1]), 100 * math.Log(pl.scale[2]), 0, 0, 0}
	return mapOf(p, [3]float64{}, [3]float64{})
}

// seriesSpec is how a synthetic series is laid out.
type seriesSpec struct {
	modality       string
	rows, cols     int
	slices         int
	pixel, spacing float64 // millimeters
	origin         [3]float64
	place          placement
	phantom        phantomOptions
	// ctUnsigned stores CT as unsigned values with this intercept.
	ctIntercept float64
	// padRadius, for CT, is the radius in millimeters of the reconstructed
	// circle about the middle of each slice: the pixels beyond it hold the
	// stored value 0, as a scanner's padding outside the circle does.
	padRadius float64
	// tilt is the gantry's, in degrees: each slice lies farther along y than
	// the one before by its tangent, and Gantry/Detector Tilt says so.
	tilt float64
	// ratio makes an MR the ratio of two images, as an MP2RAGE's uniform image
	// is: what has no signal, the air and the skull, is noise about the middle
	// of the range, the brain is hardly told from it and the scalp is bright.
	ratio bool
	// blank is how many rows at the top of each slice hold zeros, as where a
	// face was removed before.
	blank int
	// edit changes slice k's data set after it is built.
	edit func(k int, ds *dataset.Dataset)
}

// defaultSpec is an axial MR of the synthetic head: 1.5 mm pixels, 2.5 mm
// slices, a field of view of 240 by 240 by 250 mm.
func defaultSpec() seriesSpec {
	return seriesSpec{
		modality: "MR", rows: 160, cols: 160, slices: 100, pixel: 1.5, spacing: 2.5,
		origin: [3]float64{-119.25, -119.25, -125},
		place:  placement{scale: [3]float64{1, 1, 1}},
	}
}

// stackPoint is the patient position of pixel (column i, row j) of slice k.
func (s seriesSpec) stackPoint(i, j, k int) [3]float64 {
	z := float64(k) * s.spacing
	return [3]float64{s.origin[0] + float64(i)*s.pixel, s.origin[1] + float64(j)*s.pixel + z*math.Tan(s.tilt*math.Pi/180), s.origin[2] + z}
}

// buildSeries renders the synthetic head into one data set a slice.
func buildSeries(t testing.TB, s seriesSpec) []*dataset.Dataset {
	t.Helper()
	toHead, ok := s.place.affine().inverse()
	if !ok {
		t.Fatal("the placement cannot be inverted")
	}
	out := make([]*dataset.Dataset, s.slices)
	noise := rand.New(rand.NewPCG(1, 2)) // #nosec G404 -- a test's noise, the same every time.
	for k := range s.slices {
		px := make([]byte, 2*s.rows*s.cols)
		for j := range s.rows {
			for i := range s.cols {
				q := toHead.Apply(s.stackPoint(i, j, k))
				var v int
				dx, dy := (float64(i)-float64(s.cols-1)/2)*s.pixel, (float64(j)-float64(s.rows-1)/2)*s.pixel
				if s.modality == "CT" && s.padRadius > 0 && dx*dx+dy*dy > s.padRadius*s.padRadius {
					v = 0
				} else if s.modality == "CT" {
					hu := phantomCT(q, s.phantom)
					if hu > fillCT {
						hu += s.phantom.drift * q[2]
					}
					v = int(math.Round(hu - s.ctIntercept))
				} else if j < s.blank {
					v = 0
				} else if s.ratio {
					v = ratioOf(phantomMR(q, s.phantom), noise)
				} else {
					v = int(math.Round(1000 * phantomMR(q, s.phantom)))
				}
				binary.LittleEndian.PutUint16(px[2*(j*s.cols+i):], uint16(v)) // #nosec G115 -- the head's values are 0 to 2300.
			}
		}
		ds := sliceDataset(t, s, k, px)
		if s.tilt != 0 {
			setText(t, ds, tagGantryTilt, dataelem.DS, strconv.FormatFloat(s.tilt, 'f', -1, 64))
		}
		if s.edit != nil {
			s.edit(k, ds)
		}
		out[k] = ds
	}
	return out
}

// ratioOf is the stored value, 0 to 4095, of a ratio image where the synthetic
// head's MR value is v.
func ratioOf(v float64, noise *rand.Rand) int {
	switch v {
	case 0, 0.12:
		return 1700 + noise.IntN(696)
	case 0.25:
		return 300
	case 0.8, 1.0:
		return int(math.Round(2750 * v))
	default:
		return 3700
	}
}

// sliceDataset is slice k's data set with the pixels given.
func sliceDataset(t testing.TB, s seriesSpec, k int, px []byte) *dataset.Dataset {
	t.Helper()
	ds := dataset.NewDataset()
	ds.SetTransferSyntaxUID("1.2.840.10008.1.2.1")
	us := func(v int) []byte { return binary.LittleEndian.AppendUint16(nil, uint16(v)) } // #nosec G115 -- sizes of a test's own series.
	// At most 16 characters, as DS allows (PS3.5 6.2).
	f := func(v float64) string { return strconv.FormatFloat(math.Round(v*1e4)/1e4, 'f', -1, 64) }
	pos := s.stackPoint(0, 0, k)
	sop := "1.2.840.10008.5.1.4.1.1.4"
	if s.modality == "CT" {
		sop = "1.2.840.10008.5.1.4.1.1.2"
	}
	elems := []struct {
		t  uint32
		vr dataelem.VR
		v  any
	}{
		{0x00080008, dataelem.CS, `ORIGINAL\PRIMARY\AXIAL`},
		{0x00080016, dataelem.UI, sop},
		{0x00080018, dataelem.UI, fmt.Sprintf("2.25.1001.%d", k)},
		{0x00080060, dataelem.CS, s.modality},
		{0x00180050, dataelem.DS, f(s.spacing)},
		{0x0020000E, dataelem.UI, "2.25.1002"},
		{0x00200032, dataelem.DS, f(pos[0]) + `\` + f(pos[1]) + `\` + f(pos[2])},
		{0x00200037, dataelem.DS, `1\0\0\0\1\0`},
		{0x00280002, dataelem.US, us(1)},
		{0x00280004, dataelem.CS, "MONOCHROME2"},
		{0x00280010, dataelem.US, us(s.rows)},
		{0x00280011, dataelem.US, us(s.cols)},
		{0x00280030, dataelem.DS, f(s.pixel) + `\` + f(s.pixel)},
		{0x00280100, dataelem.US, us(16)},
		{0x00280101, dataelem.US, us(16)},
		{0x00280102, dataelem.US, us(15)},
		{0x00280103, dataelem.US, us(0)},
	}
	if s.modality == "CT" {
		elems = append(elems, struct {
			t  uint32
			vr dataelem.VR
			v  any
		}{0x00281052, dataelem.DS, f(s.ctIntercept)}, struct {
			t  uint32
			vr dataelem.VR
			v  any
		}{0x00281053, dataelem.DS, "1"})
	}
	for _, e := range elems {
		v := e.v
		if str, ok := v.(string); ok {
			if len(str)%2 == 1 {
				pad := " "
				if e.vr == dataelem.UI {
					pad = "\x00"
				}
				str += pad
			}
			v = []byte(str)
		}
		if err := ds.Add(dataelem.NewDataElement(tag.Tag(e.t), e.vr, v)); err != nil {
			t.Fatal(err)
		}
	}
	if px != nil {
		if err := ds.Add(dataelem.NewDataElement(tag.New(0x7FE0, 0x0010), dataelem.OW, px)); err != nil {
			t.Fatal(err)
		}
	}
	return ds
}

// setText replaces or adds a text element of ds.
func setText(t testing.TB, ds *dataset.Dataset, at tag.Tag, vr dataelem.VR, value string) {
	t.Helper()
	ds.Remove(at)
	if len(value)%2 == 1 {
		value += " "
	}
	if err := ds.Add(dataelem.NewDataElement(at, vr, []byte(value))); err != nil {
		t.Fatal(err)
	}
}

// pointError is the largest distance, over points around the head, between
// where two maps from the series to the template send them.
func pointError(a, b Affine) float64 {
	var worst float64
	for _, x := range []float64{-60, 0, 60} {
		for _, y := range []float64{-80, 0, 80} {
			for _, z := range []float64{-80, 0, 80} {
				p, q := a.Apply([3]float64{x, y, z}), b.Apply([3]float64{x, y, z})
				d := math.Sqrt((p[0]-q[0])*(p[0]-q[0]) + (p[1]-q[1])*(p[1]-q[1]) + (p[2]-q[2])*(p[2]-q[2]))
				worst = math.Max(worst, d)
			}
		}
	}
	return worst
}

// storedOf reads pixel (i, j) of a data set's native 16-bit pixels.
func storedOf(t testing.TB, ds *dataset.Dataset, cols, i, j int) int {
	t.Helper()
	px, err := ds.DecodedPixelData()
	if err != nil {
		t.Fatal(err)
	}
	return int(binary.LittleEndian.Uint16(px[2*(j*cols+i):]))
}

// hasWord reports whether s holds w.
func hasWord(s, w string) bool { return strings.Contains(s, w) }
