// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// TestQuarantineDecideAllShown guards the quarantine list's "decide all
// shown": the form asks the decision and the reason, the server's preview
// counts the held files before anything is decided, the confirmation needs
// the tenant's name typed (another text sends nothing), and the confirm
// decides them in one call and says how many.
func TestQuarantineDecideAllShown(t *testing.T) {
	r := newRig(t, 120, 30, func(f *fakeserver.Server) {
		addTenants(f, 1)
		f.CreateStorage("t000", &v1.Storage{Name: "main"})
		f.CreateReceiver("t000", &v1.Receiver{Name: "scanner1", Storage: "main", Type: &v1.Receiver_Dimse{Dimse: &v1.DimseReceiver{AeTitle: "ARCHIVE", Port: 11112}}})
		for _, id := range []string{"q1", "q2"} {
			f.AddQuarantined("t000", &v1.QuarantinedFile{Id: id, Receiver: "scanner1", Reason: v1.QuarantineReason_QUARANTINE_REASON_NOT_DICOM,
				State: v1.QuarantineState_QUARANTINE_STATE_HELD, SizeBytes: 100, ContentKept: true}, "")
		}
	})
	r.key("enter", "enter", "h")
	r.expect("Quarantine of t000", "q1", "q2")
	r.key("tab")
	r.expect("decide all shown")
	r.key("esc", "D")
	r.expect("Decide every held file of t000", "decides nothing until you confirm")
	r.key("enter", "enter")
	if r.calls("DecideQuarantinedFiles") != 1 {
		t.Fatalf("the preview was sent %d times, want once", r.calls("DecideQuarantinedFiles"))
	}
	var preview v1.DecideQuarantinedFilesRequest
	lastRequest(t, r, "DecideQuarantinedFiles", &preview)
	if !preview.GetValidateOnly() || preview.GetTenant() != "t000" || preview.GetFilter().GetTenant() != "" || preview.GetFilter().GetState() != v1.QuarantineState_QUARANTINE_STATE_UNSPECIFIED {
		t.Errorf("the preview asked %v, want the tenant on the request, a filter that leaves tenant and state empty, validate only", &preview)
	}
	r.expect("release 2 held files", "exactly those counted now")
	r.typeText("t001")
	r.key("enter")
	if r.calls("DecideQuarantinedFiles") != 1 {
		t.Fatal("a decision with another tenant's name typed was sent")
	}
	r.key("ctrl+u")
	r.typeText("t000")
	r.key("enter")
	if r.calls("DecideQuarantinedFiles") != 2 {
		t.Fatal("the confirm was not sent")
	}
	r.expect("released 2 of 2 held files")
	var confirm v1.DecideQuarantinedFilesRequest
	lastRequest(t, r, "DecideQuarantinedFiles", &confirm)
	if confirm.GetValidateOnly() || confirm.GetConfirm() == "" || confirm.GetFilter().GetTenant() != "" {
		t.Errorf("the confirm asked %v, want the preview's token and the same filter", &confirm)
	}
}

// TestQuarantineDecideRefusedUnderATypedFilter guards that "decide all
// shown" is not sent while words typed after / narrow the rows: the server
// would decide every held file, not the rows shown.
func TestQuarantineDecideRefusedUnderATypedFilter(t *testing.T) {
	r := newRig(t, 120, 30, addLab)
	r.key("1", "enter", "h", "/")
	r.typeText("q-0001")
	r.key("enter", "D")
	r.expect("clear the / filter first")
	if _, ok := r.m.top().(listScreen); !ok {
		t.Errorf("the decision form opened under a typed filter: %T", r.m.top())
	}
}
