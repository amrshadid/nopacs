// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/master"

	connect "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestReceiverQueryRetrieveBlock guards a DIMSE receiver's Query/Retrieve
// block through the API: refused as invalid without a service, and as a
// precondition when it names a sender the tenant lacks; on a tenant that
// archives as received, taken without allow_identified (that data is left
// out of its answers) and with it; kept and answered whole; changed whole
// and removed by the path "dimse.query_retrieve".
func TestReceiverQueryRetrieveBlock(t *testing.T) {
	t.Parallel()
	f := newSenderFixture(t)
	mustCall[*v1.CreateStorageResponse](t, "add storage", createStorage("lab1", dirStorage("main", "fast", "mri"))(f.as(local)))
	mustCall[*v1.CreateSenderResponse](t, "add sender", createSender("lab1", marked("viewer"))(f.as(local)))
	block := &v1.QueryRetrieve{Find: true, Move: true, StudyRoot: true, Destinations: []string{"viewer"},
		Callers: []*v1.CallerRule{{CallingAeTitle: "VIEWER", AddressRange: "10.20.0.0/24"}}}
	with := func(q *v1.QueryRetrieve) *v1.Receiver {
		return receiverWith(func(r *v1.Receiver) { r.GetDimse().QueryRetrieve = q })
	}
	if o := createReceiver("lab1", with(&v1.QueryRetrieve{StudyRoot: true}))(f.as(local)); connect.CodeOf(o.err) != connect.CodeInvalidArgument {
		t.Errorf("a block with no service: %v", o.err)
	}
	missing := proto.Clone(block).(*v1.QueryRetrieve)
	missing.Destinations = []string{"nobody"}
	if o := createReceiver("lab1", with(missing))(f.as(local)); connect.CodeOf(o.err) != connect.CodeFailedPrecondition {
		t.Errorf("a block naming a sender the tenant lacks: %v", o.err)
	}
	// The fixture's receivers archive as received: a block without
	// allow_identified is taken all the same, and leaves that data out of
	// every answer.
	// A block is answered with its transcoding mode, lossless when none
	// was given.
	answered := func(q *v1.QueryRetrieve) *v1.QueryRetrieve {
		c := proto.Clone(q).(*v1.QueryRetrieve)
		c.Transcode = v1.Transcode_TRANSCODE_LOSSLESS
		return c
	}
	got := mustCall[*v1.CreateReceiverResponse](t, "add with a block", createReceiver("lab1", with(block))(f.as(local)))
	if !proto.Equal(got.GetReceiver().GetDimse().GetQueryRetrieve(), answered(block)) {
		t.Errorf("the block answered %v, want %v", got.GetReceiver().GetDimse().GetQueryRetrieve(), answered(block))
	}
	set := func(q *v1.QueryRetrieve) outcome {
		return call(f.as(local).receivers.UpdateReceiver, &v1.UpdateReceiverRequest{Tenant: "lab1",
			Receiver: &v1.Receiver{Name: "scanner1", Type: &v1.Receiver_Dimse{Dimse: &v1.DimseReceiver{QueryRetrieve: q}}}, UpdateMask: mask("dimse.query_retrieve")})
	}
	block.AllowIdentified = true
	if o := set(block); o.err != nil || !proto.Equal(o.res.(*v1.UpdateReceiverResponse).GetReceiver().GetDimse().GetQueryRetrieve(), answered(block)) {
		t.Errorf("the block changed to allow data archived as received: %v", o.err)
	}
	changed := &v1.QueryRetrieve{Get: true, PatientRoot: true, AllowIdentified: true}
	if o := set(changed); o.err != nil || !proto.Equal(o.res.(*v1.UpdateReceiverResponse).GetReceiver().GetDimse().GetQueryRetrieve(), answered(changed)) {
		t.Errorf("a change of the block: %v", o.err)
	}
	if o := set(nil); o.err != nil || o.res.(*v1.UpdateReceiverResponse).GetReceiver().GetDimse().GetQueryRetrieve() != nil {
		t.Errorf("a removal of the block: %v", o.err)
	}
}

// TestQueryRetrieveBlockIsAnAdminsChoice guards who may set a receiver's
// Query/Retrieve block, which names who may read the archive and where a
// C-MOVE may send it: a masked key is refused even with admin on the
// installation and the tenant, and so is a change of the client CA file;
// a tenant's admin may not set a block with
// allow_identified, nor change or clear one that has it, as a sender's
// allow_identified, and such a block lists only senders marked
// allow_identified, each keeping the marked sender's guard against being
// pointed elsewhere; an admin on both does, and the entry of each change
// names the block's callers and destinations before and after.
func TestQueryRetrieveBlockIsAnAdminsChoice(t *testing.T) {
	t.Parallel()
	f := newSenderFixture(t)
	mustCall[*v1.CreateStorageResponse](t, "add storage", createStorage("lab1", dirStorage("main", "fast", "mri"))(f.as(local)))
	mustCall[*v1.CreateSenderResponse](t, "add a marked sender", createSender("lab1", marked("viewer"))(f.as(local)))
	plainTo := dimseTo("plain", "pacs.lab.example", 104)
	plainTo.GetDimse().CalledAeTitle = "PLAIN"
	mustCall[*v1.CreateSenderResponse](t, "add an unmarked sender", createSender("lab1", plainTo)(f.as(local)))
	both, _ := f.key(onInstallation(master.RoleAdmin), f.onTenant("lab1", master.RoleAdmin))
	masked, _ := f.maskedKey(onInstallation(master.RoleAdmin), f.onTenant("lab1", master.RoleAdmin))
	block := &v1.QueryRetrieve{Find: true, Move: true, StudyRoot: true, Destinations: []string{"viewer"}, AllowIdentified: true,
		Callers: []*v1.CallerRule{{CallingAeTitle: "VIEWER", AddressRange: "10.20.0.0/24"}}}
	with := receiverWith(func(r *v1.Receiver) { r.GetDimse().QueryRetrieve = block })
	if o := createReceiver("lab1", with)(f.as(masked)); connect.CodeOf(o.err) != connect.CodePermissionDenied {
		t.Errorf("a masked key adds a block: %v", o.err)
	}
	// Without allow_identified too: the check refuses it before the store
	// would refuse the block on this tenant, which archives as received.
	plain := proto.Clone(block).(*v1.QueryRetrieve)
	plain.AllowIdentified = false
	if o := createReceiver("lab1", receiverWith(func(r *v1.Receiver) { r.GetDimse().QueryRetrieve = plain }))(f.as(masked)); connect.CodeOf(o.err) != connect.CodePermissionDenied {
		t.Errorf("a masked key adds a block without allow_identified: %v", o.err)
	}
	if o := createReceiver("lab1", with)(f.as(f.lab1Admin)); connect.CodeOf(o.err) != connect.CodePermissionDenied {
		t.Errorf("a tenant's admin adds a block with allow_identified: %v", o.err)
	}
	// Data archived as received goes only to a sender marked to take it.
	toPlain := proto.Clone(block).(*v1.QueryRetrieve)
	toPlain.Destinations = []string{"plain"}
	if o := createReceiver("lab1", receiverWith(func(r *v1.Receiver) { r.GetDimse().QueryRetrieve = toPlain }))(f.as(both)); connect.CodeOf(o.err) != connect.CodeFailedPrecondition {
		t.Errorf("a block with allow_identified listing an unmarked sender: %v", o.err)
	}
	mustCall[*v1.CreateReceiverResponse](t, "an admin on both adds the block", createReceiver("lab1", with)(f.as(both)))
	// The sender the block lists keeps the guard of a marked sender: a
	// tenant's admin may not point it elsewhere.
	if o := updateSender(dimseTo("viewer", "elsewhere.example", 104), "dimse.host")(f.as(f.lab1Admin)); connect.CodeOf(o.err) != connect.CodePermissionDenied {
		t.Errorf("a tenant's admin repoints the marked sender a block lists: %v", o.err)
	}
	set := func(as caller, q *v1.QueryRetrieve) outcome {
		return call(f.as(as).receivers.UpdateReceiver, &v1.UpdateReceiverRequest{Tenant: "lab1",
			Receiver: &v1.Receiver{Name: "scanner1", Type: &v1.Receiver_Dimse{Dimse: &v1.DimseReceiver{QueryRetrieve: q}}}, UpdateMask: mask("dimse.query_retrieve")})
	}
	wider := proto.Clone(block).(*v1.QueryRetrieve)
	wider.Callers = append(wider.Callers, &v1.CallerRule{AddressRange: "10.0.0.0/8"})
	if o := set(f.lab1Admin, wider); connect.CodeOf(o.err) != connect.CodePermissionDenied {
		t.Errorf("a tenant's admin widens a block with allow_identified: %v", o.err)
	}
	cleared := proto.Clone(block).(*v1.QueryRetrieve)
	cleared.AllowIdentified = false
	if o := set(f.lab1Admin, cleared); connect.CodeOf(o.err) != connect.CodePermissionDenied {
		t.Errorf("a tenant's admin clears allow_identified: %v", o.err)
	}
	if o := set(masked, wider); connect.CodeOf(o.err) != connect.CodePermissionDenied {
		t.Errorf("a masked key changes a block: %v", o.err)
	}
	// The client CA file vouches for the block's callers: changing it is
	// refused to a masked key before anything else is checked.
	ca := call(f.as(masked).receivers.UpdateReceiver, &v1.UpdateReceiverRequest{Tenant: "lab1",
		Receiver:   &v1.Receiver{Name: "scanner1", Type: &v1.Receiver_Dimse{Dimse: &v1.DimseReceiver{Tls: &v1.ReceiverTls{ClientCaFile: "clients.pem"}}}},
		UpdateMask: mask("dimse.tls.client_ca_file")})
	if connect.CodeOf(ca.err) != connect.CodePermissionDenied {
		t.Errorf("a masked key changes the client CA file: %v", ca.err)
	}
	if o := set(both, wider); o.err != nil {
		t.Fatalf("an admin on both widens the block: %v", o.err)
	}
	found := false
	for _, e := range f.tenantLog("lab1") {
		if e.Method == "/nopacs.v1.ReceiverService/UpdateReceiver" && e.Outcome == master.OutcomeDone {
			found = e.Details["qr_callers_before"] == "VIEWER@10.20.0.0/24" &&
				e.Details["qr_callers_after"] == "VIEWER@10.20.0.0/24,@10.0.0.0/8" &&
				e.Details["qr_destinations_before"] == "viewer" && e.Details["qr_destinations_after"] == "viewer"
		}
	}
	if !found {
		t.Error("the change's entry does not name the block's callers and destinations before and after")
	}
}

// TestABlockChangeLosesNoCaller guards the entry of a change of a block
// whose callers do not fit one detail: their count and the SHA-256 of the
// whole list are recorded, and the list is split over numbered details as
// far as the entry allows, so every caller is named or proven by the
// digest; nothing past the entry's bound is cut silently.
func TestABlockChangeLosesNoCaller(t *testing.T) {
	t.Parallel()
	f := newSenderFixture(t)
	mustCall[*v1.CreateStorageResponse](t, "add storage", createStorage("lab1", dirStorage("main", "fast", "mri"))(f.as(local)))
	mustCall[*v1.CreateSenderResponse](t, "add a marked sender", createSender("lab1", marked("viewer"))(f.as(local)))
	block := &v1.QueryRetrieve{Find: true, Move: true, StudyRoot: true, Destinations: []string{"viewer"}, AllowIdentified: true}
	var items []string
	for i := range 200 {
		ae, cidr := fmt.Sprintf("VIEWER%03d", i), fmt.Sprintf("10.%d.%d.0/24", i/250, i%250)
		block.Callers = append(block.Callers, &v1.CallerRule{CallingAeTitle: ae, AddressRange: cidr})
		items = append(items, ae+"@"+cidr)
	}
	mustCall[*v1.CreateReceiverResponse](t, "add the block", createReceiver("lab1", receiverWith(func(r *v1.Receiver) { r.GetDimse().QueryRetrieve = block }))(f.as(local)))
	sum := sha256.Sum256([]byte(strings.Join(items, ",")))
	for _, e := range f.tenantLog("lab1") {
		if e.Method != "/nopacs.v1.ReceiverService/CreateReceiver" || e.Outcome != master.OutcomeDone {
			continue
		}
		if e.Details["qr_callers_after_count"] != "200" || e.Details["qr_callers_after_sha256"] != hex.EncodeToString(sum[:]) {
			t.Errorf("the entry records count %q and digest %q of the callers", e.Details["qr_callers_after_count"], e.Details["qr_callers_after_sha256"])
		}
		var named []string
		for i := 1; ; i++ {
			v, ok := e.Details["qr_callers_after_"+strconv.Itoa(i)]
			if !ok {
				break
			}
			named = append(named, strings.Split(v, ",")...)
		}
		if len(named) == 0 || !slices.Equal(named, items[:len(named)]) || e.Details["type"] == "" || len(e.Details) > master.MaxAuditDetails {
			t.Errorf("the entry names %d callers in order (%d details): %v", len(named), len(e.Details), e.Details)
		}
		return
	}
	t.Fatal("no entry of the receiver added")
}
