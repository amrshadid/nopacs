// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// uploaderFixture is lab1 with a stow receiver "web" that lists an
// uploader's key, a dimse receiver "scanner1", and three receptions: one
// the uploader's request brought files to, with a held file; one at "web"
// another key's request brought; and one at scanner1 no key brought.
type uploaderFixture struct {
	*placeFixture
	up              caller
	upID, otherID   string
	mine, theirs    string
	scanner, heldID string
}

// newUploaderFixture makes an uploaderFixture.
func newUploaderFixture(t *testing.T) *uploaderFixture {
	t.Helper()
	f := &uploaderFixture{placeFixture: newPlaceFixture(t)}
	f.receiving(t)
	f.up, f.upID = f.key(f.onTenant("lab1", master.RoleUploader))
	_, f.otherID = f.key(f.onTenant("lab1", master.RoleWriter))
	web := &v1.Receiver{Name: "web", Storage: "main", Enabled: true, Type: &v1.Receiver_Stow{Stow: &v1.StowReceiver{KeyIds: []string{f.upID, f.otherID}}}}
	mustCall[*v1.CreateReceiverResponse](t, "add web", createReceiver("lab1", web)(f.as(local)))
	_, thirdID := f.key(f.onTenant("lab1", master.RoleWriter))
	other := &v1.Receiver{Name: "web2", Storage: "main", Enabled: true, Type: &v1.Receiver_Stow{Stow: &v1.StowReceiver{KeyIds: []string{thirdID}}}}
	mustCall[*v1.CreateReceiverResponse](t, "add web2", createReceiver("lab1", other)(f.as(local)))
	f.mine = f.reception(t, "web", "2.25.71", f.upID)
	f.theirs = f.reception(t, "web", "2.25.72", f.otherID)
	f.scanner = f.failedReception(t, "scanner1", "2.25.73")
	f.heldID = f.newID()
	q := tenant.QuarantinedFile{
		ID: f.heldID, Reason: tenant.QuarantineBadLabel, Receiver: "web", ReceptionID: f.mine,
		Details: map[string]string{"label": "patient", "attribute": "PatientID", "fault": "missing"},
		Caller:  tenant.Caller{Address: "10.20.0.31:50288", KeyID: f.upID},
		Size:    100, SHA256: tenant.SHA256{9},
		SOPClassUID: "1.2.840.10008.5.1.4.1.1.4", SOPInstanceUID: "2.25.71.9", StudyUID: "2.25.71", SeriesUID: "2.25.71.1",
		TransferSyntaxUID: "1.2.840.10008.1.2.1", Incoming: "q/" + f.heldID, ContentKept: true, Quarantined: f.now(),
	}
	if _, err := f.pipelineOf("lab1").HoldFiles(ctx, []tenant.QuarantinedFile{q}, nil); err != nil {
		t.Fatal(err)
	}
	return f
}

// reception opens a reception of study at receiver in lab1 and records one
// file a request made with the key keyID brought, and returns its id.
func (f *uploaderFixture) reception(t *testing.T, receiver, study, keyID string) string {
	t.Helper()
	p := f.pipelineOf("lab1")
	r, _, err := p.OpenReception(ctx, receiver, study, f.newID(), f.now())
	if err != nil {
		t.Fatal(err)
	}
	file := tenant.ReceivedFile{ReceptionID: r.ID, SOPInstanceUID: study + ".1", SeriesUID: study + ".2", StudyUID: study,
		SOPClassUID: "1.2.840.10008.5.1.4.1.1.4", TransferSyntaxUID: "1.2.840.10008.1.2.1", Size: 100,
		SHA256: tenant.SHA256{1}, Incoming: r.ID + "/f1.dcm", Caller: tenant.Caller{Address: "192.0.2.7:51234", KeyID: keyID}}
	if _, err := p.AddReceivedFiles(ctx, []tenant.ReceivedFile{file}, f.now(), nil); err != nil {
		t.Fatal(err)
	}
	return r.ID
}

// TestUploaderReadsOnlyItsOwnReceptions guards what an uploader is told of
// receptions: ListReceptions answers only those its key's requests made,
// whatever key_id or receiver the request names, each with only the fields
// Reception says an uploader is told (no storage, label, arrival, calling title or other key); GetReception
// of its own answers the reception and the per-reason count of its held
// files, nothing of the quarantine record (no UID, label, address or
// detail) and no series or arrivals; another's reception, a key's or
// none's, is not found with the message of an unknown id. A reader sees
// all three, and is told the same counts.
func TestUploaderReadsOnlyItsOwnReceptions(t *testing.T) {
	t.Parallel()
	f := newUploaderFixture(t)
	list := func(req *v1.ListReceptionsRequest) []string {
		t.Helper()
		req.Tenant = "lab1"
		res := mustCall[*v1.ListReceptionsResponse](t, "list", func(c clients) outcome { return call(c.receptions.ListReceptions, req) }(f.as(f.up)))
		var ids []string
		for _, r := range res.GetReceptions() {
			ids = append(ids, r.GetId())
			if r.GetStorage() != "" || r.GetPatientLabel() != "" || r.GetStudyLabel() != "" || r.GetArrival() != 0 || len(r.GetCallingAeTitles()) != 0 || slices.Contains(r.GetKeyIds(), f.otherID) {
				t.Errorf("an uploader's reception holds more than its own: %v", r)
			}
		}
		return ids
	}
	for name, req := range map[string]*v1.ListReceptionsRequest{
		"all":                  {},
		"by its key":           {KeyId: f.upID},
		"by its receiver":      {Receiver: "web"},
		"in progress, by time": {InProgress: true, StartTime: nil},
	} {
		if got := list(req); !slices.Equal(got, []string{f.mine}) {
			t.Errorf("%s: %v, want only %s", name, got, f.mine)
		}
	}
	if got := list(&v1.ListReceptionsRequest{KeyId: f.otherID}); len(got) != 0 {
		t.Errorf("by another key: %v, want none", got)
	}
	if got := list(&v1.ListReceptionsRequest{Receiver: "scanner1"}); len(got) != 0 {
		t.Errorf("by another receiver: %v, want none", got)
	}
	get := func(id string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.receptions.GetReception, &v1.GetReceptionRequest{Tenant: "lab1", Id: id})
		}
	}
	res := mustCall[*v1.GetReceptionResponse](t, "get its own", get(f.mine)(f.as(f.up)))
	held := res.GetQuarantineReasons()
	if len(held) != 1 || held[0].GetReason() != v1.QuarantineReason_QUARANTINE_REASON_BAD_LABEL || held[0].GetFiles() != 1 {
		t.Errorf("its held files: %v, want one bad label", held)
	}
	if len(res.GetSeries()) != 0 || len(res.GetArrivals()) != 0 || res.GetReception().GetStorage() != "" || res.GetReception().GetPatientLabel() != "" {
		t.Errorf("more than an uploader is told: %v", res)
	}
	text := res.String()
	for _, leak := range []string{"2.25.71.9", "2.25.71.1", "PatientID", "patient", "10.20.0.31", f.heldID, f.otherID} {
		if strings.Contains(text, leak) {
			t.Errorf("the answer holds %q of the quarantine record or another key: %s", leak, text)
		}
	}
	for _, id := range []string{f.theirs, f.scanner, "nope"} {
		o := get(id)(f.as(f.up))
		if connect.CodeOf(o.err) != connect.CodeNotFound || !strings.Contains(o.err.Error(), "the tenant has no reception with this id") {
			t.Errorf("another reception %s: %v, want not found", id, o.err)
		}
	}
	reader, _ := f.key(f.onTenant("lab1", master.RoleReader))
	all := mustCall[*v1.ListReceptionsResponse](t, "reader", func(c clients) outcome {
		return call(c.receptions.ListReceptions, &v1.ListReceptionsRequest{Tenant: "lab1"})
	}(f.as(reader)))
	if len(all.GetReceptions()) != 3 {
		t.Errorf("a reader lists %d receptions, want 3", len(all.GetReceptions()))
	}
	if r := mustCall[*v1.GetReceptionResponse](t, "reader get", get(f.mine)(f.as(reader))); len(r.GetQuarantineReasons()) != 1 {
		t.Errorf("a reader's counts: %v", r.GetQuarantineReasons())
	}
	// Refused outright: the study filter is operator's, and every read of
	// the archive is no uploader's.
	o := call(f.as(f.up).receptions.ListReceptions, &v1.ListReceptionsRequest{Tenant: "lab1", StudyInstanceUid: "2.25.71"})
	if connect.CodeOf(o.err) != connect.CodePermissionDenied {
		t.Errorf("by Study Instance UID: %v, want permission denied", o.err)
	}
	o = call(f.as(f.up).storages.ListStorages, &v1.ListStoragesRequest{Tenant: "lab1"})
	if connect.CodeOf(o.err) != connect.CodePermissionDenied {
		t.Errorf("ListStorages: %v, want permission denied", o.err)
	}
}

// TestUploaderChecksItsKeyWithoutUploading guards the three calls a system
// makes to check an uploader's key before it stores anything: WhoAmI
// answers the key and its uploader grant; ListReceivers answers, in one
// page, only the stow receivers that list it, with their health; and
// GetReceiver answers such a receiver with its health and only what
// Receiver says an uploader is told, whether it takes given labels among it,
// so a program can say why labels would be refused, while a receiver that does not list
// it, of any type, is not found with the message of an unknown name.
func TestUploaderChecksItsKeyWithoutUploading(t *testing.T) {
	t.Parallel()
	f := newUploaderFixture(t)
	if o := call(f.as(local).receivers.UpdateReceiver, &v1.UpdateReceiverRequest{Tenant: "lab1", Receiver: &v1.Receiver{Name: "web", AcceptGivenLabels: true},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"accept_given_labels"}}}); o.err != nil {
		t.Fatal(o.err)
	}
	who := mustCall[*v1.WhoAmIResponse](t, "WhoAmI", func(c clients) outcome { return call(c.access.WhoAmI, &v1.WhoAmIRequest{}) }(f.as(f.up)))
	if g := who.GetPrincipal().GetGrants(); who.GetPrincipal().GetKey().GetId() != f.upID || len(g) != 1 || g[0].GetRole() != v1.Role_ROLE_UPLOADER {
		t.Errorf("WhoAmI: %v", who.GetPrincipal())
	}
	ls := mustCall[*v1.ListReceiversResponse](t, "ListReceivers", func(c clients) outcome {
		return call(c.receivers.ListReceivers, &v1.ListReceiversRequest{Tenant: "lab1"})
	}(f.as(f.up)))
	if rs := ls.GetReceivers(); len(rs) != 1 || rs[0].GetName() != "web" || rs[0].GetHealth() == nil || ls.GetNextPageToken() != "" {
		t.Fatalf("ListReceivers: %v", ls)
	}
	get := func(name string) outcome {
		return call(f.as(f.up).receivers.GetReceiver, &v1.GetReceiverRequest{Tenant: "lab1", Name: name})
	}
	o := get("web")
	if o.err != nil {
		t.Fatal(o.err)
	}
	r := o.res.(*v1.GetReceiverResponse).GetReceiver()
	if r.GetHealth() == nil || !r.GetEnabled() || r.GetStorage() != "" || !slices.Equal(r.GetStow().GetKeyIds(), []string{f.upID}) || r.GetAsReceived() == nil {
		t.Errorf("GetReceiver web: %v", r)
	}
	if !r.GetAcceptGivenLabels() {
		t.Error("the uploader is not told that the receiver takes given labels")
	}
	for _, name := range []string{"web2", "scanner1", "nope"} {
		if o := get(name); connect.CodeOf(o.err) != connect.CodeNotFound || !strings.Contains(o.err.Error(), "the tenant has no receiver with this name") {
			t.Errorf("GetReceiver %s: %v, want not found", name, o.err)
		}
	}
}

// TestRotatedUploaderFollowsWhatItsPredecessorMade guards a rotation: the
// key an uploader's key is rotated to lists and reads the receptions the
// rotated key's requests made, by key_id of the rotated key too, and still
// reads the receiver that lists the rotated key.
func TestRotatedUploaderFollowsWhatItsPredecessorMade(t *testing.T) {
	t.Parallel()
	f := newUploaderFixture(t)
	rot := mustCall[*v1.RotateKeyResponse](t, "rotate", func(c clients) outcome {
		return call(c.access.RotateKey, &v1.RotateKeyRequest{Id: f.upID, Overlap: durationpb.New(time.Hour)})
	}(f.as(f.up)))
	next := caller{key: rot.GetSecret()}
	for _, keyID := range []string{"", f.upID} {
		res := mustCall[*v1.ListReceptionsResponse](t, "list", func(c clients) outcome {
			return call(c.receptions.ListReceptions, &v1.ListReceptionsRequest{Tenant: "lab1", KeyId: keyID})
		}(f.as(next)))
		if rs := res.GetReceptions(); len(rs) != 1 || rs[0].GetId() != f.mine {
			t.Errorf("the successor lists, key_id %q: %v", keyID, rs)
		}
	}
	if o := call(f.as(next).receptions.GetReception, &v1.GetReceptionRequest{Tenant: "lab1", Id: f.mine}); o.err != nil {
		t.Errorf("the successor reads the reception: %v", o.err)
	}
	if o := call(f.as(next).receivers.GetReceiver, &v1.GetReceiverRequest{Tenant: "lab1", Name: "web"}); o.err != nil {
		t.Errorf("the successor reads the receiver: %v", o.err)
	}
}

// TestUploaderStoreAnswerHasNoRetrieveURL guards the store answer of an
// uploader (PS3.18 10.5.3): it says what was stored, by SOP Instance UID,
// without Retrieve URL (0008,1190), which names a resource of the archive
// it may not read; a writer storing through the same receiver is answered
// the URL.
func TestUploaderStoreAnswerHasNoRetrieveURL(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.tenant("lab1")
	writer, writerID := e.key(e.onTenant("lab1", master.RoleWriter))
	up, upID := e.key(e.onTenant("lab1", master.RoleUploader))
	s := serveSTOW(t, e, writerID, upID)
	status, body := s.post(t, writer, "studies", "ct5n-2062.dcm")
	if status != http.StatusOK || !strings.Contains(body, `"00081190"`) {
		t.Fatalf("a writer: %d %s", status, body)
	}
	status, body = s.post(t, up, "studies", "ct5n-2062.dcm")
	if status != http.StatusOK || !strings.Contains(body, `"00081199"`) || strings.Contains(body, `"00081190"`) || strings.Contains(body, "/studies/") {
		t.Errorf("an uploader: %d %s", status, body)
	}
}

// TestUploaderListsItsTenantByNameAndState guards ListTenants for an
// uploader: the tenant it holds the role on is listed with its name and
// state only, no database type, time or count, and no other tenant; a
// reader of the same tenant is told the whole tenant.
func TestUploaderListsItsTenantByNameAndState(t *testing.T) {
	t.Parallel()
	f := newUploaderFixture(t)
	res := mustCall[*v1.ListTenantsResponse](t, "ListTenants", func(c clients) outcome { return call(c.tenants.ListTenants, &v1.ListTenantsRequest{}) }(f.as(f.up)))
	want := &v1.Tenant{Name: "lab1", State: v1.TenantState_TENANT_STATE_READY}
	if ts := res.GetTenants(); len(ts) != 1 || !proto.Equal(ts[0], want) {
		t.Errorf("an uploader's tenants: %v, want only %v", ts, want)
	}
	reader, _ := f.key(f.onTenant("lab1", master.RoleReader))
	res = mustCall[*v1.ListTenantsResponse](t, "ListTenants", func(c clients) outcome { return call(c.tenants.ListTenants, &v1.ListTenantsRequest{}) }(f.as(reader)))
	if ts := res.GetTenants(); len(ts) != 1 || ts[0].GetDatabaseType() == v1.DatabaseType_DATABASE_TYPE_UNSPECIFIED {
		t.Errorf("a reader's tenants: %v", ts)
	}
}
