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

	"github.com/amrshadid/go-dicom/dataset"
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
