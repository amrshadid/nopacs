// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// basketSetup is the catalog of tenant t000 with a second patient and a second
// tenant to transfer into, and holds served.
func basketSetup(f *fakeserver.Server) {
	catalogSetup(f)
	addTenants(f, 2)
	f.AddPatient("t000", &v1.Patient{Label: "pat-b", StudyCount: 1, InstanceCount: 1, SizeBytes: 100, ArchiveTime: timestamp(-5)})
	f.AddStudy("t000", &v1.Study{PatientLabel: "pat-b", Label: "stu-9", StudyDate: "20240301", SeriesCount: 1, InstanceCount: 1, SizeBytes: 100, ArchiveTime: timestamp(-5)})
	f.ServeHolds()
}

// markPatient marks the first patient row (newest first: pat-a) of the
// patients list the rig is on, and says so.
func markPatient(r *rig) {
	r.key("enter", "enter", "c")
	r.expect("Patients of t000")
	r.key("space")
	r.expect("marked (1 marked)")
}

// TestMarkedRowsGoAlongWithADownload guards the download from a series with a
// row marked elsewhere: the form offers the marked row, chosen, both targets
// run one after the other into the same folder, and the screen says it is two.
func TestMarkedRowsGoAlongWithADownload(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		dir := filepath.Join(t.TempDir(), "out")
		r := newRig(t, w, h, basketSetup)
		markPatient(r)
		r.key("enter", "enter")
		r.expect("Series of pat-a/stu-1", "ser-1")
		r.key("D")
		r.expect("Download pat-a/stu-1/ser-1", lblMarkedToo, "1 marked row more")
		r.focus("Directory")
		for range len("./nopacs-download") {
			r.key("backspace")
		}
		r.typeText(dir)
		r.pick(lblMarkedToo, "yes: 1 marked row more, downloaded in the same run, a file named twice fetched once")
		r.submit()
		r.expect("Download plan for t000", "Files")
		r.key("D")
		r.expect("and 1 more target", "done")
		// One listing covers both references: the files they share are named once.
		r.expect("2 files fetched, 0 already complete")
		if _, err := os.Stat(filepath.Join(dir, "pat-a", "stu-1", "ser-1", "1.2.3.1.dcm")); err != nil {
			t.Errorf("the first target was not written: %v", err)
		}
	})
}

// TestMarkedRowsGoAlongWithAHold guards the hold from a study: the marked
// patient is held too when chosen, one hold each with the one reason, and a
// refusal is not offered to a reader, who has no key for it.
func TestMarkedRowsGoAlongWithAHold(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, basketSetup)
		markPatient(r)
		r.key("enter")
		r.expect("Studies of pat-a", "stu-1")
		r.key("H")
		r.expect("Hold pat-a/stu-1", "1 marked row more", "$ nopacs hold place t000 pat-a/stu-1")
		r.submit()
		r.expect("say why the hold is placed")
		r.put("Reason", "audit in progress")
		r.pick(lblMarkedToo, "yes: 1 marked row more, one hold each")
		r.submit()
		r.expect("Hold: what it would cover", "Holds placed       2")
		// Two counts, one for each target, before anything is placed.
		if r.calls("PlaceHold") != 2 {
			t.Fatalf("%d PlaceHold calls before the summary was confirmed, want the 2 counts", r.calls("PlaceHold"))
		}
		r.key("s")
		r.expect("2 holds placed")
		if got := r.calls("PlaceHold"); got != 4 {
			t.Fatalf("%d PlaceHold calls, want 2 counts and 2 placings", got)
		}
		var req v1.PlaceHoldRequest
		lastRequest(t, r, "PlaceHold", &req)
		if req.GetTarget().GetPatientLabel() != "pat-a" || req.GetTarget().GetStudyLabel() != "" || req.GetReason() != "audit in progress" {
			t.Errorf("the marked patient was not held with the reason: %v", &req)
		}
	})
}

// TestMarkedRowsGoAlongWithATransfer guards the transfer from a study with a
// patient marked: one preview of both and one confirmation, then one transfer
// each; a source that is a series is refused before any call.
func TestMarkedRowsGoAlongWithATransfer(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, basketSetup)
		r.key("enter", "enter", "c")
		r.expect("Patients of t000", "pat-b")
		r.key("down", "space")
		r.expect("pat-b marked (1 marked)")
		r.key("up", "enter")
		r.expect("Studies of pat-a", "stu-1")
		r.key("T")
		r.expect("Transfer data out of t000", lblMarkedToo, "Source", "pat-a/stu-1")
		r.choose("To tenant", "t001")
		r.put("Reason", "moved to the study's tenant")
		r.pick(lblMarkedToo, "yes: 1 marked row more, one transfer each, patients and studies only")
		r.submit()
		r.expect("Transfer 2 targets to t001", "pat-a/stu-1", "pat-b", "Instances")
		if r.calls("CreateTransfer") != 2 {
			t.Fatalf("%d previews were asked for, want one for each target", r.calls("CreateTransfer"))
		}
		r.key("c")
		r.expect("Start the copies")
		r.pick("Start the copies", "yes")
		r.submit()
		r.expect("2 transfers started")
		if r.calls("CreateTransfer") != 4 {
			t.Errorf("%d calls in all, want 2 previews and 2 transfers", r.calls("CreateTransfer"))
		}
	})
}

// TestTransferOfMarkedRowsStopsAtARefusalAndSaysWhich guards the batch that is
// refused part way: the confirmation is closed (submitting it again would
// start the done transfer twice), a screen lists the transfer started, the
// target refused in the server's words and what was not tried, and the
// refused row stays marked.
func TestTransferOfMarkedRowsStopsAtARefusalAndSaysWhich(t *testing.T) {
	r := newRig(t, 120, 40, basketSetup)
	r.key("enter", "enter", "c", "space", "enter")
	r.expect("Studies of pat-a")
	r.key("T")
	r.choose("To tenant", "t001")
	r.put("Reason", "x")
	r.pick(lblMarkedToo, "yes: 1 marked row more, one transfer each, patients and studies only")
	r.submit()
	r.expect("Transfer 2 targets to t001")
	r.key("c")
	r.pick("Start the copies", "yes")
	r.submit()
	r.expect("Stopped part way: copy transfers to t001", "Done", "pat-a/stu-1", "Not done", "refused", "one runs at a time")
	if _, ok := r.m.top().(formScreen); ok {
		t.Fatal("the confirmation stays armed after a partial start")
	}
	for _, s := range r.m.stack {
		if _, ok := s.(formScreen); ok {
			t.Errorf("a form of the batch stays under the result: %q", s.title(r.m.c))
		}
	}
	if got := r.m.c.marked.marked("t000"); len(got) != 1 || got[0] != "pat-a" {
		t.Errorf("the refused row is not the one marked: %v", got)
	}
	// A series cannot be transferred: refused before any call.
	r.key("esc")
	r.expect("Studies of pat-a")
	r.key("T")
	r.choose("To tenant", "t001")
	r.put("Reason", "x")
	r.put("Source", "/ser-1")
	n := r.calls("CreateTransfer")
	r.submit()
	r.expect("is a series")
	if strings.Contains(r.screen(), "Transfer 2") || r.calls("CreateTransfer") != n {
		t.Errorf("a series was sent to the server")
	}
}
