// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"math"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"
)

// TestEmbeddedTemplateReads guards the compiled-in template: it reads, its
// grid is the 2 mm grid the script writes, it carries the template's
// notice, its intensity is unknown beyond the published field of view (the
// tip of the nose, below the jaw), and no voxel of its mask is brain.
func TestEmbeddedTemplateReads(t *testing.T) {
	tpl, err := Embedded()
	if err != nil {
		t.Fatal(err)
	}
	if tpl.intensity.n != [3]int{97, 142, 138} {
		t.Fatalf("the template's grid is %v", tpl.intensity.n)
	}
	if !strings.Contains(TemplateNotice, "Louis Collins") || !strings.Contains(TemplateNotice, "Permission to use, copy, modify, and distribute") {
		t.Fatalf("the notice is not the template's: %q", TemplateNotice)
	}
	// LPS (0, -120, -20) is MNI (0, +120, -20): in front of the nose, beyond
	// the published y +96.
	for _, p := range [][3]float64{{0, -120, -20}, {0, 0, -120}} {
		if _, known := tpl.intensity.trilinear(tpl.intensity.toIndex.Apply(p)); known {
			t.Errorf("the template's intensity at %v is known; it lies beyond the published template", p)
		}
	}
	// The middle of the head, MNI (0, 0, 20), is brain and not face.
	mid := tpl.intensity.toIndex.Apply([3]float64{0, 0, 20})
	if b, _ := tpl.brain.trilinear(mid); b < 0.99 {
		t.Errorf("the middle of the head is %.2f brain", b)
	}
	var face, both int
	for at, f := range tpl.face.data {
		if f >= faceShare {
			face++
			if tpl.brain.data[at] >= brainShare {
				both++
			}
		}
	}
	if face == 0 || both != 0 {
		t.Errorf("the mask has %d voxels, %d of them brain", face, both)
	}
}

// TestTemplateFileRefusesDamage guards the reader of the template file: a
// file cut short, one with more than its layers, and one with another magic
// are refused, not read as a smaller template.
func TestTemplateFileRefusesDamage(t *testing.T) {
	zr, err := gzip.NewReader(bytes.NewReader(templateFile))
	if err != nil {
		t.Fatal(err)
	}
	var raw bytes.Buffer
	if _, err := raw.ReadFrom(zr); err != nil {
		t.Fatal(err)
	}
	pack := func(b []byte) []byte {
		var out bytes.Buffer
		w := gzip.NewWriter(&out)
		_, _ = w.Write(b)
		_ = w.Close()
		return out.Bytes()
	}
	good := raw.Bytes()
	if _, err := readTemplate(pack(good)); err != nil {
		t.Fatalf("the file as built is refused: %v", err)
	}
	other := append([]byte("NPFACE99"), good[8:]...)
	huge := append([]byte(nil), good...)
	binary.LittleEndian.PutUint32(huge[8:], 1<<20)
	for name, b := range map[string][]byte{
		"cut short":   good[:len(good)-10],
		"more":        append(append([]byte(nil), good...), 0),
		"other magic": other,
		"huge grid":   huge,
	} {
		if _, err := readTemplate(pack(b)); err == nil {
			t.Errorf("a template file %s is read", name)
		}
	}
}

// TestEmbeddedTemplateFindsItself guards the real template and its mask end
// to end: a series rendered from the template's own intensity, placed by a
// known map (a pitch of 10 degrees, a shift, a scale of 1.05), is fitted back
// to within 3 mm, defaced, and no masked voxel lies in the brain.
func TestEmbeddedTemplateFindsItself(t *testing.T) {
	t.Parallel()
	tpl, err := Embedded()
	if err != nil {
		t.Fatal(err)
	}
	s := seriesSpec{modality: "MR", rows: 128, cols: 120, slices: 110, pixel: 2, spacing: 2,
		origin: [3]float64{-119, -139, -95}}
	place := placement{shift: [3]float64{3, -4, 6}, rotate: [3]float64{10, 0, 3}, scale: [3]float64{1.05, 1.05, 1.05}}
	toTemplate, _ := place.affine().inverse()
	series := make([]*dataset.Dataset, s.slices)
	for k := range s.slices {
		px := make([]byte, 2*s.rows*s.cols)
		for j := range s.rows {
			for i := range s.cols {
				q := tpl.intensity.toIndex.Apply(toTemplate.Apply(s.stackPoint(i, j, k)))
				v, known := tpl.intensity.trilinear(q)
				if !known || math.IsNaN(v) {
					v = 0
				}
				binary.LittleEndian.PutUint16(px[2*(j*s.cols+i):], uint16(math.Round(1000*v)))
			}
		}
		series[k] = sliceDataset(t, s, k, px)
	}
	plan, err := Decide(context.Background(), series, Options{})
	if err != nil {
		t.Fatal(err)
	}
	e := pointError(plan.Transform, toTemplate)
	t.Logf("%s; error %.2f mm; %+v", plan, e, plan.Measures)
	if plan.Outcome != Defaced || plan.Template != TemplateName {
		t.Fatalf("the plan is %s", plan)
	}
	if e > 3 {
		t.Fatalf("the fit is off by %.2f mm; at most 3", e)
	}
	if plan.Measures.VoxelsInBrain != 0 || plan.Measures.VoxelsChanged == 0 {
		t.Fatalf("the measures are %+v", plan.Measures)
	}
}

// TestThickSlicesWidenTheEarsAndTheCTClearance guards what a stack of thick
// slices changes: the CT clearance grows with a slice's depth (a 5 mm CT
// needed 14.1 mm with the voxel's reach and is given 13.7 and its reach)
// and stays 12 mm up to 3 mm, where more left a face, and 9 mm in MR; the ears are filled beyond their box on thick slices only, where
// the rim of an ear just outside it was left as an outline. It also guards
// what is filled below the face: the back of the cheeks and the angle and
// lower border of the jaw, which a rendering of the profile shows.
func TestThickSlicesWidenTheEarsAndTheCTClearance(t *testing.T) {
	for _, c := range []struct {
		modality string
		spacing  float64
		want     float64
	}{{"CT", 0, 12}, {"CT", 0.6, 12}, {"CT", 1, 12}, {"CT", 3, 12}, {"CT", 4, 12.85}, {"CT", 5, 13.7}, {"MR", 5, 9}, {"MR", 1, 9}} {
		if got := brainClearance(c.modality, c.spacing); math.Abs(got-c.want) > 1e-9 {
			t.Errorf("the clearance of a %s of slices %g mm apart is %g mm; want %g", c.modality, c.spacing, got, c.want)
		}
	}
	tpl, err := Embedded()
	if err != nil {
		t.Fatal(err)
	}
	// LPS (-80, 20, -60) is MNI (+80, -20, -60): beside the right ear, 5 mm
	// below its box.
	rim := tpl.face.toIndex.Apply([3]float64{-80, 20, -60})
	if tpl.faceAt(rim, 0, false) {
		t.Errorf("below the ear's box is filled on thin slices")
	}
	if !tpl.faceAt(rim, 0, true) {
		t.Errorf("below the ear's box is not filled on thick slices")
	}
	// MNI (+50, +30, -60), over the masseter at the back of the cheek, and
	// (+40, +25, -95), the jaw's lower border toward its angle.
	for _, mni := range [][3]float64{{50, 30, -60}, {-50, 30, -60}, {40, 25, -95}, {-40, 25, -95}} {
		if !tpl.faceAt(tpl.face.toIndex.Apply([3]float64{-mni[0], -mni[1], mni[2]}), 0, false) {
			t.Errorf("MNI %v, the back of the cheek or the jaw, is not filled", mni)
		}
	}
	var thick, both int
	for at, f := range tpl.thickEars.data {
		if f >= faceShare {
			thick++
			if tpl.brain.data[at] >= brainShare {
				both++
			}
		}
	}
	if thick == 0 || both != 0 {
		t.Errorf("the ears for thick slices have %d voxels, %d of them brain", thick, both)
	}
}

// TestThickSlicesCloseTogetherAreThick guards a stack whose slices are
// thicker than the distance between them, as 5 mm CT slices reconstructed
// 2.5 mm apart: each still averages what lies 2.5 mm above and below its
// center, so it takes the clearance and the widened ears of 5 mm slices.
// A Slice Thickness thinner than the spacing, or beyond any head stack's,
// leaves the depth at the spacing.
func TestThickSlicesCloseTogetherAreThick(t *testing.T) {
	t.Parallel()
	thickness := tag.New(0x0018, 0x0050) // Slice Thickness, PS3.3 C.7.6.2.1.
	place := placement{rotate: [3]float64{4, -3, 0}, scale: [3]float64{0.9, 0.9, 0.88}}
	toTemplate, _ := place.affine().inverse()
	series := viewOfTemplateAt(t, "CT", toTemplate, [3]float64{-128, -128, -70}, [3]float64{128, 128, 100}, 2.5)
	masked := map[string]int64{}
	for _, c := range []struct {
		thickness string
		depth     float64
	}{{"5", 5}, {"1", 2.5}, {"50", 2.5}, {"", 2.5}} {
		for _, ds := range series {
			if c.thickness == "" {
				ds.Remove(thickness)
			} else {
				setText(t, ds, thickness, dataelem.DS, c.thickness)
			}
		}
		h, err := assemble(context.Background(), series)
		if err != nil {
			t.Fatal(err)
		}
		if math.Abs(h.depth-c.depth) > 1e-6 {
			t.Errorf("slices %q mm thick and 2.5 mm apart reach %g mm; want %g", c.thickness, h.depth, c.depth)
		}
		plan, err := Decide(context.Background(), series, Options{})
		if err != nil {
			t.Fatal(err)
		}
		if plan.Outcome != Defaced || plan.Measures.VoxelsInBrain != 0 {
			t.Fatalf("slices %q mm thick: %s, %d voxels in the brain", c.thickness, plan, plan.Measures.VoxelsInBrain)
		}
		masked[c.thickness] = plan.Measures.VoxelsMasked
	}
	if masked["5"] == masked[""] || masked["1"] != masked[""] || masked["50"] != masked[""] {
		t.Errorf("voxels masked by thickness: %v; want 5 mm to differ from none, and 1 and 50 mm alike to none", masked)
	}
}

// TestOneThickSliceOrAWrongHeaderDoesNotMoveTheFill guards the depth a
// stack's thickness gives: one slice that says 5 mm among slices of 1 mm
// leaves the stack at 1 mm, and an MR of 1 mm slices whose header says 6 mm
// keeps the distance from the brain that its spacing gives, since a
// thickness sets only the CT clearance and the ears, never the voxel's
// reach: a wider reach would leave the brow and the rims of the orbits.
func TestOneThickSliceOrAWrongHeaderDoesNotMoveTheFill(t *testing.T) {
	t.Parallel()
	thickness := tag.New(0x0018, 0x0050) // Slice Thickness, PS3.3 C.7.6.2.1.
	place := placement{rotate: [3]float64{4, -3, 0}, scale: [3]float64{0.9, 0.9, 0.88}}
	toTemplate, _ := place.affine().inverse()
	series := viewOfTemplateAt(t, "MR", toTemplate, [3]float64{-128, -128, -70}, [3]float64{128, 128, 100}, 1)
	set := func(first, rest string) {
		for k, ds := range series {
			v := rest
			if k == 0 {
				v = first
			}
			if v == "" {
				ds.Remove(thickness)
			} else {
				setText(t, ds, thickness, dataelem.DS, v)
			}
		}
	}
	set("5", "1")
	h, err := assemble(context.Background(), series)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(h.depth-1) > 1e-6 {
		t.Errorf("one slice of 5 mm among slices of 1 mm makes the stack %g mm deep; want 1", h.depth)
	}
	measures := map[string]Measures{}
	for _, header := range []string{"", "6"} {
		set(header, header)
		plan, err := Decide(context.Background(), series, Options{})
		if err != nil {
			t.Fatal(err)
		}
		if plan.Outcome != Defaced || plan.Measures.VoxelsInBrain != 0 {
			t.Fatalf("slices of 1 mm whose header says %q: %s, %d voxels in the brain", header, plan, plan.Measures.VoxelsInBrain)
		}
		measures[header] = plan.Measures
	}
	if got, want := measures["6"].SliceDepth, 6.0; math.Abs(got-want) > 1e-6 {
		t.Errorf("slices of 1 mm whose header says 6 mm are %g mm deep; want %g", got, want)
	}
	if got, want := measures["6"].Clearance, measures[""].Clearance; math.Abs(got-want) > 1e-9 || want < brainClearanceMR {
		t.Errorf("an MR of 1 mm slices whose header says 6 mm keeps %.2f mm from the brain; with no thickness %.2f", got, want)
	}
}
