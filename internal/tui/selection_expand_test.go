// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"slices"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// expandSetup is the catalog of tenant t000 with a second study under the
// first patient, a second tenant to transfer into, and a sender to send to.
func expandSetup(f *fakeserver.Server) {
	basketSetup(f)
	f.AddStudy("t000", &v1.Study{PatientLabel: "pat-a", Label: "stu-2", StudyDate: "20240201", SeriesCount: 1, InstanceCount: 3, SizeBytes: 30, ArchiveTime: timestamp(-4)})
	f.AddSeries("t000", &v1.Series{PatientLabel: "pat-a", StudyLabel: "stu-2", Label: "ser-3", Modality: "MR", InstanceCount: 3, SizeBytes: 30, ArchiveTime: timestamp(-4)})
	f.CreateSender("t000", &v1.Sender{Name: "pacs2", Type: &v1.Sender_Dimse{Dimse: &v1.DimseSender{Host: "h", Port: 104, CalledAeTitle: "P2", CallingAeTitle: "N"}}})
}

// TestExpandSelectionWritesWhatRemains guards the references a selection that
// leaves parts out is written as: a patient with a study left out is its other
// studies, a study with a series left out is its other series, a branch no
// exclusion touches is kept as marked, and a selection that leaves out
// everything is empty, never the whole of the branch.
func TestExpandSelectionWritesWhatRemains(t *testing.T) {
	r := newRig(t, 120, 40, expandSetup)
	refs := func(entries []selEntry) []string {
		var out []string
		for _, e := range entries {
			out = append(out, e.ref)
		}
		slices.Sort(out)
		return out
	}
	for name, tc := range map[string]struct {
		in   []selEntry
		want []string
	}{
		"a study left out of a patient": {[]selEntry{{ref: "pat-a"}, {ref: "pat-a/stu-2", excluded: true}}, []string{"pat-a/stu-1"}},
		"a series left out of a patient": {[]selEntry{{ref: "pat-a"}, {ref: "pat-a/stu-1/ser-1", excluded: true}},
			[]string{"pat-a/stu-1/ser-2", "pat-a/stu-2"}},
		"an untouched branch is kept": {[]selEntry{{ref: "pat-b"}, {ref: "pat-a"}, {ref: "pat-a/stu-2", excluded: true}}, []string{"pat-a/stu-1", "pat-b"}},
		"everything left out":         {[]selEntry{{ref: "pat-a/stu-2"}, {ref: "pat-a/stu-2/ser-3", excluded: true}}, []string{}},
	} {
		got, err := expandSelection(t.Context(), r.m.c.client, "t000", tc.in)
		if err != nil || !slices.Equal(refs(got), tc.want) {
			t.Errorf("%s: expanded to %v, %v; want %v", name, refs(got), err, tc.want)
		}
	}
	got, err := expandSelection(t.Context(), r.m.c.client, "t000", []selEntry{{ref: "pat-a"}, {ref: "pat-a/stu-1/ser-1", excluded: true}})
	if err != nil || got[0].instances != 1 || !got[0].known {
		t.Errorf("a series kept by the expansion lost its counts: %v, %v", got, err)
	}
}

// leaveStudyOut marks the first patient and leaves its second study out, from
// the catalog, and returns to the tenant.
func leaveStudyOut(r *rig) {
	r.key("enter", "enter", "c", "space", "enter")
	r.expect("Studies of pat-a", "20240201")
	r.key("down", "space")
	r.expect("is left out of pat-a")
}

// TestSelectionSendAndTransferTakeWhatRemains guards that a selection with a
// study left out is no longer refused by send and transfer: the send's jobs and
// the transfer name the studies that remain, and the selection says them.
func TestSelectionSendAndTransferTakeWhatRemains(t *testing.T) {
	r := newRig(t, 120, 40, expandSetup)
	leaveStudyOut(r)
	r.key("V", "S")
	r.expect("Send the selection of t000", "References 1", "pat-a/stu-1")
	r.choose("Sender", "pacs2")
	r.submit()
	var req v1.CreateJobRequest
	lastRequest(t, r, "CreateJob", &req)
	if s := req.GetSend(); s.GetPatientLabel() != "pat-a" || s.GetStudyLabel() != "stu-1" || s.GetSeriesLabel() != "" {
		t.Errorf("the send named %v, want pat-a/stu-1 alone", s)
	}
	if got := r.m.c.marked.marked("t000"); !slices.Equal(got, []string{"pat-a/stu-1"}) || len(r.m.c.marked.excludedRefs("t000")) != 0 {
		t.Errorf("the selection after is %v, left out %v", got, r.m.c.marked.excludedRefs("t000"))
	}

	r = newRig(t, 120, 40, expandSetup)
	leaveStudyOut(r)
	r.key("V", "T")
	r.expect("Transfer the selection of t000")
	r.choose("To tenant", "t001")
	r.put("Reason", "split")
	r.submit()
	r.expect("Transfers  pat-a/stu-1 as a copy to t001")
	r.refuse("pat-a/stu-2")
}

// TestSelectionSendRefusesAnInstanceLeftOut guards the one exclusion a send
// still cannot say: an instance left out of a series would need a job per
// instance, so the selection is refused with what to do.
func TestSelectionSendRefusesAnInstanceLeftOut(t *testing.T) {
	r := newRig(t, 120, 40, expandSetup)
	r.m.c.marked.mark("t000", "pat-a/stu-1/ser-1", refInfo{})
	r.m.c.marked.entries = append(r.m.c.marked.entries, selEntry{ref: "pat-a/stu-1/ser-1/1.2.3.1", excluded: true})
	r.exec(newSelectionSend(r.m.c, "t000"))
	r.expect("leaves an instance out of a series, which a send cannot say")
	if r.calls("CreateJob") != 0 {
		t.Fatal("a job was made")
	}
}
