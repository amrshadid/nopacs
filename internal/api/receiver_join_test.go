// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"strings"
	"testing"

	"connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestReceiverJoinsOnlyWhereItDeidentifies guards join_archived and
// join_unknown: a receiver that de-identifies takes them from a tenant's
// admin and answers them back (join_unknown REFUSE when left unspecified);
// one that archives as received refuses them, added or changed, and a
// receiver that joins cannot be changed to archive as received; and a
// masked key cannot set them, since a joined file keeps UIDs as the archive
// gave them.
func TestReceiverJoinsOnlyWhereItDeidentifies(t *testing.T) {
	t.Parallel()
	f := doorsFixture(t) // "deid" de-identifies with alpha; "plain" archives as received
	update := func(as caller, r *v1.Receiver, paths ...string) outcome {
		return call(f.as(as).receivers.UpdateReceiver, &v1.UpdateReceiverRequest{Tenant: "lab1", Receiver: r, UpdateMask: mask(paths...)})
	}
	mustCall[*v1.UpdateReceiverResponse](t, "join at deid", update(local, &v1.Receiver{Name: "deid", JoinArchived: true}, "join_archived"))
	got := mustCall[*v1.GetReceiverResponse](t, "get deid", call(f.as(local).receivers.GetReceiver, &v1.GetReceiverRequest{Tenant: "lab1", Name: "deid"}))
	if r := got.GetReceiver(); !r.GetJoinArchived() || r.GetJoinUnknown() != v1.JoinUnknown_JOIN_UNKNOWN_REFUSE {
		t.Errorf("deid answers join %v, unknown %v; want true and REFUSE", r.GetJoinArchived(), r.GetJoinUnknown())
	}
	mustCall[*v1.UpdateReceiverResponse](t, "new study at deid", update(local,
		&v1.Receiver{Name: "deid", JoinUnknown: v1.JoinUnknown_JOIN_UNKNOWN_NEW_STUDY}, "join_unknown"))
	if o := update(local, &v1.Receiver{Name: "plain", JoinArchived: true}, "join_archived"); o.code() != connect.CodeFailedPrecondition {
		t.Errorf("join at a receiver that archives as received: %v (%v), want a precondition failure", o.code(), o.err)
	}
	if o := update(local, &v1.Receiver{Name: "deid", Deidentification: &v1.Receiver_AsReceived{AsReceived: &v1.AsReceived{}}},
		"deidentification"); o.code() != connect.CodeFailedPrecondition {
		t.Errorf("a joining receiver changed to archive as received: %v (%v), want a precondition failure", o.code(), o.err)
	}
	r := dimseReceiver("plain2", "main", 11122)
	r.JoinArchived = true
	if o := createReceiver("lab1", r)(f.as(local)); o.code() != connect.CodeFailedPrecondition {
		t.Errorf("a receiver added as received with join: %v (%v), want a precondition failure", o.code(), o.err)
	}
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleAdmin))
	if o := update(masked, &v1.Receiver{Name: "deid", JoinArchived: true}, "join_archived"); o.code() != connect.CodePermissionDenied {
		t.Errorf("a masked key changes join: %v (%v), want permission denied", o.code(), o.err)
	}
}

// TestMaskedKeyIsNeverListedOnAReceiverAsReceived guards the stow receiver
// a masked key uploads through: listing a masked key on a stow receiver that
// archives as received is refused when it is added and when its keys are
// changed, and a stow receiver that lists one cannot be changed to archive
// as received; listed on one that de-identifies, it is taken.
func TestMaskedKeyIsNeverListedOnAReceiverAsReceived(t *testing.T) {
	t.Parallel()
	f := doorsFixture(t)
	_, maskedID := f.maskedKey(f.onTenant("lab1", master.RoleWriter))
	_, plainID := f.key(f.onTenant("lab1", master.RoleWriter))
	stow := func(name string, deid bool, keys ...string) *v1.Receiver {
		r := &v1.Receiver{Name: name, Storage: "main", Enabled: true, Type: &v1.Receiver_Stow{Stow: &v1.StowReceiver{KeyIds: keys}}}
		if deid {
			r.Deidentification = &v1.Receiver_Profile{Profile: &v1.ProfileVersionRef{Name: "alpha", Version: 1}}
		} else {
			r.Deidentification = &v1.Receiver_AsReceived{AsReceived: &v1.AsReceived{}}
		}
		return r
	}
	refused := func(what string, o outcome) {
		t.Helper()
		if o.code() != connect.CodeFailedPrecondition || !strings.Contains(o.message(), "a masked key may upload only through a receiver that de-identifies") {
			t.Errorf("%s: %v (%v), want the masked key's precondition failure", what, o.code(), o.err)
		}
	}
	refused("added as received with a masked key", createReceiver("lab1", stow("web", false, maskedID))(f.as(local)))
	mustCall[*v1.CreateReceiverResponse](t, "add raw", createReceiver("lab1", stow("raw", false, plainID))(f.as(local)))
	refused("a masked key listed on one as received", call(f.as(local).receivers.UpdateReceiver, &v1.UpdateReceiverRequest{
		Tenant: "lab1", Receiver: stow("raw", false, plainID, maskedID), UpdateMask: mask("stow.key_ids")}))
	mustCall[*v1.CreateReceiverResponse](t, "add deid web", createReceiver("lab1", stow("web", true, maskedID))(f.as(local)))
	refused("one listing a masked key changed to as received", call(f.as(local).receivers.UpdateReceiver, &v1.UpdateReceiverRequest{
		Tenant: "lab1", Receiver: stow("web", false), UpdateMask: mask("deidentification")}))
}

// TestMaskedKeyCannotTellAStudyAsReceivedFromAnUnknownOne guards what a
// masked key reads of a result refused at a receiver that joins: a record
// held because its study holds files archived as received reads as one
// whose study the tenant does not hold, in a listing, alone, and under a
// filter by either cause, so neither a record nor a count tells the key's
// holder that the archive keeps a study as sent; a key that is not masked
// reads the true cause.
func TestMaskedKeyCannotTellAStudyAsReceivedFromAnUnknownOne(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	f.receiving(t)
	hold := func(cause string) string {
		id := f.newID()
		q := tenant.QuarantinedFile{ID: id, Reason: tenant.QuarantineJoinRefused, Receiver: "scanner1", Details: map[string]string{"cause": cause},
			Size: 10, SOPClassUID: "1.2.840.10008.5.1.4.1.1.66.4", Incoming: "q/" + id, ContentKept: true, Quarantined: f.now()}
		if _, err := f.pipelineOf("lab1").HoldFiles(ctx, []tenant.QuarantinedFile{q}, nil); err != nil {
			t.Fatal(err)
		}
		return id
	}
	unknown, asReceived := hold(tenant.JoinRefusedStudyUnknown), hold(tenant.JoinRefusedStudyAsReceived)
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleOperator))
	causes := func(c caller, cause string) map[string]string {
		o := call(f.as(c).quarantine.ListQuarantinedFiles, &v1.ListQuarantinedFilesRequest{Tenant: "lab1", Cause: cause})
		if o.err != nil {
			t.Fatalf("listing by %q: %v", cause, o.err)
		}
		out := map[string]string{}
		for _, q := range o.res.(*v1.ListQuarantinedFilesResponse).GetFiles() {
			out[q.GetId()] = q.GetDetails()["cause"]
		}
		return out
	}
	for _, cause := range []string{"", tenant.JoinRefusedStudyUnknown} {
		got := causes(masked, cause)
		if len(got) != 2 || got[unknown] != tenant.JoinRefusedStudyUnknown || got[asReceived] != tenant.JoinRefusedStudyUnknown {
			t.Errorf("a masked key listing by %q reads %v, want both records as %s", cause, got, tenant.JoinRefusedStudyUnknown)
		}
	}
	if got := causes(masked, tenant.JoinRefusedStudyAsReceived); len(got) != 0 {
		t.Errorf("a masked key listing by %s reads %v, want none", tenant.JoinRefusedStudyAsReceived, got)
	}
	read := mustCall[*v1.GetQuarantinedFileResponse](t, "get", call(f.as(masked).quarantine.GetQuarantinedFile,
		&v1.GetQuarantinedFileRequest{Tenant: "lab1", Id: asReceived})).GetFile()
	if c := read.GetDetails()["cause"]; c != tenant.JoinRefusedStudyUnknown {
		t.Errorf("a masked key reads the record's cause as %q, want %s", c, tenant.JoinRefusedStudyUnknown)
	}
	if got := causes(f.lab1Reader, tenant.JoinRefusedStudyAsReceived); len(got) != 1 || got[asReceived] != tenant.JoinRefusedStudyAsReceived {
		t.Errorf("a key that is not masked reads %v, want the record of its true cause", got)
	}
}

// TestReceiverThatRetainsUIDsDoesNotJoin guards join_archived beside the
// Retain UIDs option (PS3.15 E.3.9): a profile built on it that still remaps
// the placing UIDs, which a receiver may run, is refused with join_archived,
// when the receiver is added and when either is changed, since it would keep
// every other UID a result holds as sent, of any study; without the join the
// same receiver is taken.
func TestReceiverThatRetainsUIDsDoesNotJoin(t *testing.T) {
	t.Parallel()
	f := doorsFixture(t)
	doc := &v1.ProfileDocument{Bases: []string{profile.AnnexE("basic"), profile.AnnexE("retain-uids")}}
	for _, k := range []string{"StudyInstanceUID", "SeriesInstanceUID", "SOPInstanceUID"} {
		doc.Rules = append(doc.Rules, &v1.ProfileRule{Name: "remap-" + strings.ToLower(k),
			Selector: &v1.ProfileSelector{Kind: &v1.ProfileSelector_Keyword{Keyword: k}},
			Action:   &v1.ProfileAction{Kind: &v1.ProfileAction_Uid{Uid: &v1.UidAction{}}}})
	}
	storeVersion(t, f.env, "retains", doc)
	retains := func(name string, port int32, join bool) *v1.Receiver {
		r := dimseReceiver(name, "main", port)
		r.Deidentification = &v1.Receiver_Profile{Profile: &v1.ProfileVersionRef{Name: "retains", Version: 1}}
		r.JoinArchived = join
		return r
	}
	refused := func(what string, o outcome) {
		t.Helper()
		if o.code() != connect.CodeFailedPrecondition || !strings.Contains(o.message(), "retains UIDs") {
			t.Errorf("%s: %v (%v), want the refusal of Retain UIDs with the join", what, o.code(), o.err)
		}
	}
	refused("added joining", createReceiver("lab1", retains("r1", 11124, true))(f.as(local)))
	mustCall[*v1.CreateReceiverResponse](t, "added not joining", createReceiver("lab1", retains("r2", 11125, false))(f.as(local)))
	update := func(r *v1.Receiver, paths ...string) outcome {
		return call(f.as(local).receivers.UpdateReceiver, &v1.UpdateReceiverRequest{Tenant: "lab1", Receiver: r, UpdateMask: mask(paths...)})
	}
	refused("join turned on", update(&v1.Receiver{Name: "r2", JoinArchived: true}, "join_archived"))
	mustCall[*v1.UpdateReceiverResponse](t, "join at deid", update(&v1.Receiver{Name: "deid", JoinArchived: true}, "join_archived"))
	refused("the profile changed under the join", update(&v1.Receiver{Name: "deid",
		Deidentification: &v1.Receiver_Profile{Profile: &v1.ProfileVersionRef{Name: "retains", Version: 1}}}, "deidentification"))
}
