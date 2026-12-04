// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/master"
)

// TestReceiverWorklistBlock guards a DIMSE receiver's worklist block through
// the API: refused as invalid with neither find nor mpps, with a caller
// named by AE title alone, and with a caller of no AE title that names no
// station; kept and answered whole otherwise; changed whole and removed by
// the path "dimse.worklist", each change audited with its callers before
// and after.
func TestReceiverWorklistBlock(t *testing.T) {
	t.Parallel()
	f := newSenderFixture(t)
	mustCall[*v1.CreateStorageResponse](t, "add storage", createStorage("lab1", dirStorage("main", "fast", "mri"))(f.as(local)))
	block := &v1.ModalityWorklist{Find: true, Mpps: true, Callers: []*v1.WorklistCaller{
		{Rule: &v1.CallerRule{CallingAeTitle: "CT1", AddressRange: "10.40.0.0/24"}},
		{Rule: &v1.CallerRule{AddressRange: "10.41.0.0/24"}, Stations: []string{"MR1", "MR2"}},
	}}
	with := func(w *v1.ModalityWorklist) *v1.Receiver {
		return receiverWith(func(r *v1.Receiver) { r.GetDimse().Worklist = w })
	}
	for what, w := range map[string]*v1.ModalityWorklist{
		"neither find nor mpps":      {Callers: block.Callers},
		"a caller by AE title alone": {Find: true, Callers: []*v1.WorklistCaller{{Rule: &v1.CallerRule{CallingAeTitle: "CT1"}}}},
		"a caller seeing no station": {Find: true, Callers: []*v1.WorklistCaller{{Rule: &v1.CallerRule{AddressRange: "10.41.0.0/24"}}}},
	} {
		if o := createReceiver("lab1", with(w))(f.as(local)); connect.CodeOf(o.err) != connect.CodeInvalidArgument {
			t.Errorf("%s: %v", what, o.err)
		}
	}
	got := mustCall[*v1.CreateReceiverResponse](t, "add with a block", createReceiver("lab1", with(block))(f.as(local)))
	if !proto.Equal(got.GetReceiver().GetDimse().GetWorklist(), block) {
		t.Errorf("the block answered %v, want %v", got.GetReceiver().GetDimse().GetWorklist(), block)
	}
	set := func(as caller, w *v1.ModalityWorklist) outcome {
		return call(f.as(as).receivers.UpdateReceiver, &v1.UpdateReceiverRequest{Tenant: "lab1",
			Receiver: &v1.Receiver{Name: "scanner1", Type: &v1.Receiver_Dimse{Dimse: &v1.DimseReceiver{Worklist: w}}}, UpdateMask: mask("dimse.worklist")})
	}
	changed := &v1.ModalityWorklist{Find: true, Callers: []*v1.WorklistCaller{{Rule: &v1.CallerRule{AddressRange: "10.42.0.0/24"}, Stations: []string{"*"}}}}
	o := set(local, changed)
	if o.err != nil || !proto.Equal(o.res.(*v1.UpdateReceiverResponse).GetReceiver().GetDimse().GetWorklist(), changed) {
		t.Fatalf("a change of the block: %v", o.err)
	}
	found := false
	for _, e := range f.tenantLog("lab1") {
		if e.Method == "/nopacs.v1.ReceiverService/UpdateReceiver" && e.Outcome == master.OutcomeDone {
			before, after := e.Details["worklist_callers_before"], e.Details["worklist_callers_after"]
			found = before == "CT1@10.40.0.0/24|@10.41.0.0/24=MR1,MR2" && after == "@10.42.0.0/24=*" && !strings.Contains(e.Details["fields"], "worklist")
		}
	}
	if !found {
		t.Error("the change's entry does not name the block's callers before and after")
	}
	if o := set(local, nil); o.err != nil || o.res.(*v1.UpdateReceiverResponse).GetReceiver().GetDimse().GetWorklist() != nil {
		t.Errorf("a removal of the block: %v", o.err)
	}
}

// TestWorklistBlockIsAPersonsChoice guards who may set a receiver's
// worklist block, which opens patients' names and identifiers as ordered
// to the callers it lists: a masked key is refused adding one and changing
// one, even with admin on the installation and the tenant; a key that is
// not masked does both.
func TestWorklistBlockIsAPersonsChoice(t *testing.T) {
	t.Parallel()
	f := newSenderFixture(t)
	mustCall[*v1.CreateStorageResponse](t, "add storage", createStorage("lab1", dirStorage("main", "fast", "mri"))(f.as(local)))
	both, _ := f.key(onInstallation(master.RoleAdmin), f.onTenant("lab1", master.RoleAdmin))
	masked, _ := f.maskedKey(onInstallation(master.RoleAdmin), f.onTenant("lab1", master.RoleAdmin))
	block := &v1.ModalityWorklist{Find: true, Callers: []*v1.WorklistCaller{{Rule: &v1.CallerRule{CallingAeTitle: "CT1", AddressRange: "10.40.0.0/24"}}}}
	with := receiverWith(func(r *v1.Receiver) { r.GetDimse().Worklist = block })
	if o := createReceiver("lab1", with)(f.as(masked)); connect.CodeOf(o.err) != connect.CodePermissionDenied {
		t.Errorf("a masked key adds a block: %v", o.err)
	}
	mustCall[*v1.CreateReceiverResponse](t, "an unmasked admin adds the block", createReceiver("lab1", with)(f.as(both)))
	set := func(as caller) outcome {
		return call(f.as(as).receivers.UpdateReceiver, &v1.UpdateReceiverRequest{Tenant: "lab1",
			Receiver: &v1.Receiver{Name: "scanner1", Type: &v1.Receiver_Dimse{Dimse: &v1.DimseReceiver{Worklist: block}}}, UpdateMask: mask("dimse.worklist")})
	}
	if o := set(masked); connect.CodeOf(o.err) != connect.CodePermissionDenied {
		t.Errorf("a masked key changes the block: %v", o.err)
	}
	if o := set(both); o.err != nil {
		t.Errorf("an unmasked admin changes the block: %v", o.err)
	}
}
