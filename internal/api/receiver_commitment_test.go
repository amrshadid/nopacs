// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"testing"
	"time"

	connect "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/master"
)

// TestReceiverCommitmentBlock guards a DIMSE receiver's storage commitment
// block through the API: refused as invalid with neither a wait nor a
// destination, with a wait past a minute or not of whole seconds, and with
// a caller named by AE title alone; as a precondition when it names a
// sender the tenant lacks; kept and answered whole otherwise; changed whole
// and removed by the path "dimse.commitment".
func TestReceiverCommitmentBlock(t *testing.T) {
	t.Parallel()
	f := newSenderFixture(t)
	mustCall[*v1.CreateStorageResponse](t, "add storage", createStorage("lab1", dirStorage("main", "fast", "mri"))(f.as(local)))
	mustCall[*v1.CreateSenderResponse](t, "add sender", createSender("lab1", marked("viewer"))(f.as(local)))
	block := &v1.StorageCommitment{Destinations: []string{"viewer"}, Wait: durationpb.New(10 * time.Second), Protected: true,
		Callers: []*v1.CallerRule{{CallingAeTitle: "CT1", AddressRange: "10.30.0.0/24"}}}
	with := func(c *v1.StorageCommitment) *v1.Receiver {
		return receiverWith(func(r *v1.Receiver) { r.GetDimse().Commitment = c })
	}
	for what, c := range map[string]*v1.StorageCommitment{
		"neither a wait nor a destination": {Callers: block.Callers},
		"a wait past a minute":             {Wait: durationpb.New(61 * time.Second)},
		"a wait of a fraction":             {Wait: durationpb.New(1500 * time.Millisecond)},
		"a caller by AE title alone":       {Wait: durationpb.New(time.Second), Callers: []*v1.CallerRule{{CallingAeTitle: "CT1"}}},
	} {
		if o := createReceiver("lab1", with(c))(f.as(local)); connect.CodeOf(o.err) != connect.CodeInvalidArgument {
			t.Errorf("%s: %v", what, o.err)
		}
	}
	missing := proto.Clone(block).(*v1.StorageCommitment)
	missing.Destinations = []string{"nobody"}
	if o := createReceiver("lab1", with(missing))(f.as(local)); connect.CodeOf(o.err) != connect.CodeFailedPrecondition {
		t.Errorf("a block naming a sender the tenant lacks: %v", o.err)
	}
	got := mustCall[*v1.CreateReceiverResponse](t, "add with a block", createReceiver("lab1", with(block))(f.as(local)))
	if !proto.Equal(got.GetReceiver().GetDimse().GetCommitment(), block) {
		t.Errorf("the block answered %v, want %v", got.GetReceiver().GetDimse().GetCommitment(), block)
	}
	set := func(c *v1.StorageCommitment) outcome {
		return call(f.as(local).receivers.UpdateReceiver, &v1.UpdateReceiverRequest{Tenant: "lab1",
			Receiver: &v1.Receiver{Name: "scanner1", Type: &v1.Receiver_Dimse{Dimse: &v1.DimseReceiver{Commitment: c}}}, UpdateMask: mask("dimse.commitment")})
	}
	changed := &v1.StorageCommitment{Wait: durationpb.New(30 * time.Second)}
	if o := set(changed); o.err != nil || !proto.Equal(o.res.(*v1.UpdateReceiverResponse).GetReceiver().GetDimse().GetCommitment(), changed) {
		t.Errorf("a change of the block: %v", o.err)
	}
	if o := set(nil); o.err != nil || o.res.(*v1.UpdateReceiverResponse).GetReceiver().GetDimse().GetCommitment() != nil {
		t.Errorf("a removal of the block: %v", o.err)
	}
}

// TestCommitmentBlockIsAPersonsChoice guards who may set a receiver's
// storage commitment block, which names who may ask whether the archive
// holds a UID and the senders its reports go to: a masked key is refused
// adding one, changing one and removing one, even with admin on the
// installation and the tenant; a key that is not masked does each.
func TestCommitmentBlockIsAPersonsChoice(t *testing.T) {
	t.Parallel()
	f := newSenderFixture(t)
	mustCall[*v1.CreateStorageResponse](t, "add storage", createStorage("lab1", dirStorage("main", "fast", "mri"))(f.as(local)))
	mustCall[*v1.CreateSenderResponse](t, "add sender", createSender("lab1", marked("viewer"))(f.as(local)))
	both, _ := f.key(onInstallation(master.RoleAdmin), f.onTenant("lab1", master.RoleAdmin))
	masked, _ := f.maskedKey(onInstallation(master.RoleAdmin), f.onTenant("lab1", master.RoleAdmin))
	block := &v1.StorageCommitment{Destinations: []string{"viewer"}, Callers: []*v1.CallerRule{{CallingAeTitle: "CT1", AddressRange: "10.30.0.0/24"}}}
	with := receiverWith(func(r *v1.Receiver) { r.GetDimse().Commitment = block })
	if o := createReceiver("lab1", with)(f.as(masked)); connect.CodeOf(o.err) != connect.CodePermissionDenied {
		t.Errorf("a masked key adds a block: %v", o.err)
	}
	mustCall[*v1.CreateReceiverResponse](t, "an unmasked admin adds the block", createReceiver("lab1", with)(f.as(both)))
	set := func(as caller, c *v1.StorageCommitment) outcome {
		return call(f.as(as).receivers.UpdateReceiver, &v1.UpdateReceiverRequest{Tenant: "lab1",
			Receiver: &v1.Receiver{Name: "scanner1", Type: &v1.Receiver_Dimse{Dimse: &v1.DimseReceiver{Commitment: c}}}, UpdateMask: mask("dimse.commitment")})
	}
	if o := set(masked, &v1.StorageCommitment{Wait: durationpb.New(time.Second)}); connect.CodeOf(o.err) != connect.CodePermissionDenied {
		t.Errorf("a masked key changes the block: %v", o.err)
	}
	if o := set(masked, nil); connect.CodeOf(o.err) != connect.CodePermissionDenied {
		t.Errorf("a masked key removes the block: %v", o.err)
	}
	if o := set(both, nil); o.err != nil {
		t.Errorf("an unmasked admin removes the block: %v", o.err)
	}
}
