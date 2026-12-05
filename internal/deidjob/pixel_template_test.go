// SPDX-License-Identifier: Apache-2.0

package deidjob

import (
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// addUltrasoundTemplate gives the tenant the template for the public
// ultrasound the pixel template tests archive.
func (f *fixture) addUltrasoundTemplate() {
	f.t.Helper()
	st, ok := f.p.(tenant.PixelTemplates)
	if !ok {
		f.t.Fatal("the store keeps no pixel templates")
	}
	if err := st.CreatePixelTemplates(f.ctx, []tenant.PixelTemplate{testkit.SonoSitePixelTemplate()}, f.audit(), nil); err != nil {
		f.t.Fatal(err)
	}
}

// TestDryRunJudgesATemplateRuleByTheTenantsTemplates guards a job's verdict
// on an image a pixel rule fills by template, over an ultrasound archived as
// received: with the tenant holding no template for its device the file is
// reported as one a reception would hold (deid_failed, no pixel template);
// once the tenant has a template for it, the same job passes it, as a
// reception does. A profile re-run judges through the same engines, but
// refuses any version that has pixel rules before it reads a template, which
// a rewrite of the header cannot apply.
func TestDryRunJudgesATemplateRuleByTheTenantsTemplates(t *testing.T) {
	f := newFixture(t)
	ref := f.storeVersion("research", testkit.PixelTemplateProfile())
	b := corpus(t, testkit.PixelTemplateImage)
	_, _, sop := uidsOf(t, b)
	f.archive("stu-us", seriesFiles{label: "us", files: [][]byte{b}})
	s := f.start(f.config())

	j := f.createDeid(tenant.DeidDryRun, ref, "stu-us")
	s.Poke("lab")
	j = f.waitJob(s, j.ID, 30*time.Second, ended)
	if j.State != tenant.JobPartial || j.Counts.InstancesSent != 0 || j.Counts.InstancesRefused != 1 {
		t.Fatalf("the dry run without a template ended %s with %+v, want partial: the image held", j.State, j.Counts)
	}
	got := f.failures(j.ID)[sop]
	if got.Code != tenant.FailureWouldHold || got.Detail != "deid_failed/no_pixel_template" {
		t.Fatalf("the image without a template is %+v, want would_hold deid_failed/no_pixel_template", got)
	}

	f.addUltrasoundTemplate()
	j = f.createDeid(tenant.DeidDryRun, ref, "stu-us")
	s.Poke("lab")
	j = f.waitJob(s, j.ID, 30*time.Second, ended)
	if j.State != tenant.JobDone || j.Counts.InstancesSent != 1 || j.Counts.InstancesRefused != 0 {
		t.Fatalf("the dry run with the tenant's template ended %s with %+v (failures %+v), want done: the image passed", j.State,
			j.Counts, f.failures(j.ID))
	}
}
