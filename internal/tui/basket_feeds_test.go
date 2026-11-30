package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// basketSetup is the catalog of tenant t000 with a second subject and a second
// tenant to transfer into, and holds served.
func basketSetup(f *fakeserver.Server) {
	catalogSetup(f)
	addTenants(f, 2)
	f.AddSubject("t000", &v1.Subject{Label: "sub-b", SessionCount: 1, InstanceCount: 1, SizeBytes: 100, ArchiveTime: timestamp(-5)})
	f.AddSession("t000", &v1.Session{SubjectLabel: "sub-b", Label: "ses-9", StudyDate: "20240301", ScanCount: 1, InstanceCount: 1, SizeBytes: 100, ArchiveTime: timestamp(-5)})
	f.ServeHolds()
}

// markSubject marks the first subject row (newest first: sub-a) of the
// subjects list the rig is on, and says so.
func markSubject(r *rig) {
	r.key("enter", "enter", "c")
	r.expect("Subjects of t000")
	r.key("x")
	r.expect("marked (1 marked)")
}

// TestMarkedRowsGoAlongWithADownload guards the download from a scan with a
// row marked elsewhere: the form offers the marked row, chosen, both targets
// run one after the other into the same folder, and the screen says it is two.
func TestMarkedRowsGoAlongWithADownload(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		dir := filepath.Join(t.TempDir(), "out")
		r := newRig(t, w, h, basketSetup)
		markSubject(r)
		r.key("enter", "enter")
		r.expect("Scans of sub-a/ses-1", "scan-1")
		r.key("d")
		r.expect("Download sub-a/ses-1/scan-1", lblMarkedToo, "1 marked row more")
		r.focus("Directory")
		for range len("./nopacs-download") {
			r.key("backspace")
		}
		r.typeText(dir)
		r.pick(lblMarkedToo, "yes: 1 marked row more, downloaded one after the other")
		r.submit()
		r.expect("and 1 more target", "done")
		// scan-1 is fetched first; sub-a, which holds it, finds both files whole.
		r.expect("2 files fetched, 2 already complete")
		if _, err := os.Stat(filepath.Join(dir, "sub-a", "ses-1", "scan-1", "1.2.3.1.dcm")); err != nil {
			t.Errorf("the first target was not written: %v", err)
		}
	})
}

// TestMarkedRowsGoAlongWithAHold guards the hold from a session: the marked
// subject is held too when chosen, one hold each with the one reason, and a
// refusal is not offered to a reader, who has no key for it.
func TestMarkedRowsGoAlongWithAHold(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, basketSetup)
		markSubject(r)
		r.key("enter")
		r.expect("Sessions of sub-a", "ses-1")
		r.key("H")
		r.expect("Hold sub-a/ses-1", "1 marked row more", "$ nopacs hold place t000 sub-a/ses-1")
		r.submit()
		r.expect("say why the hold is placed")
		r.put("Reason", "audit in progress")
		r.pick(lblMarkedToo, "yes: 1 marked row more, one hold each")
		r.submit()
		r.expect("2 holds placed")
		if got := r.calls("PlaceHold"); got != 2 {
			t.Fatalf("%d holds were placed, want 2", got)
		}
		var req v1.PlaceHoldRequest
		lastRequest(t, r, "PlaceHold", &req)
		if req.GetTarget().GetSubjectLabel() != "sub-a" || req.GetTarget().GetSessionLabel() != "" || req.GetReason() != "audit in progress" {
			t.Errorf("the marked subject was not held with the reason: %v", &req)
		}
	})
}

// TestMarkedRowsGoAlongWithATransfer guards the transfer from a session with a
// subject marked: one preview of both and one confirmation, then one transfer
// each; a source that is a scan is refused before any call.
func TestMarkedRowsGoAlongWithATransfer(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, basketSetup)
		r.key("enter", "enter", "c")
		r.expect("Subjects of t000", "sub-b")
		r.key("down", "x")
		r.expect("sub-b marked (1 marked)")
		r.key("up", "enter")
		r.expect("Sessions of sub-a", "ses-1")
		r.key("t")
		r.expect("Transfer data out of t000", lblMarkedToo, "Source", "sub-a/ses-1")
		r.put("To tenant", "t001")
		r.put("Reason", "moved to the study's tenant")
		r.pick(lblMarkedToo, "yes: 1 marked row more, one transfer each, subjects and sessions only")
		r.submit()
		r.expect("Transfer 2 targets to t001", "sub-a/ses-1", "sub-b", "Instances")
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
	r.key("enter", "enter", "c", "x", "enter")
	r.expect("Sessions of sub-a")
	r.key("t")
	r.put("To tenant", "t001")
	r.put("Reason", "x")
	r.pick(lblMarkedToo, "yes: 1 marked row more, one transfer each, subjects and sessions only")
	r.submit()
	r.expect("Transfer 2 targets to t001")
	r.key("c")
	r.pick("Start the copies", "yes")
	r.submit()
	r.expect("Stopped part way: copy transfers to t001", "Done", "sub-a/ses-1", "Not done", "refused", "one runs at a time")
	if _, ok := r.m.top().(formScreen); ok {
		t.Fatal("the confirmation stays armed after a partial start")
	}
	for _, s := range r.m.stack {
		if _, ok := s.(formScreen); ok {
			t.Errorf("a form of the batch stays under the result: %q", s.title(r.m.c))
		}
	}
	if got := r.m.c.marked.marked("t000"); len(got) != 1 || got[0] != "sub-a" {
		t.Errorf("the refused row is not the one marked: %v", got)
	}
	// A scan cannot be transferred: refused before any call.
	r.key("esc")
	r.expect("Sessions of sub-a")
	r.key("t")
	r.put("To tenant", "t001")
	r.put("Reason", "x")
	r.put("Source", "/scan-1")
	n := r.calls("CreateTransfer")
	r.submit()
	r.expect("is a scan")
	if strings.Contains(r.screen(), "Transfer 2") || r.calls("CreateTransfer") != n {
		t.Errorf("a scan was sent to the server")
	}
}
