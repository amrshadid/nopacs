package api_test

import (
	"testing"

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
	mustCall[*v1.AddPixelTemplatesResponse](t, "add", addTemplates(pt)(f.as(f.lab1Admin)))
	if r := try(); r.GetVerdict() != v1.TrialVerdict_TRIAL_VERDICT_PASSED {
		t.Fatalf("an image the tenant's template covers: %v, want passed, as a reception archives it", r)
	}
}
