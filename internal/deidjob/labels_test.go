// SPDX-License-Identifier: Apache-2.0

package deidjob

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/tag"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// labelsProfile is the basic profile writing the patient label into
// Clinical Trial Subject ID (PS3.3 C.7.1.3) and the study's visit into
// Clinical Trial Time Point ID (C.7.2.3).
func labelsProfile() *v1.ProfileDocument {
	set := func(tmpl string) *v1.ProfileAction {
		return &v1.ProfileAction{Kind: &v1.ProfileAction_Set{Set: &v1.SetAction{Value: &v1.SetAction_Template{Template: tmpl}}}}
	}
	return withRules(kwRule("subject", "ClinicalTrialSubjectID", set("{label:patient}")),
		kwRule("visit", "ClinicalTrialTimePointID", set("ses-{@visit:2}")))
}

// trialElement reads a top-level text element of a file, its padding
// removed.
func trialElement(t *testing.T, b []byte, at tag.Tag) string {
	t.Helper()
	h, err := header.ReadWithin(bytes.NewReader(b), int64(len(b)), header.MaxHeader)
	if err != nil {
		t.Fatal(err)
	}
	ds, _, _, err := h.Dataset(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	e, ok := ds.Get(at)
	if !ok {
		return ""
	}
	v, _ := e.Bytes()
	return strings.TrimRight(string(v), "\x00 ")
}

// TestRerunAfterARelabelWritesTheCatalogsLabels guards a re-run over files
// whose profile writes the archive's labels: the files were archived under
// the patient label pat-old and their patient is now pat-01 in the catalog
// (as after a relabel); the re-run of the very version that made them
// reads the labels and the visit number from the catalog, never makes
// them, and gives each file a new revision holding pat-01 and the study's
// visit number. Before it, a check of the files by the version that made
// them passes each: its engine is given the catalog's labels too, so a
// rule that writes one judges the file as any other.
func TestRerunAfterARelabelWritesTheCatalogsLabels(t *testing.T) {
	f := newFixture(t)
	ref := f.storeVersion("research", labelsProfile())
	old := &engine.Labels{Patient: "pat-old", Study: "stu-1", Series: "ct", Visit: 1}
	var files [][]byte
	for _, n := range []string{"ct5n-2062.dcm", "ct5n-2392.dcm"} {
		files = append(files, deidentifyAt(t, corpus(t, n), labelsProfile(), ref, engine.Reception{Labels: old}))
	}
	if got := trialElement(t, files[0], tag.New(0x0012, 0x0040)); got != "pat-old" {
		t.Fatalf("the archived file's subject is %q", got)
	}
	f.archive("stu-1", seriesFiles{label: "ct", files: files, profile: ref})
	study, err := f.p.CatalogStudy(f.ctx, "pat-01", "stu-1")
	if err != nil {
		t.Fatal(err)
	}
	labels, err := receiveArchivedLabels(f, label.Path{Patient: "pat-01", Study: "stu-1", Series: "ct"})
	if err != nil || labels.Visit != study.VisitNumber {
		t.Fatalf("the archived labels %+v (%v), the catalog's visit %d", labels, err, study.VisitNumber)
	}
	rev := &fakeReviser{}
	s := f.start(withReviser(f.config(), rev))
	c := f.createDeid(tenant.DeidCheck, tenant.ProfileRef{}, "stu-1")
	s.Poke("lab")
	c = f.waitJob(s, c.ID, 30*time.Second, ended)
	if c.State != tenant.JobDone || c.Counts.InstancesSent != 2 || c.Counts.InstancesRefused != 0 {
		t.Fatalf("the check ended %s with %+v, failures %+v, tallies %v", c.State, c.Counts, f.failures(c.ID), f.tallies(c.ID))
	}
	j := f.createDeid(tenant.DeidRerun, ref, "stu-1")
	s.Poke("lab")
	j = f.waitJob(s, j.ID, 30*time.Second, ended)
	if j.State != tenant.JobDone || j.Counts.InstancesRefused != 0 {
		t.Fatalf("the re-run ended %s with %+v (failures %+v)", j.State, j.Counts, f.failures(j.ID))
	}
	if len(rev.got) != 2 {
		t.Fatalf("%d revisions, want the two files (tallies %v)", len(rev.got), f.tallies(j.ID))
	}
	if study.VisitNumber < 1 {
		t.Fatalf("the catalog gave the study visit number %d", study.VisitNumber)
	}
	point := fmt.Sprintf("ses-%02d", study.VisitNumber)
	for _, r := range rev.got {
		if got := trialElement(t, r.File, tag.New(0x0012, 0x0040)); got != "pat-01" {
			t.Errorf("a new revision's subject is %q, want the catalog's pat-01", got)
		}
		if got := trialElement(t, r.File, tag.New(0x0012, 0x0050)); got != point {
			t.Errorf("a new revision's time point is %q, want %q", got, point)
		}
		if r.Profile != ref || bytes.Contains(r.File, []byte("pat-old")) {
			t.Errorf("a revision under %s still holding the old label %v", r.Profile, bytes.Contains(r.File, []byte("pat-old")))
		}
	}
	if n := f.tallies(j.ID)["rerun|element|00120040|set"]; n != 2 {
		t.Errorf("tally of the subject's change %d, want 2 (all %v)", n, f.tallies(j.ID))
	}
}

// receiveArchivedLabels reads the labels a job gives a file of the series
// at p, as a unit reads them.
func receiveArchivedLabels(f *fixture, p label.Path) (*engine.Labels, error) {
	j := &judge{p: f.p, series: p}
	return j.archivedLabels(f.ctx)
}
