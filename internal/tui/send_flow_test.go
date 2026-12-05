// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"testing"

	"connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// TestSendASessionOpensItsJob guards sending from the catalog at three sizes:
// S on a study asks for one of the tenant's senders, the job is made with
// the study's labels, and its screen opens in place of the form, live.
func TestSendASessionOpensItsJob(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, func(f *fakeserver.Server) {
			addPeers(f)
			f.CreateSender("lab1", &v1.Sender{Name: "pacs2", Type: &v1.Sender_Dimse{Dimse: &v1.DimseSender{Host: "h", Port: 104, CalledAeTitle: "P2", CallingAeTitle: "N"}}})
		})
		r.key("1", "enter", "c", "enter")
		r.expect("Studies of pat-u7ltdkd4")
		r.key("S")
		r.expect("Send pat-u7ltdkd4/stu-k9w0p4ra", "Sender", "$ nopacs job create lab1 --sender S pat-u7ltdkd4/stu-k9w0p4ra --wait")
		r.choose("Sender", "pacs2")
		r.expect("--sender pacs2")
		r.submit()
		r.expect("Job ", "sends pat-u7ltdkd4/stu-k9w0p4ra to pacs2")
		if _, ok := r.m.top().(jobScreen); !ok {
			t.Fatalf("the job's screen is not on top: %T", r.m.top())
		}
		var req v1.CreateJobRequest
		lastRequest(t, r, "CreateJob", &req)
		if s := req.GetSend(); s.GetSender() != "pacs2" || s.GetPatientLabel() != "pat-u7ltdkd4" || s.GetStudyLabel() != "stu-k9w0p4ra" || s.GetSeriesLabel() != "" {
			t.Errorf("the job sent is not the study chosen: %v", s)
		}
		r.key("esc")
		r.expect("Studies of pat-u7ltdkd4")
	})
}

// TestSendTakesTheMarkedRowsToo guards the basket feeding a send: with rows
// marked, the form offers them, one job each, and the jobs list of the sender
// opens after.
func TestSendTakesTheMarkedRowsToo(t *testing.T) {
	r := newRig(t, 120, 40, addPeers)
	r.key("1", "enter", "c", "enter", "space", "down", "space")
	r.key("enter")
	r.expect("Series of pat-u7ltdkd4")
	r.key("S")
	r.expect("Marked too", "2 marked rows more")
	r.key("tab", "right", "enter")
	r.expect("Jobs of lab1", "3 jobs send to pacs1")
	if got := r.calls("CreateJob"); got != 3 {
		t.Errorf("the send made %d jobs, want 3", got)
	}
}

// TestSendStoppedPartWayIsNotArmedAgain guards a send of marked rows the
// server refuses part way: the form is closed (sending it again would send the
// done targets twice), a screen lists the job made, the target refused in the
// server's words and the one not tried, the done row is unmarked, and the
// others stay marked.
func TestSendStoppedPartWayIsNotArmedAgain(t *testing.T) {
	r := newRig(t, 120, 40, func(f *fakeserver.Server) {
		addPeers(f)
		f.FailAfter(nopacsv1connect.JobServiceCreateJobProcedure, 1, connect.CodeFailedPrecondition, "the sender is full")
	})
	r.key("1", "enter", "c", "enter", "space", "down", "space")
	r.key("enter")
	r.expect("Series of pat-u7ltdkd4")
	marked := r.m.c.marked.marked("lab1")
	r.key("S")
	r.key("tab", "right", "enter")
	r.expect("Stopped part way: send jobs to pacs1", "Done", "Not done", "the sender is full", "not tried")
	for _, s := range r.m.stack {
		if _, ok := s.(formScreen); ok {
			t.Errorf("the send form stays armed under the result: %q", s.title(r.m.c))
		}
	}
	if got := r.m.c.marked.marked("lab1"); len(got) != 2 || got[0] != marked[0] || got[1] != marked[1] {
		t.Errorf("the marks left are %v, want the two not sent %v", got, marked)
	}
	if got := r.calls("CreateJob"); got != 2 {
		t.Errorf("the send asked %d jobs, want one made and one refused", got)
	}
	r.key("esc")
	r.expect("Series of pat-u7ltdkd4")
}

// TestHoldStoppedPartWayUnmarksTheDoneRows guards holds of marked rows the
// server refuses part way: the result lists the hold placed and the target
// refused, and the done row is unmarked.
func TestHoldStoppedPartWayUnmarksTheDoneRows(t *testing.T) {
	r := newRig(t, 120, 40, func(f *fakeserver.Server) {
		basketSetup(f)
		// Two counts (validate_only, one per target), then one placing, then the failure.
		f.FailAfter(nopacsv1connect.RetentionServicePlaceHoldProcedure, 3, connect.CodeFailedPrecondition, "the tenant holds too many")
	})
	r.key("enter", "enter", "c")
	r.expect("Patients of t000", "pat-b")
	r.key("space", "down", "space", "up")
	r.key("H")
	r.put("Reason", "audit")
	r.pick(lblMarkedToo, "yes: 1 marked row more, one hold each")
	r.submit()
	r.key("s")
	r.expect("Stopped part way: holds on t000", "hold_1", "the tenant holds too many")
	if got := r.m.c.marked.marked("t000"); len(got) != 1 || got[0] != "pat-b" {
		t.Errorf("the marks left are %v, want only the row refused", got)
	}
	if _, ok := r.m.top().(formScreen); ok {
		t.Error("the hold form stays armed")
	}
}

// TestSendIsNotOfferedWhereItIsRefused guards the roles of the send key: a
// reader and a masked key are not offered it, and an operator is.
func TestSendIsNotOfferedWhereItIsRefused(t *testing.T) {
	open := func(grants []keyGrant, setup func(*fakeserver.Server)) *rig {
		r := newKeyRig(t, 120, 40, grants, setup)
		r.key("enter", "enter", "c")
		r.expect("Patients of lab1")
		return r
	}
	r := open([]keyGrant{{tenant: "lab1", role: v1.Role_ROLE_READER}}, addPeers)
	r.key("S")
	r.refuse("Send pat-")
	r = open([]keyGrant{{tenant: "lab1", role: v1.Role_ROLE_ADMIN}}, maskedKeySetup(addPeers))
	r.key("S")
	r.refuse("Send pat-")
	r = open([]keyGrant{{tenant: "lab1", role: v1.Role_ROLE_OPERATOR}}, addPeers)
	r.key("S")
	r.expect("Send pat-")
}

// TestSendShowsWhatItSendsBeforeItSends guards the summary above the sender:
// the form says how many series, instances and bytes the study holds, counted
// from the catalog, before the sender is picked; the picker lists a sender
// that takes identified data as such; and nothing is asked of the server's
// jobs until the form is submitted, so a preview is all that is shown.
func TestSendShowsWhatItSendsBeforeItSends(t *testing.T) {
	r := newRig(t, 120, 40, func(f *fakeserver.Server) {
		addPeers(f)
		f.CreateSender("lab1", &v1.Sender{Name: "pacs2", AllowIdentified: true, Type: &v1.Sender_Dimse{Dimse: &v1.DimseSender{Host: "h", Port: 104, CalledAeTitle: "P2", CallingAeTitle: "N"}}})
	})
	r.key("1", "enter", "c", "enter")
	r.expect("Studies of pat-u7ltdkd4")
	r.key("S")
	r.expect("Send pat-u7ltdkd4/stu-k9w0p4ra", "What will be sent", "3,000 instances", "counted by this program from the catalog")
	if got := r.calls("CreateJob"); got != 0 {
		t.Fatalf("a job was made before the form was submitted, when only its preview (the summary) is shown: %d", got)
	}
	r.focus("Sender")
	r.key("enter")
	r.expect("pacs1", "pacs2", "allows identified")
}
