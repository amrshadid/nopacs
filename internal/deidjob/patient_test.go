// SPDX-License-Identifier: Apache-2.0

package deidjob

import (
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// longitudinalProfile shifts dates by patient (nopacs/longitudinal:1), so
// de-identifying a file needs its patient, which the profile keeps out of
// the archived file: Patient ID is emptied (PS3.15 Table E.1-1, Z).
func longitudinalProfile() *v1.ProfileDocument {
	return &v1.ProfileDocument{Bases: []string{"nopacs/longitudinal:1"}}
}

// withPatientID rewrites a file with its Patient ID set to id.
func withPatientID(t *testing.T, b []byte, id string) []byte {
	t.Helper()
	return rewrite(t, b, func(ds *dataset.Dataset) {
		if err := ds.SetTextValue(tag.New(0x0010, 0x0020), dataelem.LO, id); err != nil {
			t.Fatal(err)
		}
	})
}

// TestCheckAcceptsOnlyTheArchivesPatientLabel guards the check over files
// whose Patient ID the version empties (PS3.15 Table E.1-1, Z) and which
// reception gave the archive's patient label instead: a file holding
// exactly its patient's label passes, while one holding another label,
// or the Patient ID it was received with, is a finding (kept_value).
func TestCheckAcceptsOnlyTheArchivesPatientLabel(t *testing.T) {
	f := newFixture(t)
	ref := f.storeVersion("research", basicProfile())
	deid := func(name, id string) []byte {
		return withPatientID(t, deidentify(t, corpus(t, name), basicProfile(), ref), id)
	}
	own := deid("ct5n-2062.dcm", "pat-01")
	other := deid("ct5n-2392.dcm", "pat-02")
	original := deid("ct5n-2693.dcm", "98890234")
	f.archive("stu-1", seriesFiles{label: "ct", files: [][]byte{own, other, original}, profile: ref})
	s := f.start(f.config())
	j := f.createDeid(tenant.DeidCheck, tenant.ProfileRef{}, "stu-1")
	s.Poke("lab")
	j = f.waitJob(s, j.ID, 30*time.Second, ended)
	got := f.failures(j.ID)
	_, _, ownSOP := uidsOf(t, own)
	_, _, otherSOP := uidsOf(t, other)
	_, _, originalSOP := uidsOf(t, original)
	if _, refused := got[ownSOP]; refused || j.Counts.InstancesSent != 1 {
		t.Errorf("the file holding its patient's label was refused: %+v, failures %+v, tallies %v", j.Counts, got, f.tallies(j.ID))
	}
	if got[otherSOP].Detail != "kept_value" || got[originalSOP].Detail != "kept_value" {
		t.Errorf("another label or the original Patient ID passed: failures %+v, tallies %v", got, f.tallies(j.ID))
	}
	if n := f.tallies(j.ID)["check|kept_value|00100020"]; n != 2 {
		t.Errorf("kept_value at Patient ID counted %d times, want 2: %v", n, f.tallies(j.ID))
	}
}

// TestCheckAcceptsTheLabelWhereTheVersionRemovesPatientID guards the
// same rule for a version that removes Patient ID (PS3.15 action X): the
// patient label reception writes there is no removed_element finding.
func TestCheckAcceptsTheLabelWhereTheVersionRemovesPatientID(t *testing.T) {
	f := newFixture(t)
	doc := withRules(&v1.ProfileRule{Name: "no-id", Selector: kw("PatientID"),
		Action: &v1.ProfileAction{Kind: &v1.ProfileAction_Remove{Remove: &v1.RemoveAction{}}}})
	ref := f.storeVersion("research", doc)
	file := withPatientID(t, deidentify(t, corpus(t, "MR_small.dcm"), doc, ref), "pat-01")
	f.archive("stu-1", seriesFiles{label: "mr", files: [][]byte{file}, profile: ref})
	s := f.start(f.config())
	j := f.createDeid(tenant.DeidCheck, tenant.ProfileRef{}, "stu-1")
	s.Poke("lab")
	j = f.waitJob(s, j.ID, 30*time.Second, ended)
	if j.State != tenant.JobDone || j.Counts.InstancesSent != 1 || j.Counts.InstancesRefused != 0 {
		t.Errorf("the label in a removed Patient ID was refused: %s %+v, failures %+v, tallies %v",
			j.State, j.Counts, f.failures(j.ID), f.tallies(j.ID))
	}
}

// TestJobsJudgeADateShiftingArchive guards both modes of a deid job over
// files a date-shifting version archived, whose Patient ID it emptied: the
// job identifies each file's patient by the archive's patient label, so a
// check passes them (no engine refusal) and a dry run of the very version
// that archived them says each would archive (no no_patient hold).
func TestJobsJudgeADateShiftingArchive(t *testing.T) {
	f := newFixture(t)
	ref := f.storeVersion("long", longitudinalProfile())
	archived := deidentify(t, corpus(t, "ct5n-2062.dcm"), longitudinalProfile(), ref)
	f.archive("stu-1", seriesFiles{label: "ct", files: [][]byte{archived}, profile: ref})
	s := f.start(f.config())
	for _, c := range []struct {
		mode tenant.DeidMode
		ref  tenant.ProfileRef
	}{{tenant.DeidCheck, tenant.ProfileRef{}}, {tenant.DeidDryRun, ref}} {
		j := f.createDeid(c.mode, c.ref, "stu-1")
		s.Poke("lab")
		j = f.waitJob(s, j.ID, 30*time.Second, ended)
		if j.State != tenant.JobDone || j.Counts.InstancesSent != 1 || j.Counts.InstancesRefused != 0 {
			t.Errorf("a %v job over a date-shifting archive ended %s with %+v, failures %+v, tallies %v",
				c.mode, j.State, j.Counts, f.failures(j.ID), f.tallies(j.ID))
		}
	}
}
