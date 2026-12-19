// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// snapshot makes a snapshot of every series of lab1 as its operator, with mod
// applied to the request.
func (c *correctionArchive) snapshot(t *testing.T, mod func(*v1.CreateDatasetRequest)) *v1.Dataset {
	t.Helper()
	return mustCall[*v1.CreateDatasetResponse](t, "make a snapshot", c.createDataset(c.lab1Operator, mod)).GetDataset()
}

// createDataset asks for a snapshot of every series of lab1 as by.
func (c *correctionArchive) createDataset(by caller, mod func(*v1.CreateDatasetRequest)) outcome {
	r := &v1.CreateDatasetRequest{Tenant: "lab1", Search: everySeries}
	if mod != nil {
		mod(r)
	}
	return call(c.as(by).datasets.CreateDataset, r)
}

// everySeries is a search every series of the fixtures matches.
const everySeries = `Modality = "MR" or Modality = "CT"`

// resolved resolves a whole snapshot as by.
func resolved(t *testing.T, f *placeFixture, by caller, id string, catalogOnly bool) *v1.ResolveDatasetResponse {
	t.Helper()
	return mustCall[*v1.ResolveDatasetResponse](t, "resolve", call(f.as(by).datasets.ResolveDataset, &v1.ResolveDatasetRequest{Tenant: "lab1", Id: id, CatalogOnly: catalogOnly}))
}

// counted is a resolution's counts as "CURRENT=1 WITHDRAWN=2".
func counted(r *v1.ResolveDatasetResponse) string {
	var out []string
	for _, c := range r.GetCounts() {
		out = append(out, fmt.Sprintf("%s=%d", strings.TrimPrefix(c.GetState().String(), "DATASET_MEMBER_STATE_"), c.GetMembers()))
	}
	return strings.Join(out, " ")
}

// linesOf writes members as the documented lines, from what the contract
// answers alone.
func linesOf(members []*v1.DatasetMember) string {
	var b strings.Builder
	for _, m := range members {
		p := m.GetProfile()
		if p == "" {
			p = "-"
		}
		fmt.Fprintf(&b, "%s\t%d\t%s\t%d\t%s\t%s\t%s\t%s\n", m.GetSha256(), m.GetSize(), m.GetSopInstanceUid(), m.GetRevision(), m.GetSeriesUid(), m.GetStudyUid(), m.GetPatientId(), p)
	}
	return b.String()
}

// membersOf lists a whole snapshot as by.
func membersOf(t *testing.T, f *placeFixture, by caller, id string) []*v1.DatasetMember {
	t.Helper()
	return mustCall[*v1.ListDatasetMembersResponse](t, "members", call(f.as(by).datasets.ListDatasetMembers, &v1.ListDatasetMembersRequest{Tenant: "lab1", Id: id})).GetMembers()
}

// testCreateDataset guards CreateDataset: an operator makes a snapshot whose
// members carry the archived bytes' own checksums and whose digest is that of
// the documented lines; its entry counts and never names; and each request
// that cannot make one is refused with its kind, before anything is stored.
func testCreateDataset(t *testing.T) {
	c := newCorrectionArchive(t)
	type req = v1.CreateDatasetRequest
	for _, k := range []struct {
		name string
		as   caller
		mod  func(*req)
		code connect.Code
		msg  string
	}{
		{"without a key", nobody, nil, connect.CodeUnauthenticated, ""},
		{"without a grant", c.noGrant, nil, connect.CodePermissionDenied, ""},
		{"a reader", c.lab1Reader, nil, connect.CodePermissionDenied, ""},
		{"an admin of another tenant", c.lab2Admin, nil, connect.CodePermissionDenied, ""},
		{"no search and no UID", c.lab1Operator, func(r *req) { r.Search = "" }, connect.CodeInvalidArgument, "search"},
		{"a search that does not parse", c.lab1Operator, func(r *req) { r.Search = "(" }, connect.CodeInvalidArgument, "query"},
		{"a level the contract lacks", c.lab1Operator, func(r *req) { r.Level = 99 }, connect.CodeInvalidArgument, "level"},
		{"a UID that is not one", c.lab1Operator, func(r *req) { r.Uids = []string{"2.25.1", "1.2.x"} }, connect.CodeInvalidArgument, "number 2"},
		{"more UIDs than it takes", c.lab1Operator, func(r *req) { r.Uids = slices.Repeat([]string{"2.25.1"}, tenant.MaxDatasetUIDs+1) }, connect.CodeInvalidArgument, "uids"},
		{"a UID the tenant holds nothing under", c.lab1Operator, func(r *req) { r.Uids = []string{"2.25.1"} }, connect.CodeNotFound, "number 1 of the list"},
		{"a search that finds nothing", c.lab1Operator, func(r *req) { r.Search = `SeriesInstanceUID = "2.25.0"` }, connect.CodeInvalidArgument, ""},
		{"a description with a control character", c.lab1Operator, func(r *req) { r.Description = "a\x00b" }, connect.CodeInvalidArgument, "description"},
		{"a description too long", c.lab1Operator, func(r *req) { r.Description = strings.Repeat("a", 257) }, connect.CodeInvalidArgument, "description"},
	} {
		if o := c.createDataset(k.as, k.mod); o.code() != k.code || !strings.Contains(o.message(), k.msg) {
			t.Errorf("%s: %v, want %v with %q", k.name, o.err, k.code, k.msg)
		}
	}
	list := mustCall[*v1.ListDatasetsResponse](t, "list", call(c.as(c.lab1Reader).datasets.ListDatasets, &v1.ListDatasetsRequest{Tenant: "lab1"}))
	if len(list.GetDatasets()) != 0 {
		t.Fatalf("refused requests stored %v", list.GetDatasets())
	}

	o := c.createDataset(c.lab1Operator, func(r *req) { r.Description = "training set 4" })
	d := mustCall[*v1.CreateDatasetResponse](t, "create", o).GetDataset()
	if d.GetMembers() != 3 || d.GetDescription() != "training set 4" || d.GetCreateTime() == nil || d.GetKeyId() == "" || d.GetMasked() || d.GetWithheld() {
		t.Errorf("the snapshot: %v", d)
	}
	members := membersOf(t, c.placeFixture, c.lab1Reader, d.GetId())
	if sum := sha256.Sum256([]byte(linesOf(members))); hex.EncodeToString(sum[:]) != d.GetDigest() {
		t.Errorf("the digest is %s, the documented lines' %x", d.GetDigest(), sum)
	}
	var total int64
	for _, m := range members {
		_, in := c.a.heldBySOP(t, m.GetSopInstanceUid())
		if sum := sha256.Sum256(c.a.bytesOf(t, in)); hex.EncodeToString(sum[:]) != m.GetSha256() || int64(len(c.a.bytesOf(t, in))) != m.GetSize() {
			t.Errorf("member %s is not its archived bytes' checksum and size", m.GetSopInstanceUid())
		}
		total += m.GetSize()
	}
	if len(members) != 3 || total != d.GetBytes() {
		t.Errorf("%d members of %d bytes, the snapshot says %d of %d", len(members), total, d.GetMembers(), d.GetBytes())
	}
	c.checkAudit(t, "create", o.requestID, wantAudit{log: "lab1", outcome: master.OutcomeDone, tenant: "lab1", object: d.GetId(), details: map[string]string{"members": "3", "uids": "0", "search": "*"}})
	for _, e := range c.tenantLog("lab1") {
		if e.RequestID == o.requestID && strings.Contains(fmt.Sprint(e), "Modality") {
			t.Errorf("the entry holds the search: %+v", e)
		}
	}

	// One patient's study by its UID, together with a search that finds it
	// too, is that study once.
	one := c.snapshot(t, func(r *req) {
		r.Search, r.Uids = "", []string{members[0].GetStudyUid(), members[0].GetSopInstanceUid()}
	})
	for _, m := range membersOf(t, c.placeFixture, c.lab1Reader, one.GetId()) {
		if m.GetStudyUid() != members[0].GetStudyUid() {
			t.Errorf("a snapshot of one study holds an instance of %s", m.GetStudyUid())
		}
	}

	c.setSetting(tenantScope("lab1"), "dataset.members", "2")
	if o := c.createDataset(c.lab1Operator, nil); o.code() != connect.CodeFailedPrecondition || !strings.Contains(o.message(), "3") || !strings.Contains(o.message(), "2") {
		t.Errorf("three members of a bound of two: %v", o.err)
	}
	c.setSetting(tenantScope("lab1"), "dataset.members", "3")
	c.setSetting(tenantScope("lab1"), "dataset.snapshots", "2")
	if o := c.createDataset(c.lab1Operator, nil); o.code() != connect.CodeFailedPrecondition || !strings.Contains(o.message(), "2") {
		t.Errorf("a third snapshot of a bound of two: %v", o.err)
	}
}

// readCases guards what every read and the delete of one snapshot share: the
// role, the id, and a snapshot that is not there or is another tenant's.
func (c *correctionArchive) readCases(t *testing.T, id string, ask func(caller, string, string) outcome) {
	t.Helper()
	for _, k := range []struct {
		name       string
		as         caller
		tenant, id string
		code       connect.Code
	}{
		{"without a key", nobody, "lab1", id, connect.CodeUnauthenticated},
		{"without a grant", c.noGrant, "lab1", id, connect.CodePermissionDenied},
		{"an admin of another tenant", c.lab2Admin, "lab1", id, connect.CodePermissionDenied},
		{"another tenant's admin, through its own tenant", c.lab2Admin, "lab2", id, connect.CodeNotFound},
		{"an id that is not one", c.lab1Operator, "lab1", "../x", connect.CodeInvalidArgument},
		{"a snapshot that is not there", c.lab1Operator, "lab1", "nothere", connect.CodeNotFound},
	} {
		if o := ask(k.as, k.tenant, k.id); o.code() != k.code {
			t.Errorf("%s: %v, want code %v", k.name, o.err, k.code)
		}
	}
}

// testGetDataset guards GetDataset: a reader is answered the snapshot as it
// was made, whatever the catalog holds since.
func testGetDataset(t *testing.T) {
	c := newCorrectionArchive(t)
	d := c.snapshot(t, nil)
	get := func(by caller, tenantName, id string) outcome {
		return call(c.as(by).datasets.GetDataset, &v1.GetDatasetRequest{Tenant: tenantName, Id: id})
	}
	c.readCases(t, d.GetId(), get)
	c.deletePatient(t, c.patient)
	o := get(c.lab1Reader, "lab1", d.GetId())
	if got := mustCall[*v1.GetDatasetResponse](t, "get", o).GetDataset(); got.String() != d.String() {
		t.Errorf("after a delete the snapshot is %v, made as %v", got, d)
	}
	c.checkAudit(t, "get", o.requestID, wantAudit{log: "lab1", outcome: master.OutcomeDone, object: d.GetId()})
}

// testListDatasets guards ListDatasets: newest first, in pages, each
// tenant's own alone.
func testListDatasets(t *testing.T) {
	c := newCorrectionArchive(t)
	var want []string
	for range 3 {
		want = append([]string{c.snapshot(t, nil).GetId()}, want...)
	}
	list := func(by caller, r *v1.ListDatasetsRequest) outcome { return call(c.as(by).datasets.ListDatasets, r) }
	if o := list(c.noGrant, &v1.ListDatasetsRequest{Tenant: "lab1"}); o.code() != connect.CodePermissionDenied {
		t.Errorf("without a grant: %v", o.err)
	}
	for name, r := range map[string]*v1.ListDatasetsRequest{"a page too large": {Tenant: "lab1", PageSize: 1001}, "a token not this list's": {Tenant: "lab1", PageToken: "x"}} {
		if o := list(c.lab1Reader, r); o.code() != connect.CodeInvalidArgument {
			t.Errorf("%s: %v", name, o.err)
		}
	}
	var got []string
	for token := ""; ; {
		p := mustCall[*v1.ListDatasetsResponse](t, "a page", list(c.lab1Reader, &v1.ListDatasetsRequest{Tenant: "lab1", PageSize: 2, PageToken: token}))
		for _, d := range p.GetDatasets() {
			got = append(got, d.GetId())
		}
		if token = p.GetNextPageToken(); token == "" {
			break
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("listed %v, want %v", got, want)
	}
	if p := mustCall[*v1.ListDatasetsResponse](t, "lab2's", list(c.lab2Admin, &v1.ListDatasetsRequest{Tenant: "lab2"})); len(p.GetDatasets()) != 0 {
		t.Errorf("another tenant lists %v", p.GetDatasets())
	}
}

// testListDatasetMembers guards ListDatasetMembers: the members as they were,
// in the order of their SOP Instance UIDs, in pages.
func testListDatasetMembers(t *testing.T) {
	c := newCorrectionArchive(t)
	d := c.snapshot(t, nil)
	c.readCases(t, d.GetId(), func(by caller, tenantName, id string) outcome {
		return call(c.as(by).datasets.ListDatasetMembers, &v1.ListDatasetMembersRequest{Tenant: tenantName, Id: id})
	})
	whole := membersOf(t, c.placeFixture, c.lab1Reader, d.GetId())
	c.deletePatient(t, c.patient)
	var paged []*v1.DatasetMember
	for token := ""; ; {
		p := mustCall[*v1.ListDatasetMembersResponse](t, "a page", call(c.as(c.lab1Reader).datasets.ListDatasetMembers, &v1.ListDatasetMembersRequest{Tenant: "lab1", Id: d.GetId(), PageSize: 2, PageToken: token}))
		paged = append(paged, p.GetMembers()...)
		if token = p.GetNextPageToken(); token == "" {
			break
		}
	}
	if linesOf(paged) != linesOf(whole) || len(whole) != 3 {
		t.Errorf("in pages, after a delete:\n%swant\n%s", linesOf(paged), linesOf(whole))
	}
	if !slices.IsSortedFunc(whole, func(a, b *v1.DatasetMember) int { return strings.Compare(a.GetSopInstanceUid(), b.GetSopInstanceUid()) }) {
		t.Errorf("the members are not in the order of their UIDs: %v", whole)
	}
}

// testResolveDataset guards ResolveDataset: each member is answered as what
// became of it, a replaced one with the revision served now and never that
// revision's bytes' checksum, and one whose file the storage lost as offline.
func testResolveDataset(t *testing.T) {
	c := newCorrectionArchive(t)
	d := c.snapshot(t, nil)
	c.readCases(t, d.GetId(), func(by caller, tenantName, id string) outcome {
		return call(c.as(by).datasets.ResolveDataset, &v1.ResolveDatasetRequest{Tenant: tenantName, Id: id})
	})
	if got := counted(resolved(t, c.placeFixture, c.lab1Reader, d.GetId(), false)); got != "CURRENT=3" {
		t.Fatalf("at once: %s", got)
	}
	frozen := linesOf(membersOf(t, c.placeFixture, c.lab1Reader, d.GetId()))

	edit := &v1.EditRequest{Target: patientTarget(c.patient), Changes: nameChange("Anon^One"), Reason: "name typed wrongly", ValidateOnly: true}
	prev := mustCall[*v1.EditResponse](t, "preview", editCall(edit)(c.as(c.lab1Admin)))
	edit.ValidateOnly, edit.Confirm = false, prev.GetPreview().GetConfirm()
	edited := mustCall[*v1.EditResponse](t, "edit", editCall(edit)(c.as(c.lab1Admin))).GetCorrection().GetId()
	path := c.a.seriesList(t)
	var lost tenant.SeriesInstance
	for _, p := range path {
		if p.Patient == c.other {
			lost = c.a.held(t, p)[0]
		}
	}
	if err := c.a.store.Delete(context.Background(), lost.Key); err != nil {
		t.Fatal(err)
	}
	o := call(c.as(c.lab1Reader).datasets.ResolveDataset, &v1.ResolveDatasetRequest{Tenant: "lab1", Id: d.GetId()})
	r := mustCall[*v1.ResolveDatasetResponse](t, "resolve", o)
	if got := counted(r); got != "CURRENT=1 SUPERSEDED=1 OFFLINE=1" {
		t.Errorf("after an edit and a lost file: %s", got)
	}
	var members []*v1.DatasetMember
	for _, m := range r.GetMembers() {
		members = append(members, m.GetMember())
		switch m.GetState() {
		case v1.DatasetMemberState_DATASET_MEMBER_STATE_SUPERSEDED:
			if m.GetMember().GetRevision() != 1 || m.GetCurrentRevision() != 2 || m.GetCorrection() != edited {
				t.Errorf("the edited member: %v, want revision 2 by %s", m, edited)
			}
		case v1.DatasetMemberState_DATASET_MEMBER_STATE_OFFLINE:
			if m.GetMember().GetSopInstanceUid() != lost.SOPInstanceUID || !strings.Contains(m.GetDetail(), "missing") {
				t.Errorf("the lost member: %v", m)
			}
		}
	}
	if linesOf(members) != frozen {
		t.Errorf("resolved members are\n%sfrozen as\n%s", linesOf(members), frozen)
	}
	c.checkAudit(t, "resolve", o.requestID, wantAudit{log: "lab1", outcome: master.OutcomeDone, object: d.GetId(),
		details: map[string]string{"members": "3", "current": "1", "superseded": "1", "offline": "1"}})
	if got := counted(resolved(t, c.placeFixture, c.lab1Reader, d.GetId(), true)); got != "CURRENT=2 SUPERSEDED=1" {
		t.Errorf("the catalog alone: %s", got)
	}

	gone := c.deletePatient(t, c.other).GetId()
	r = resolved(t, c.placeFixture, c.lab1Reader, d.GetId(), false)
	if got := counted(r); got != "SUPERSEDED=1 WITHDRAWN=2" {
		t.Errorf("after a delete: %s", got)
	}
	for _, m := range r.GetMembers() {
		if m.GetState() == v1.DatasetMemberState_DATASET_MEMBER_STATE_WITHDRAWN && m.GetCorrection() != gone {
			t.Errorf("a deleted member names the correction %q, want %s", m.GetCorrection(), gone)
		}
	}
}

// testDeleteDataset guards DeleteDataset: an operator removes the list and
// its members, and no instance.
func testDeleteDataset(t *testing.T) {
	c := newCorrectionArchive(t)
	d := c.snapshot(t, nil)
	remove := func(by caller, tenantName, id string) outcome {
		return call(c.as(by).datasets.DeleteDataset, &v1.DeleteDatasetRequest{Tenant: tenantName, Id: id})
	}
	c.readCases(t, d.GetId(), remove)
	if o := remove(c.lab1Reader, "lab1", d.GetId()); o.code() != connect.CodePermissionDenied {
		t.Errorf("a reader: %v", o.err)
	}
	o := remove(c.lab1Operator, "lab1", d.GetId())
	mustCall[*v1.DeleteDatasetResponse](t, "delete", o)
	c.checkAudit(t, "delete", o.requestID, wantAudit{log: "lab1", outcome: master.OutcomeDone, object: d.GetId()})
	if o := remove(c.lab1Operator, "lab1", d.GetId()); o.code() != connect.CodeNotFound {
		t.Errorf("again: %v", o.err)
	}
	if o := call(c.as(c.lab1Reader).datasets.ListDatasetMembers, &v1.ListDatasetMembersRequest{Tenant: "lab1", Id: d.GetId()}); o.code() != connect.CodeNotFound {
		t.Errorf("its members are still answered: %v", o.err)
	}
	if !c.patientAnswers(t, c.patient) || !c.patientAnswers(t, c.other) {
		t.Error("deleting a snapshot removed a patient")
	}
}

// TestMaskedKeyDataset guards a masked key's reads of a snapshot a plain
// key made of a series archived partly as received: it is answered no member,
// total, digest or description the catalog withholds from it, in no method,
// the export's list of members among them; and once its one readable member
// is replaced it is no longer given the checksum it was.
func TestMaskedKeyDataset(t *testing.T) {
	t.Parallel()
	f, a, mixed, clean := mixedSeries(t)
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleOperator))
	d := mustCall[*v1.CreateDatasetResponse](t, "create", call(f.as(f.lab1Operator).datasets.CreateDataset,
		&v1.CreateDatasetRequest{Tenant: "lab1", Search: everySeries, Description: "for Mrs Smith"})).GetDataset()
	if d.GetMembers() != 3 {
		t.Fatalf("the snapshot holds %d members, the test needs 3", d.GetMembers())
	}
	ok := a.held(t, clean)[0]
	var hidden []string
	for _, in := range a.held(t, mixed) {
		hidden = append(hidden, in.SOPInstanceUID, a.sha(t, in.Key))
	}
	hidden = append(hidden, d.GetDigest(), "Mrs Smith")
	clear := func(what string, v any) {
		t.Helper()
		for _, h := range hidden {
			if strings.Contains(fmt.Sprint(v), h) {
				t.Errorf("%s gives a masked key %q: %v", what, h, v)
			}
		}
	}
	got := mustCall[*v1.GetDatasetResponse](t, "get", call(f.as(masked).datasets.GetDataset, &v1.GetDatasetRequest{Tenant: "lab1", Id: d.GetId()})).GetDataset()
	if clear("GetDataset", got); !got.GetWithheld() || got.GetMembers() != 0 || got.GetBytes() != 0 {
		t.Errorf("a masked key is told the totals: %v", got)
	}
	list := mustCall[*v1.ListDatasetsResponse](t, "list", call(f.as(masked).datasets.ListDatasets, &v1.ListDatasetsRequest{Tenant: "lab1"}))
	if clear("ListDatasets", list); len(list.GetDatasets()) != 1 || list.GetDatasets()[0].GetMembers() != 0 {
		t.Errorf("a masked key lists %v", list)
	}
	members := membersOf(t, f, masked, d.GetId())
	if clear("ListDatasetMembers", members); len(members) != 1 || members[0].GetSopInstanceUid() != ok.SOPInstanceUID || members[0].GetSha256() != a.sha(t, ok.Key) {
		t.Errorf("a masked key lists the members %v, want the one it may read", members)
	}
	r := resolved(t, f, masked, d.GetId(), false)
	if clear("ResolveDataset", r); counted(r) != "CURRENT=1" {
		t.Errorf("a masked key resolves %v", r)
	}
	pk := mustCall[*v1.CreatePackageResponse](t, "export", call(f.as(masked).downloads.CreatePackage, &v1.CreatePackageRequest{Tenant: "lab1", Dataset: d.GetId(), Layout: v1.PackageLayout_PACKAGE_LAYOUT_BAGIT}))
	if clear("CreatePackage", pk); pk.GetPackage().GetFiles() != 1 || len(pk.GetPackage().GetLeftOut()) != 1 {
		t.Errorf("a masked key's export: %v", pk)
	}
	body := servePackages(t, f.env).get(t, http.MethodGet, pk.GetParts()[0].GetUrl(), caller{})
	if body.status != http.StatusOK {
		t.Fatalf("a masked key's export: %d", body.status)
	}
	_, files := tarEntries(t, body.body)
	for name, b := range files {
		if !strings.HasSuffix(name, ".dcm") {
			clear(name, string(b))
		}
	}

	// A masked key's own snapshot holds what it may read and no more.
	own := mustCall[*v1.CreateDatasetResponse](t, "create, masked", call(f.as(masked).datasets.CreateDataset, &v1.CreateDatasetRequest{Tenant: "lab1", Search: everySeries})).GetDataset()
	if own.GetMembers() != 1 || !own.GetMasked() {
		t.Errorf("a masked key's snapshot: %v", own)
	}

	edit := &v1.EditRequest{Target: patientTarget(clean.Patient), Changes: nameChange("Anon^One"), Reason: "name typed wrongly", ValidateOnly: true}
	prev := mustCall[*v1.EditResponse](t, "preview", editCall(edit)(f.as(f.lab1Admin)))
	edit.ValidateOnly, edit.Confirm = false, prev.GetPreview().GetConfirm()
	mustCall[*v1.EditResponse](t, "edit", editCall(edit)(f.as(f.lab1Admin)))
	for _, m := range resolved(t, f, masked, own.GetId(), false).GetMembers() {
		if m.GetState() != v1.DatasetMemberState_DATASET_MEMBER_STATE_SUPERSEDED || m.GetMember().GetSha256() != "" || m.GetMember().GetSize() != 0 || m.GetCorrection() != "" {
			t.Errorf("a masked key is answered a replaced member as %v", m)
		}
	}
}

// TestExportOfADataset guards a package of a snapshot: it holds the members'
// own bytes and the list whose SHA-256 is the snapshot's digest; a member
// since replaced or deleted is left out and named with why, in the answer and
// in the bag, and the bytes served in its place now are not in it; and what
// would make the package another set than the snapshot is refused.
func TestExportOfADataset(t *testing.T) {
	t.Parallel()
	c := newCorrectionArchive(t)
	links := servePackages(t, c.env)
	d := c.snapshot(t, nil)
	export := func(mod func(*v1.CreatePackageRequest)) outcome {
		r := &v1.CreatePackageRequest{Tenant: "lab1", Dataset: d.GetId(), Layout: v1.PackageLayout_PACKAGE_LAYOUT_BAGIT}
		if mod != nil {
			mod(r)
		}
		return call(c.as(c.lab1Reader).downloads.CreatePackage, r)
	}
	for _, k := range []struct {
		name string
		mod  func(*v1.CreatePackageRequest)
		code connect.Code
		msg  string
	}{
		{"with a reference", func(r *v1.CreatePackageRequest) { r.References = []string{c.patient} }, connect.CodeInvalidArgument, "dataset"},
		{"with a search", func(r *v1.CreatePackageRequest) { r.Search = everySeries }, connect.CodeInvalidArgument, "dataset"},
		{"with an exclusion", func(r *v1.CreatePackageRequest) { r.Exclude = []string{c.patient} }, connect.CodeInvalidArgument, "dataset"},
		{"converted", func(r *v1.CreatePackageRequest) { r.TransferSyntax = "1.2.840.10008.1.2.1" }, connect.CodeInvalidArgument, "transfer_syntax"},
		{"an id that is not one", func(r *v1.CreatePackageRequest) { r.Dataset = "../x" }, connect.CodeInvalidArgument, "dataset"},
		{"a snapshot that is not there", func(r *v1.CreatePackageRequest) { r.Dataset = "nothere" }, connect.CodeNotFound, ""},
	} {
		if o := export(k.mod); o.code() != k.code || !strings.Contains(o.message(), k.msg) {
			t.Errorf("%s: %v, want %v with %q", k.name, o.err, k.code, k.msg)
		}
	}
	// contents fetches an export and returns its files by their path in it.
	contents := func(pk *v1.CreatePackageResponse) map[string][]byte {
		got := links.get(t, http.MethodGet, pk.GetParts()[0].GetUrl(), caller{})
		if got.status != http.StatusOK {
			t.Fatalf("the export's link: %d", got.status)
		}
		_, files := tarEntries(t, got.body)
		out := map[string][]byte{}
		for name, b := range files {
			out[strings.TrimPrefix(name, pk.GetPackage().GetId()+"/")] = b
		}
		return out
	}
	sums := func(files map[string][]byte) []string {
		var out []string
		for name, b := range files {
			if strings.HasPrefix(name, "data/") {
				s := sha256.Sum256(b)
				out = append(out, hex.EncodeToString(s[:]))
			}
		}
		slices.Sort(out)
		return out
	}
	members := membersOf(t, c.placeFixture, c.lab1Reader, d.GetId())
	var frozen []string
	for _, m := range members {
		frozen = append(frozen, m.GetSha256())
	}
	slices.Sort(frozen)
	o := export(nil)
	whole := mustCall[*v1.CreatePackageResponse](t, "export", o)
	c.checkAudit(t, "export", o.requestID, wantAudit{log: "lab1", outcome: master.OutcomeDone, object: whole.GetPackage().GetId(), details: map[string]string{"dataset": d.GetId(), "files": "3"}})
	files := contents(whole)
	if got := sums(files); !slices.Equal(got, frozen) || len(whole.GetPackage().GetLeftOut()) != 0 {
		t.Errorf("the export's files are %v, frozen %v; left out %v", got, frozen, whole.GetPackage().GetLeftOut())
	}
	if sum := sha256.Sum256(files["dataset-members.txt"]); hex.EncodeToString(sum[:]) != d.GetDigest() || string(files["dataset-members.txt"]) != linesOf(members) {
		t.Errorf("the list in the export is\n%sthe snapshot's digest %s", files["dataset-members.txt"], d.GetDigest())
	}
	if !strings.Contains(string(files["tagmanifest-sha256.txt"]), d.GetDigest()+"  dataset-members.txt") {
		t.Errorf("the tag manifest does not name the list: %s", files["tagmanifest-sha256.txt"])
	}

	edit := &v1.EditRequest{Target: patientTarget(c.patient), Changes: nameChange("Anon^One"), Reason: "name typed wrongly", ValidateOnly: true}
	prev := mustCall[*v1.EditResponse](t, "preview", editCall(edit)(c.as(c.lab1Admin)))
	edit.ValidateOnly, edit.Confirm = false, prev.GetPreview().GetConfirm()
	mustCall[*v1.EditResponse](t, "edit", editCall(edit)(c.as(c.lab1Admin)))
	part := mustCall[*v1.CreatePackageResponse](t, "export after an edit", export(nil))
	files = contents(part)
	left := part.GetPackage().GetLeftOut()
	if got := sums(files); len(got) != 2 || !slices.Contains(frozen, got[0]) || !slices.Contains(frozen, got[1]) {
		t.Errorf("after an edit the export holds %v, frozen %v: the new revision is in the old one's place", got, frozen)
	}
	if len(left) != 1 || left[0].GetReference() != "dataset "+d.GetId() || !strings.HasPrefix(left[0].GetReason(), "1 instance(s): replaced since the snapshot") || !strings.Contains(string(files["left-out.txt"]), "replaced since the snapshot: revision 1 ") {
		t.Errorf("left out %v, the bag says %q", left, files["left-out.txt"])
	}
	if string(files["dataset-members.txt"]) != linesOf(members) {
		t.Errorf("the list in the export changed with the catalog:\n%s", files["dataset-members.txt"])
	}

	c.deletePatient(t, c.other)
	if o := export(nil); o.code() != connect.CodeFailedPrecondition {
		t.Errorf("an export with no member left: %v", o.err)
	}
}
