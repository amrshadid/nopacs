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

// TestACallersOwnSettingsThroughTheAPI guards what one caller's rule has of its
// own through the API: destinations of the block's list, an empty list, which
// is no destination, answered as given and apart from no list, and a limit of
// associations, each kept, answered and named in the change's entry; and each
// that is not a part of the block's or of what a receiver serves, or is given
// to a rule of another list, refused as invalid with the path of its field,
// where a server that took it and dropped it would leave a caller wider than
// what was asked.
func TestACallersOwnSettingsThroughTheAPI(t *testing.T) {
	t.Parallel()
	f := newSenderFixture(t)
	mustCall[*v1.CreateStorageResponse](t, "add storage", createStorage("lab1", dirStorage("main", "fast", "mri"))(f.as(local)))
	for _, n := range []string{"viewer", "other"} {
		s := dimseTo(n, "pacs.lab.example", 104)
		s.GetDimse().CalledAeTitle = strings.ToUpper(n)
		mustCall[*v1.CreateSenderResponse](t, "add sender", createSender("lab1", s)(f.as(local)))
	}
	to := func(names ...string) *v1.CallerDestinations { return &v1.CallerDestinations{Senders: names} }
	rule := func(title string, d *v1.CallerDestinations, limit *int32) *v1.CallerRule {
		return &v1.CallerRule{CallingAeTitle: title, AddressRange: "10.20.0.0/24", MoveDestinations: d, MaxAssociations: limit}
	}
	block := &v1.QueryRetrieve{Move: true, StudyRoot: true, Destinations: []string{"viewer", "other"}, MoveAsCalled: true, Transcode: v1.Transcode_TRANSCODE_LOSSLESS,
		Callers: []*v1.CallerRule{rule("ONE", to("viewer"), proto.Int32(2)), rule("NONE", to(), nil), rule("ALL", nil, proto.Int32(64))}}
	mustCall[*v1.CreateReceiverResponse](t, "add", createReceiver("lab1", receiverWith(func(r *v1.Receiver) { r.GetDimse().QueryRetrieve = block }))(f.as(local)))
	got := mustCall[*v1.GetReceiverResponse](t, "get", call(f.as(local).receivers.GetReceiver, &v1.GetReceiverRequest{Tenant: "lab1", Name: "scanner1"}))
	if q := got.GetReceiver().GetDimse().GetQueryRetrieve(); !proto.Equal(q, block) {
		t.Errorf("the block is answered as\n%v, want\n%v", q, block)
	}
	named := ""
	for _, e := range f.tenantLog("lab1") {
		if e.Method == "/nopacs.v1.ReceiverService/CreateReceiver" {
			named = e.Details["qr_callers_after"]
		}
	}
	if want := "ONE@10.20.0.0/24+to:viewer+max:2,NONE@10.20.0.0/24+to:,ALL@10.20.0.0/24+max:64"; named != want {
		t.Errorf("the entry names the callers as %q, want %q", named, want)
	}

	many := make([]string, 65)
	for i := range many {
		many[i] = "s" + strconv.Itoa(i)
	}
	const callers = "dimse.query_retrieve.callers[1]"
	for _, c := range []struct {
		rule *v1.CallerRule
		says string
	}{
		{rule("A", to("viewer", "absent"), nil), callers + ".move_destinations.senders[1]"},
		{rule("A", to("viewer", "viewer"), nil), callers + ".move_destinations.senders[1]"},
		{rule("A", to(many...), nil), callers + ".move_destinations.senders"},
		{rule("A", nil, proto.Int32(0)), callers + ".max_associations"},
		{rule("A", nil, proto.Int32(-1)), callers + ".max_associations"},
		{rule("A", nil, proto.Int32(65)), callers + ".max_associations"},
	} {
		q := proto.Clone(block).(*v1.QueryRetrieve)
		q.Callers[1] = c.rule
		o := call(f.as(local).receivers.UpdateReceiver, &v1.UpdateReceiverRequest{Tenant: "lab1",
			Receiver: &v1.Receiver{Name: "scanner1", Type: &v1.Receiver_Dimse{Dimse: &v1.DimseReceiver{QueryRetrieve: q}}}, UpdateMask: mask("dimse.query_retrieve")})
		if connect.CodeOf(o.err) != connect.CodeInvalidArgument || !strings.Contains(o.err.Error(), c.says) {
			t.Errorf("the rule %v: %v, want it invalid at %s", c.rule, o.err, c.says)
		}
	}
	for _, r := range []*v1.CallerRule{rule("A", to("viewer"), nil), rule("A", nil, proto.Int32(1))} {
		for path, dm := range map[string]*v1.DimseReceiver{
			"dimse.allowed_callers": {Callers: &v1.DimseReceiver_AllowedCallers{AllowedCallers: &v1.AllowedCallers{Rules: []*v1.CallerRule{r}}}},
			"dimse.commitment":      {Commitment: &v1.StorageCommitment{Callers: []*v1.CallerRule{r}, Destinations: []string{"viewer"}}},
			"dimse.worklist":        {Worklist: &v1.ModalityWorklist{Find: true, Callers: []*v1.WorklistCaller{{Rule: r}}}},
		} {
			o := call(f.as(local).receivers.UpdateReceiver, &v1.UpdateReceiverRequest{Tenant: "lab1",
				Receiver: &v1.Receiver{Name: "scanner1", Type: &v1.Receiver_Dimse{Dimse: dm}}, UpdateMask: mask(path)})
			if connect.CodeOf(o.err) != connect.CodeInvalidArgument || !strings.Contains(o.err.Error(), path) || !strings.Contains(o.err.Error(), "query_retrieve caller only") {
				t.Errorf("the rule %v in %s: %v, want it refused as a query_retrieve caller's", r, path, o.err)
			}
		}
	}
}

// TestABlockChangeRecordsTheTitleItsMovesCallUnder guards the entry of a
// change of a block: it says before and after whether a C-MOVE calls as the
// title called, "none" where there is no block, and a new receiver's the
// after alone; and with callers and
// destinations too long for one detail on both sides, and a worklist and
// another field changed with them, the change is still made and its entry
// still says it, within the bound of details.
func TestABlockChangeRecordsTheTitleItsMovesCallUnder(t *testing.T) {
	t.Parallel()
	f := newSenderFixture(t)
	mustCall[*v1.CreateStorageResponse](t, "add storage", createStorage("lab1", dirStorage("main", "fast", "mri"))(f.as(local)))
	var names []string
	for i := range 12 {
		s := dimseTo(strings.Repeat("viewer", 9)+strconv.Itoa(i), "pacs.lab.example", 104)
		s.GetDimse().CalledAeTitle = "V" + strconv.Itoa(i)
		names = append(names, s.GetName())
		mustCall[*v1.CreateSenderResponse](t, "add sender", createSender("lab1", s)(f.as(local)))
	}
	block := func(asCalled bool, n int) *v1.QueryRetrieve {
		q := &v1.QueryRetrieve{Move: true, StudyRoot: true, Destinations: names[:1], MoveAsCalled: asCalled}
		if n > 1 {
			q.Destinations = names
		}
		for i := range n {
			q.Callers = append(q.Callers, &v1.CallerRule{CallingAeTitle: fmt.Sprintf("VIEWER%03d", i), AddressRange: "10.20.0.0/24"})
		}
		return q
	}
	worklist := func(n int) *v1.ModalityWorklist {
		w := &v1.ModalityWorklist{Find: true}
		for i := range n {
			w.Callers = append(w.Callers, &v1.WorklistCaller{Rule: &v1.CallerRule{CallingAeTitle: fmt.Sprintf("CT%03d", i), AddressRange: "10.20.0.0/24"}})
		}
		return w
	}
	last := func(method string) map[string]string {
		t.Helper()
		var d map[string]string
		for _, e := range f.tenantLog("lab1") {
			if e.Method == "/nopacs.v1.ReceiverService/"+method && e.Outcome == master.OutcomeDone && d == nil { // newest first
				d = e.Details
			}
		}
		if d == nil || len(d) > master.MaxAuditDetails {
			t.Fatalf("the entry of %s: %d details %v", method, len(d), d)
		}
		return d
	}
	pair := func(when, method, before, after string) {
		t.Helper()
		text := func(v string) string {
			if v == "true" || v == "false" {
				return "find=false move=true get=false patient_root=false study_root=true require_tls=false allow_identified=false transcode=lossless move_as_called=" + v
			}
			return v
		}
		if d := last(method); d["qr_block_before"] != text(before) || d["qr_block_after"] != text(after) {
			t.Errorf("%s: the entry says %q before and %q after, want %q and %q", when, d["qr_block_before"], d["qr_block_after"], text(before), text(after))
		}
	}
	change := func(dm *v1.DimseReceiver, paths ...string) {
		t.Helper()
		mustCall[*v1.UpdateReceiverResponse](t, "change", call(f.as(local).receivers.UpdateReceiver, &v1.UpdateReceiverRequest{Tenant: "lab1",
			Receiver: &v1.Receiver{Name: "scanner1", Type: &v1.Receiver_Dimse{Dimse: dm}}, UpdateMask: mask(paths...)}))
	}
	mustCall[*v1.CreateReceiverResponse](t, "add", createReceiver("lab1", receiverWith(func(r *v1.Receiver) { r.GetDimse().QueryRetrieve = block(true, 1) }))(f.as(local)))
	pair("a block added", "CreateReceiver", "", "true")
	change(&v1.DimseReceiver{QueryRetrieve: block(false, 1)}, "dimse.query_retrieve")
	pair("turned off", "UpdateReceiver", "true", "false")
	change(&v1.DimseReceiver{}, "dimse.query_retrieve")
	pair("the block removed", "UpdateReceiver", "false", "none")

	change(&v1.DimseReceiver{QueryRetrieve: block(false, 60), Worklist: worklist(60)}, "dimse.query_retrieve", "dimse.worklist")
	change(&v1.DimseReceiver{QueryRetrieve: block(true, 61), Worklist: worklist(61), AeTitle: "OTHER"}, "dimse.query_retrieve", "dimse.worklist", "dimse.ae_title")
	d := last("UpdateReceiver")
	// Every list is there by its count and digest, and the change of the
	// switches and of the title beside them: nothing is left out.
	for _, l := range []string{"qr_callers", "qr_destinations", "worklist_callers"} {
		for _, when := range []string{"_before", "_after"} {
			if d[l+when+"_count"] == "" || d[l+when+"_sha256"] == "" {
				t.Errorf("an entry of long lists lacks %s: %v", l+when, d)
			}
		}
	}
	if all := fmt.Sprint(d); !strings.Contains(all, "move_as_called=false") || !strings.Contains(all, "move_as_called=true") || !strings.Contains(all, "OTHER") ||
		d["details_left_out"] != "" {
		t.Errorf("an entry of long lists says %v", d)
	}
	block2 := block(true, 1)
	block2.AllowIdentified, block2.RequireTls, block2.Find = false, false, true
	change(&v1.DimseReceiver{QueryRetrieve: block2, Worklist: &v1.ModalityWorklist{Find: true, Mpps: true, Callers: worklist(1).Callers}}, "dimse.query_retrieve", "dimse.worklist")
	if d := last("UpdateReceiver"); !strings.Contains(d["qr_block_after"], "find=true") || d["worklist_block_before"] != "find=true mpps=false require_tls=false" ||
		d["worklist_block_after"] != "find=true mpps=true require_tls=false" {
		t.Errorf("a change of what the blocks turn on says %v", d)
	}
}

// TestWhatABlockTurnsOnIsAlwaysInTheEntry guards the switches of a receiver's
// two blocks against the room long lists take: a block opened to identified
// data beside twelve storing callers, both blocks of sixty callers changed with
// other fields, and a receiver added with a hundred callers and a worklist.
func TestWhatABlockTurnsOnIsAlwaysInTheEntry(t *testing.T) {
	t.Parallel()
	f := newSenderFixture(t)
	mustCall[*v1.CreateStorageResponse](t, "add storage", createStorage("lab1", dirStorage("main", "fast", "mri"))(f.as(local)))
	mustCall[*v1.CreateSenderResponse](t, "add a marked sender", createSender("lab1", marked("viewer"))(f.as(local)))
	rules := func(title string, n int) []*v1.CallerRule {
		var out []*v1.CallerRule
		for i := range n {
			out = append(out, &v1.CallerRule{CallingAeTitle: fmt.Sprintf("%s%03d", title, i), AddressRange: "10.20.0.0/24"})
		}
		return out
	}
	block := func(identified bool, n int) *v1.QueryRetrieve {
		return &v1.QueryRetrieve{Find: true, Move: true, StudyRoot: true, Destinations: []string{"viewer"}, AllowIdentified: identified, Callers: rules("VIEWER", n)}
	}
	worklist := func(n int) *v1.ModalityWorklist {
		w := &v1.ModalityWorklist{Find: true, Mpps: true}
		for _, r := range rules("CT", n) {
			w.Callers = append(w.Callers, &v1.WorklistCaller{Rule: r})
		}
		return w
	}
	says := func(when, method string, want map[string]string, present ...string) {
		t.Helper()
		for _, e := range f.tenantLog("lab1") { // newest first
			if e.Method != "/nopacs.v1.ReceiverService/"+method || e.Outcome != master.OutcomeDone {
				continue
			}
			for k, v := range want {
				if !strings.Contains(e.Details[k], v) {
					t.Errorf("%s: %s is %q, want it to say %q", when, k, e.Details[k], v)
				}
			}
			for _, k := range present {
				if e.Details[k] == "" {
					t.Errorf("%s: the entry lacks %s", when, k)
				}
			}
			if n := e.Details["details_left_out"]; n != "" {
				t.Errorf("%s: %s details were left out", when, n)
			}
			return
		}
		t.Fatalf("%s: no entry", when)
	}
	change := func(dm *v1.DimseReceiver, paths ...string) {
		t.Helper()
		mustCall[*v1.UpdateReceiverResponse](t, "change", call(f.as(local).receivers.UpdateReceiver, &v1.UpdateReceiverRequest{Tenant: "lab1",
			Receiver: &v1.Receiver{Name: "scanner1", MaxFileBytes: 1 << 30, Type: &v1.Receiver_Dimse{Dimse: dm}}, UpdateMask: mask(paths...)}))
	}
	storing := func(n int) *v1.DimseReceiver_AllowedCallers {
		return &v1.DimseReceiver_AllowedCallers{AllowedCallers: &v1.AllowedCallers{Rules: rules("SCAN", n)}}
	}
	mustCall[*v1.CreateReceiverResponse](t, "add", createReceiver("lab1", receiverWith(func(r *v1.Receiver) {
		r.GetDimse().QueryRetrieve, r.GetDimse().Worklist = block(false, 100), worklist(1)
	}))(f.as(local)))
	says("added with a hundred callers", "CreateReceiver",
		map[string]string{"qr_block_after": "allow_identified=false", "worklist_block_after": "mpps=true", "worklist_callers_after": "CT000"},
		"type", "qr_callers_after_sha256")
	change(&v1.DimseReceiver{QueryRetrieve: block(false, 1)}, "dimse.query_retrieve")
	change(&v1.DimseReceiver{QueryRetrieve: block(true, 1), Callers: storing(12)}, "dimse.query_retrieve", "dimse.allowed_callers")
	says("opened to identified data", "UpdateReceiver",
		map[string]string{"qr_block_before": "allow_identified=false", "qr_block_after": "allow_identified=true"}, "fields_changed_sha256")
	change(&v1.DimseReceiver{QueryRetrieve: block(false, 60), Worklist: worklist(60)}, "dimse.query_retrieve", "dimse.worklist")
	change(&v1.DimseReceiver{QueryRetrieve: block(true, 61), Worklist: worklist(61), AeTitle: "OTHER", Callers: storing(13)},
		"dimse.query_retrieve", "dimse.worklist", "dimse.ae_title", "dimse.allowed_callers", "max_file_bytes")
	says("both blocks and other fields", "UpdateReceiver",
		map[string]string{"qr_block_after": "allow_identified=true", "worklist_block_after": "find=true mpps=true"},
		"qr_callers_before_sha256", "qr_callers_after_sha256", "worklist_callers_before_sha256", "worklist_callers_after_sha256",
		"fields_changed_sha256", "fields_changed_1")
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
