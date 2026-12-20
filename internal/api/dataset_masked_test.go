// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"encoding/base64"
	"fmt"
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestMaskedKeyDatasetTellsNoPlace guards what a masked key could count the
// members hidden from it by: it is given no member's place, in a list or in a
// resolution, and a page token, which anyone who holds it can read, names the
// last member it was answered and not a place; the pages still hold every
// member it may read, once. A plain key is given each place.
func TestMaskedKeyDatasetTellsNoPlace(t *testing.T) {
	t.Parallel()
	f, a, _, clean := mixedSeries(t)
	for i := range 4 {
		a.send(t, "deid1", reUIDOf(t, corpusFile(t, "MR_small.dcm"), header.SOPInstanceUID, byte('1'+i)))
	}
	a.settle(t)
	visible := len(a.held(t, clean))
	if visible < 4 {
		t.Fatalf("the readable series holds %d instances, the test needs pages of them", visible)
	}
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	d := mustCall[*v1.CreateDatasetResponse](t, "create", call(f.as(f.lab1Operator).datasets.CreateDataset,
		&v1.CreateDatasetRequest{Tenant: "lab1", Search: everySeries})).GetDataset()
	if d.GetMembers() != int64(visible)+2 {
		t.Fatalf("the snapshot holds %d members, want %d and 2 hidden", d.GetMembers(), visible)
	}
	for i, m := range membersOf(t, f, f.lab1Reader, d.GetId()) {
		if m.Place == nil || m.GetPlace() != int64(i) {
			t.Errorf("a plain key is given the place %v of member %d", m.Place, i)
		}
	}
	seen := map[string]bool{}
	check := func(what string, m *v1.DatasetMember, token string) {
		t.Helper()
		seen[m.GetSopInstanceUid()] = true
		if m.Place != nil {
			t.Errorf("%s gives a masked key the place %d", what, m.GetPlace())
		}
		if token == "" {
			return
		}
		raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(token, "="))
		if err != nil {
			t.Fatalf("%s: the token %q: %v", what, token, err)
		}
		if !strings.Contains(string(raw), m.GetSopInstanceUid()) {
			t.Errorf("%s: the token %q does not resume after the last member answered, %s", what, raw, m.GetSopInstanceUid())
		}
	}
	for token, pages := "", 0; ; pages++ {
		r := mustCall[*v1.ListDatasetMembersResponse](t, "members", call(f.as(masked).datasets.ListDatasetMembers, &v1.ListDatasetMembersRequest{Tenant: "lab1", Id: d.GetId(), PageSize: 1, PageToken: token}))
		if len(r.GetMembers()) != 1 || pages > visible {
			t.Fatalf("page %d holds %d members", pages, len(r.GetMembers()))
		}
		token = r.GetNextPageToken()
		if check("ListDatasetMembers", r.GetMembers()[0], token); token == "" {
			if pages+1 != visible {
				t.Errorf("a masked key lists %d members, want %d", pages+1, visible)
			}
			break
		}
	}
	if len(seen) != visible {
		t.Errorf("a masked key lists %d members, want %d", len(seen), visible)
	}
	r := mustCall[*v1.ResolveDatasetResponse](t, "resolve", call(f.as(masked).datasets.ResolveDataset, &v1.ResolveDatasetRequest{Tenant: "lab1", Id: d.GetId(), PageSize: 1}))
	check("ResolveDataset", r.GetMembers()[0].GetMember(), r.GetNextPageToken())
}

// TestMaskedKeyDatasetCreateWithholds guards the answer of a create by a
// masked key whose member's study also holds a series archived as received:
// it withholds what a read of the same snapshot does, the digest of lines
// that name that study among it.
func TestMaskedKeyDatasetCreateWithholds(t *testing.T) {
	t.Parallel()
	f, a, _, clean := mixedSeries(t)
	first := a.held(t, clean)[0]
	a.send(t, "scanner1", otherUID(t, otherUID(t, a.bytesOf(t, first), header.SeriesUID), header.SOPInstanceUID))
	a.settle(t)
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleOperator))
	made := mustCall[*v1.CreateDatasetResponse](t, "create", call(f.as(masked).datasets.CreateDataset,
		&v1.CreateDatasetRequest{Tenant: "lab1", Search: everySeries, Description: "model 3"})).GetDataset()
	if got := membersOf(t, f, masked, made.GetId()); len(got) != 1 || got[0].GetStudyUid() != "" {
		t.Fatalf("the snapshot's members are %v, the test needs one whose study is withheld", got)
	}
	read := mustCall[*v1.GetDatasetResponse](t, "get", call(f.as(masked).datasets.GetDataset, &v1.GetDatasetRequest{Tenant: "lab1", Id: made.GetId()})).GetDataset()
	if !read.GetWithheld() || !proto.Equal(made, read) {
		t.Errorf("the create answers %v, a read %v", made, read)
	}
}

// TestMaskedKeyDatasetAfterAMove guards a masked key's read of a member whose
// study was moved to another patient: the id of the patient it was of, which
// the catalog no longer answers for it, is given in no list, and the
// snapshot's digest, of a line that holds it, is withheld. A plain key is
// still given the snapshot as it was made.
func TestMaskedKeyDatasetAfterAMove(t *testing.T) {
	t.Parallel()
	f, a, mixed, clean := mixedSeries(t)
	// The patient has a second study, so that moving the first is no merge.
	second := otherUID(t, otherUID(t, otherUID(t, corpusFile(t, "MR_small.dcm"), header.StudyUID), header.SeriesUID), header.SOPInstanceUID)
	first := a.held(t, clean)[0].SOPInstanceUID
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleOperator))
	d := mustCall[*v1.CreateDatasetResponse](t, "create", call(f.as(masked).datasets.CreateDataset, &v1.CreateDatasetRequest{Tenant: "lab1", Uids: []string{first}})).GetDataset()
	was := membersOf(t, f, masked, d.GetId())
	if len(was) != 1 || was[0].GetPatientId() == "" || d.GetDigest() == "" {
		t.Fatalf("before the move a masked key is given %v of %v", was, d)
	}
	a.send(t, "deid1", second)
	a.settle(t)
	move := &v1.MoveRequest{PatientLabel: clean.Patient, StudyLabel: clean.Study, ToPatientLabel: mixed.Patient, Reason: "filed under the wrong patient", ValidateOnly: true}
	prev := mustCall[*v1.MoveResponse](t, "preview", moveCall(move)(f.as(f.lab1Admin)))
	move.ValidateOnly, move.Confirm = false, prev.GetPreview().GetConfirm()
	made := mustCall[*v1.MoveResponse](t, "move", moveCall(move)(f.as(f.lab1Admin))).GetCorrection()
	f.waitCorrection(t, made.GetId(), func(c *v1.Correction) bool { return c.GetState() == v1.CorrectionState_CORRECTION_STATE_COMMITTED })

	old := was[0].GetPatientId()
	got := membersOf(t, f, masked, d.GetId())
	if len(got) != 1 || strings.Contains(fmt.Sprint(got), old) {
		t.Errorf("after the move a masked key is given %v, with the patient %s it was of", got, old)
	}
	if r := resolved(t, f, masked, d.GetId(), false); len(r.GetMembers()) != 1 || strings.Contains(fmt.Sprint(r), old) {
		t.Errorf("after the move a masked key resolves %v, with the patient %s it was of", r, old)
	}
	if read := mustCall[*v1.GetDatasetResponse](t, "get", call(f.as(masked).datasets.GetDataset, &v1.GetDatasetRequest{Tenant: "lab1", Id: d.GetId()})).GetDataset(); !read.GetWithheld() || read.GetDigest() != "" {
		t.Errorf("after the move a masked key reads %v", read)
	}
	if plain := membersOf(t, f, f.lab1Reader, d.GetId()); len(plain) != 1 || plain[0].GetPatientId() != old {
		t.Errorf("after the move a plain key is given %v, want the patient %s the snapshot names", plain, old)
	}
}

// TestDatasetOfTheMostUIDs guards the bound on the UIDs of one snapshot: as
// many as it allows, each as long as a UID may be, fit the request the server
// reads, in either encoding, and are looked up and not refused for their
// number.
func TestDatasetOfTheMostUIDs(t *testing.T) {
	t.Parallel()
	const mostRead = 4 << 20 // The server's bound on one message, and the fixture's.
	req := &v1.CreateDatasetRequest{Tenant: "lab1", Description: strings.Repeat("d", 256)}
	for i := range tenant.MaxDatasetUIDs {
		req.Uids = append(req.Uids, fmt.Sprintf("2.25.%d%058d", 1, i))
	}
	if n := len(req.GetUids()[0]); n != 64 {
		t.Fatalf("the test's UIDs are of %d characters, want 64", n)
	}
	b, err := proto.Marshal(req)
	if err != nil || len(b) >= mostRead {
		t.Errorf("the request is of %d bytes, %v; the server reads %d", len(b), err, mostRead)
	}
	j, err := protojson.Marshal(req)
	if err != nil || len(j) >= mostRead {
		t.Errorf("the request is of %d bytes in JSON, %v; the server reads %d", len(j), err, mostRead)
	}
	c := newCorrectionArchive(t)
	if o := call(c.as(c.lab1Operator).datasets.CreateDataset, req); o.code() != connect.CodeNotFound {
		t.Errorf("a snapshot of %d UIDs the tenant does not hold: %v", len(req.GetUids()), o.err)
	}
}

// TestPackageOfADatasetGroupsWhatItLacks guards the answers of a package of a
// snapshot: what it lacks is one row for each reason with its count, the same
// in the create, the plan and a later read, so that no number of missing
// instances makes an answer too large to send once the package is stored;
// left-out.txt names each. A masked key's row of what it may not read has no
// count.
func TestPackageOfADatasetGroupsWhatItLacks(t *testing.T) {
	t.Parallel()
	c := newCorrectionArchive(t)
	d := c.snapshot(t, nil)
	c.deletePatient(t, c.other)
	want := "2 instance(s): deleted since the snapshot"
	pk := mustCall[*v1.CreatePackageResponse](t, "export", call(c.as(c.lab1Reader).downloads.CreatePackage, &v1.CreatePackageRequest{Tenant: "lab1", Dataset: d.GetId()}))
	plan := mustCall[*v1.PlanPackageResponse](t, "plan", call(c.as(c.lab1Reader).downloads.PlanPackage, &v1.PlanPackageRequest{Tenant: "lab1", Dataset: d.GetId()}))
	read := mustCall[*v1.GetPackageResponse](t, "get", call(c.as(c.lab1Reader).downloads.GetPackage, &v1.GetPackageRequest{Tenant: "lab1", Id: pk.GetPackage().GetId()}))
	for what, left := range map[string][]*v1.PackageLeftOut{"CreatePackage": pk.GetPackage().GetLeftOut(), "PlanPackage": plan.GetPackage().GetLeftOut(), "GetPackage": read.GetPackage().GetLeftOut()} {
		if len(left) != 1 || left[0].GetReason() != want || left[0].GetReference() != "dataset "+d.GetId() {
			t.Errorf("%s leaves out %v, want one row: %s", what, left, want)
		}
	}
	body := servePackages(t, c.env).get(t, "GET", pk.GetParts()[0].GetUrl(), caller{})
	_, files := tarEntries(t, body.body)
	said, missing := "", 0
	for name, b := range files {
		if strings.HasSuffix(name, "left-out.txt") {
			said = string(b)
		}
	}
	for _, m := range membersOf(t, c.placeFixture, c.lab1Reader, d.GetId()) {
		if strings.Contains(said, m.GetSopInstanceUid()) {
			missing++
		}
	}
	if missing != 2 {
		t.Errorf("left-out.txt names %d of the 2 instances missing: %q", missing, said)
	}

	var rows []tenant.PackageLeftOut
	for i := range 3000 {
		rows = append(rows, tenant.PackageLeftOut{Ref: fmt.Sprintf("2.25.%d", i), Reason: "deleted since the snapshot"},
			tenant.PackageLeftOut{Ref: fmt.Sprintf("2.26.%d", i), Reason: fmt.Sprintf("replaced since the snapshot: revision %d is no longer served", i)})
	}
	rows = append(rows, tenant.PackageLeftOut{Ref: "a/b/c", Reason: "20 instance(s): not for this key"}, tenant.PackageLeftOut{Ref: "a/b/d", Reason: "22 instance(s): not for this key"},
		tenant.PackageLeftOut{Ref: "dataset x", Reason: api.LeftHidden})
	var got []string
	for _, r := range api.GroupLeftOut("x", rows) {
		if r.Ref != "dataset x" || len(r.Reason) > 256 {
			t.Errorf("the row %+v", r)
		}
		n, _, _ := strings.Cut(r.Reason, ": ")
		got = append(got, n)
	}
	if s := strings.Join(got, "|"); s != "3000 instance(s)|3000 instance(s)|42 instance(s)|"+api.LeftHidden {
		t.Errorf("the rows group as %q", s)
	}
}

// TestDatasetAsksAStorageThatAnsweredAnError guards which storage a resolve
// stops asking: one that did not answer is not asked for its other members,
// which are offline as the first; one that answered with an error for one
// file is asked for each of the others, which can be read.
func TestDatasetAsksAStorageThatAnsweredAnError(t *testing.T) {
	t.Parallel()
	members := make([]tenant.DatasetMemberNow, 3)
	for i := range members {
		members[i].State = tenant.DatasetCurrent
		members[i].Instance.Storage = "store"
	}
	for name, k := range map[string]struct {
		err   error
		asked int
		rest  bool // The other members can be read.
	}{
		"an error for one file": {fault.New(fault.Unavailable, "the storage refused the request"), 3, true},
		"no answer":             {fault.Wrap(fault.Unavailable, blob.ErrNoAnswer, "the storage could not be reached"), 1, false},
	} {
		asked := 0
		got := api.AskFiles(members, func(tenant.DatasetMemberNow) (blob.Info, error) {
			if asked++; asked == 1 {
				return blob.Info{}, k.err
			}
			return blob.Info{State: blob.Online}, nil
		})
		if asked != k.asked || got[0] == "" || (got[1] == "") != k.rest || (got[2] == "") != k.rest {
			t.Errorf("%s: %d members asked for, answered %q", name, asked, got)
		}
	}
}
