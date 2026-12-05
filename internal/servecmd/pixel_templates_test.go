// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/correct"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/forward"
	"github.com/amrshadid/nopacs/internal/settingvalue"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// templateRig is a work rig whose tenant stores a profile version with a
// pixel rule that fills by template, and the public ultrasound it fills.
type templateRig struct {
	*workRig
	ref  tenant.ProfileRef
	file []byte
}

// newTemplateRig stores the profile and reads the ultrasound.
func newTemplateRig(t *testing.T) *templateRig {
	t.Helper()
	r := &templateRig{workRig: newWorkRig(t)}
	v, err := profile.New("dest", 1, testkit.PixelTemplateProfile(), profile.Shipped())
	if err != nil {
		t.Fatal(err)
	}
	got, _, err := r.db.(tenant.Deidentification).CreateProfileVersion(r.ctx, tenant.NewProfileVersion{Name: "dest", Source: v.Source(),
		Expanded: v.ExpandedText(), Checksum: v.Checksum(), Note: "a test's"}, time.Now().Add(-time.Hour), r.audit(), nil)
	if err != nil {
		t.Fatal(err)
	}
	r.ref = got.Ref()
	if r.file, err = os.ReadFile(filepath.Join(workCorpus, testkit.PixelTemplateImage)); err != nil {
		t.Fatal(err)
	}
	return r
}

// addTemplate gives the tenant the template for the ultrasound.
func (r *templateRig) addTemplate() {
	r.t.Helper()
	if err := r.db.(tenant.PixelTemplates).CreatePixelTemplates(r.ctx, []tenant.PixelTemplate{testkit.SonoSitePixelTemplate()}, r.audit(), nil); err != nil {
		r.t.Fatal(err)
	}
}

// TestForwardCopyJudgesATemplateRuleByTheTenantsTemplates guards the copies
// a forward rule sends, made as the server builds them (destinationCopies):
// an ultrasound whose destination profile fills by template is refused with
// the cause a reception holds it with while the tenant has no template for
// its device, and once it has one the copy is the image cleaned by the
// template, as a reception archives it.
func TestForwardCopyJudgesATemplateRuleByTheTenantsTemplates(t *testing.T) {
	r := newTemplateRig(t)
	copier := destinationCopies(settingvalue.Reader{Master: testkit.Installation{}}, nil)("lab", r.db)
	c, ok := copier.(*forward.Copies)
	if !ok {
		t.Fatalf("the copier is %T", copier)
	}
	keys := engine.Keys{UID: bytes.Repeat([]byte{1}, engine.MinKeyLength), Date: bytes.Repeat([]byte{2}, engine.MinKeyLength),
		Hash: bytes.Repeat([]byte{3}, engine.MinKeyLength)}
	c.Keys = func(context.Context) (engine.Keys, error) { return keys, nil }
	out, cause, err := c.Copy(r.ctx, r.ref, r.file, label.Path{})
	if err != nil || out != nil || cause != string(tenant.QuarantineDeidFailed)+"/no_pixel_template" {
		t.Fatalf("a copy with no template: %d bytes, cause %q, %v; want it refused, deid_failed/no_pixel_template", len(out), cause, err)
	}
	r.addTemplate()
	out, cause, err = c.Copy(r.ctx, r.ref, r.file, label.Path{})
	if err != nil || cause != "" || !testkit.FilledByTemplate(t, r.file, out) {
		t.Fatalf("a copy with the tenant's template: cause %q, %v, cleaned by the template %v", cause, err, out != nil && testkit.FilledByTemplate(t, r.file, out))
	}
}

// TestEditJudgeJudgesATemplateRuleByTheTenantsTemplates guards the judge of
// a tenant's edits, made as the server builds it (editJudge): an edited
// ultrasound that its profile fills by template is refused as one the
// profile holds while the tenant has no template for its device, and passes
// once it has one, as a reception would archive it.
func TestEditJudgeJudgesATemplateRuleByTheTenantsTemplates(t *testing.T) {
	r := newTemplateRig(t)
	src, ok := r.db.(settingvalue.Source)
	if !ok {
		t.Fatal("the store keeps no settings")
	}
	j, err := editJudge(r.ctx, settingvalue.Reader{Master: testkit.Installation{}}, src, r.db, nil)
	if err != nil {
		t.Fatal(err)
	}
	f := correct.EditedFile{Target: tenant.EditTarget{Profile: r.ref}, File: r.file}
	if err := j.JudgeEdit(r.ctx, f); fault.KindOf(err) != fault.Precondition {
		t.Fatalf("an edited image with no template for its device was judged %v, want it refused", err)
	}
	r.addTemplate()
	if err := j.JudgeEdit(r.ctx, f); err != nil {
		t.Fatalf("an edited image a template cleans was refused: %v", err)
	}
}
