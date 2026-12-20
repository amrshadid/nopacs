// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"context"
	"testing"

	"github.com/amrshadid/go-dicom/dataset"
)

// benchSpec is a typical 3D head MR: 256 by 256 pixels of 1 mm, 180 slices
// 1.3 mm apart, the synthetic head turned and scaled in it.
func benchSpec() seriesSpec {
	return seriesSpec{
		modality: "MR", rows: 256, cols: 256, slices: 180, pixel: 1, spacing: 1.3,
		origin: [3]float64{-127.5, -127.5, -116},
		place:  placement{shift: [3]float64{3, -5, 2}, rotate: [3]float64{8, 3, -4}, scale: [3]float64{1.04, 1, 1.02}},
	}
}

// BenchmarkDecide measures the whole plan of a 256×256×180 series:
// assembly, the fit, the mask carried to every frame, the gate.
func BenchmarkDecide(b *testing.B) {
	series := buildSeries(b, benchSpec())
	tpl := phantomTemplate()
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		plan, err := Decide(context.Background(), series, Options{Template: tpl})
		if err != nil || plan.Outcome != Defaced {
			b.Fatalf("%v %v", plan, err)
		}
	}
}

// BenchmarkRegister measures the fit alone of a 256×256×180 series,
// averaged to 2 mm.
func BenchmarkRegister(b *testing.B) {
	series := buildSeries(b, benchSpec())
	tpl := phantomTemplate()
	h, err := assemble(context.Background(), series)
	if err != nil {
		b.Fatal(err)
	}
	head, _ := outline("MR", h.working)
	cf, _ := anchorOf(h.working, head)
	ct, _ := anchorOf(tpl.intensity, tpl.headOutline())
	lo, hi := percentiles(h.working, 0.005, 0.995)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if _, err := register(context.Background(), h.working, head, tpl, cf, ct, lo, hi, func(Affine) bool { return true }); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkApply measures filling the planned face of a 256×256×180 series
// through go-dicom's redaction.
func BenchmarkApply(b *testing.B) {
	series := buildSeries(b, benchSpec())
	plan, err := Decide(context.Background(), series, Options{Template: phantomTemplate()})
	if err != nil || plan.Outcome != Defaced {
		b.Fatalf("%v %v", plan, err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	var out []*dataset.Dataset
	for range b.N {
		if out, err = Apply(series, plan); err != nil {
			b.Fatal(err)
		}
	}
	_ = out
}
