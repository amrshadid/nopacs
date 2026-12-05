// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// TestTrialJudgesATemplateRuleByTheTenantsTemplates guards a trial of a
// profile whose pixel rule fills by template, over a public ultrasound whose
// header names its device: while the tenant holds no template for the device
// the image is held, as a reception holds it (deid_failed, no pixel
// template); once the tenant has one, the same trial passes it, as a
// reception archives it, cleaned by the template. The trial reads the
// tenant's templates and stores nothing.
func TestTrialJudgesATemplateRuleByTheTenantsTemplates(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	file := corpusFile(t, testkit.PixelTemplateImage)
	doc := unsaved(testkit.PixelTemplateProfile())
	try := func() *v1.TrialResult {
		t.Helper()
		return mustCall[*v1.TryProfileResponse](t, "try", tryFiles(doc, file)(f.as(f.lab1Operator))).GetResults()[0]
	}
	if r := try(); r.GetVerdict() != v1.TrialVerdict_TRIAL_VERDICT_HELD || r.GetReason() != "deid_failed" || r.GetCause() != "no_pixel_template" {
		t.Fatalf("an image with no template for its device: %v, want held, deid_failed, no_pixel_template", r)
	}
	tpl := testkit.SonoSitePixelTemplate()
	pt := &v1.PixelTemplate{Manufacturer: tpl.Manufacturer, Model: tpl.Model, Rows: tpl.Rows, Columns: tpl.Columns}
	for _, r := range tpl.Rectangles {
		pt.Rectangles = append(pt.Rectangles, &v1.PixelRectangle{X: r.X, Y: r.Y, Width: r.Width, Height: r.Height, FromRight: r.FromRight, FromBottom: r.FromBottom})
	}
	mustCall[*v1.CreatePixelTemplatesResponse](t, "add", addTemplates(pt)(f.as(f.lab1Admin)))
	r := try()
	if r.GetVerdict() != v1.TrialVerdict_TRIAL_VERDICT_PASSED {
		t.Fatalf("an image the tenant's template covers: %v, want passed, as a reception archives it", r)
	}
	if m := r.GetPixels().GetTemplate(); m.GetManufacturer() != tpl.Manufacturer || m.GetModel() != tpl.Model || len(m.GetRectangles()) != 2 ||
		r.GetPixels().GetRows() != 240 || r.GetPixels().GetColumns() != 320 {
		t.Errorf("the template matched %v at %dx%d, want the tenant's at 240x320", m, r.GetPixels().GetRows(), r.GetPixels().GetColumns())
	}
}

// TestTrialTriesCandidateTemplates guards TryProfile's pixel_templates:
// the candidates are used in place of the tenant's, so an image no stored
// template covers passes under a candidate for its device, and the answer
// names the candidate that matched (the one of the image's SOP class
// before the one for any class, the device compared with case folded) and
// the frame's size; a candidate of another size leaves the image held
// (no_pixel_template), as a reception would, and the answer still says the
// frame's size, so a person sees which size a template is needed for; a
// candidate CreatePixelTemplates
// would refuse is refused by its position; nothing is stored.
func TestTrialTriesCandidateTemplates(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	file := corpusFile(t, testkit.PixelTemplateImage)
	doc := unsaved(testkit.PixelTemplateProfile())
	try := func(candidates ...*v1.TrialPixelTemplate) outcome {
		return call(f.as(f.lab1Operator).profiles.TryProfile, &v1.TryProfileRequest{Tenant: "lab1", Profile: doc,
			Files: []*v1.TrialFile{{Name: "us.dcm", Content: file}}, PixelTemplates: candidates})
	}
	candidate := func(manufacturer string, rows, columns int32, sopClass string, rects ...*v1.PixelRectangle) *v1.TrialPixelTemplate {
		return &v1.TrialPixelTemplate{Manufacturer: manufacturer, Model: "turbo", Rows: rows, Columns: columns, SopClass: sopClass, Rectangles: rects}
	}
	band := &v1.PixelRectangle{X: 0, Y: 0, Width: 320, Height: 20}
	corner := &v1.PixelRectangle{X: 1, Y: 1, Width: 5, Height: 5}
	sop := "1.2.840.10008.5.1.4.1.1.3.1" // Ultrasound Multi-frame Image Storage, the file's class
	o := try(candidate("SONOSITE, inc.", 240, 320, "", band), candidate("SonoSite, Inc.", 240, 320, sop, corner))
	r := mustCall[*v1.TryProfileResponse](t, "candidates", o).GetResults()[0]
	m := r.GetPixels().GetTemplate()
	if r.GetVerdict() != v1.TrialVerdict_TRIAL_VERDICT_PASSED || m.GetSopClass() != sop || m.GetManufacturer() != "SonoSite, Inc." ||
		len(r.GetPixels().GetRegions()) != 1 || r.GetPixels().GetRows() != 240 || r.GetPixels().GetColumns() != 320 {
		t.Fatalf("under candidates: %v, want passed by the SOP class's own candidate at 240x320", r)
	}
	r = mustCall[*v1.TryProfileResponse](t, "another size", try(candidate("sonosite, inc.", 480, 640, "", band))).GetResults()[0]
	if r.GetVerdict() != v1.TrialVerdict_TRIAL_VERDICT_HELD || r.GetCause() != "no_pixel_template" || r.GetPixels().GetTemplate() != nil ||
		r.GetPixels().GetRows() != 240 || r.GetPixels().GetColumns() != 320 {
		t.Errorf("a candidate of another size: %v, want held, no pixel template, with the frame's 240x320", r)
	}
	if o := try(candidate("sonosite, inc.", 240, 320, "", band), candidate("", 240, 320, "", band)); o.code() != connect.CodeInvalidArgument ||
		!strings.Contains(o.message(), "template 2") {
		t.Errorf("a candidate without a manufacturer: %v %q", o.code(), o.message())
	}
	list := mustCall[*v1.ListPixelTemplatesResponse](t, "list", call(f.as(f.lab1Operator).deid.ListPixelTemplates, &v1.ListPixelTemplatesRequest{Tenant: "lab1"}))
	if len(list.GetTemplates()) != 0 {
		t.Errorf("a trial stored %v", list.GetTemplates())
	}
}
