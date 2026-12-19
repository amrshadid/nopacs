// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	connect "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/durationpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// linkFixture is the web fixture with two of lab1's studies picked: a, which
// the tests' links open, and b, which no link opens.
type linkFixture struct {
	*webFixture
	a, b linkStudy
}

// linkStudy is a study of the fixture: its labels as patient/study, its
// stable id, its patient's label, and the UIDs of one instance of it.
type linkStudy struct {
	ref, id, patient string
	uids
}

// newLinkFixture archives the corpus files lab1's web tests share and picks
// two studies of them that hold pixel data.
func newLinkFixture(t *testing.T) *linkFixture {
	t.Helper()
	w := newWebFixture(t)
	w.f.setSetting(tenantScope("lab1"), "study-link.enabled", "true")
	f := &linkFixture{webFixture: w}
	f.a = f.study(t, uidsOfFile(t, corpusFile(t, "MR_small.dcm")))
	f.b = f.study(t, uidsOfFile(t, corpusFile(t, "ct5n-2062.dcm")))
	if f.a.studyUID == f.b.studyUID || f.a.patient == f.b.patient {
		t.Fatal("the two studies are one study or one patient's")
	}
	return f
}

// study returns the fixture's study that holds the instance of u.
func (f *linkFixture) study(t *testing.T, u uids) linkStudy {
	t.Helper()
	labels, err := f.webFixture.a.p.CatalogLabels(ctx, u.studyUID, nil)
	if err != nil || labels.Study == nil {
		t.Fatalf("the study %s: %v", u.studyUID, err)
	}
	s, err := f.webFixture.a.p.CatalogStudy(ctx, labels.Study.PatientLabel, labels.Study.StudyLabel)
	if err != nil {
		t.Fatal(err)
	}
	return linkStudy{ref: s.PatientLabel + "/" + s.Label, id: s.ID, patient: s.PatientLabel, uids: u}
}

// link makes a link to a as c, with mod applied to the request.
func (f *linkFixture) link(c caller, mod func(*v1.CreateStudyLinkRequest)) outcome {
	r := &v1.CreateStudyLinkRequest{Tenant: "lab1", Study: f.a.ref}
	if mod != nil {
		mod(r)
	}
	return call(f.f.as(c).studyLinks.CreateStudyLink, r)
}

// made makes a link to a as the tenant's reader and fails the test if it is
// refused.
func (f *linkFixture) made(t *testing.T, mod func(*v1.CreateStudyLinkRequest)) *v1.CreateStudyLinkResponse {
	t.Helper()
	return mustCall[*v1.CreateStudyLinkResponse](t, "make a link", f.link(f.f.lab1Reader, mod))
}

// revoke revokes a link as the tenant's reader.
func (f *linkFixture) revoke(t *testing.T, id string) {
	t.Helper()
	mustCall[*v1.RevokeStudyLinkResponse](t, "revoke", call(f.f.as(f.f.lab1Reader).studyLinks.RevokeStudyLink, &v1.RevokeStudyLinkRequest{Tenant: "lab1", Id: id}))
}

// events returns the types of lab1's events about study links, oldest first,
// and fails when one holds anything but the link's id.
func (f *linkFixture) events(t *testing.T, secrets ...string) []tenant.EventType {
	t.Helper()
	page, err := f.webFixture.a.p.(tenant.Events).ReadEvents(ctx, "", tenant.StudyLinkEventTypes(), tenant.MaxEventPage)
	if err != nil {
		t.Fatal(err)
	}
	var out []tenant.EventType
	for _, e := range page.Events {
		out = append(out, e.Payload.EventType())
		for _, s := range secrets {
			if strings.Contains(fmt.Sprintf("%+v", e), s) {
				t.Errorf("a link's event holds %q: %+v", s, e)
			}
		}
	}
	return out
}

// testCreateStudyLink guards CreateStudyLink: a reader's key makes a link
// named by labels or by UID, with its token shown once and the two roots that
// take it; the tenant's log and events hold the link's id, never the token or
// a label; and every request that cannot make one is refused with its kind.
func testCreateStudyLink(t *testing.T) {
	f := newLinkFixture(t)
	type req = v1.CreateStudyLinkRequest
	for _, c := range []struct {
		name string
		as   caller
		mod  func(*req)
		code connect.Code
		msg  string
	}{
		{"without a key", nobody, nil, connect.CodeUnauthenticated, ""},
		{"without a grant", f.f.noGrant, nil, connect.CodePermissionDenied, ""},
		{"a grant on another tenant", f.f.lab2Admin, nil, connect.CodePermissionDenied, ""},
		{"the local operator holds no key to revoke", local, nil, connect.CodeFailedPrecondition, "key"},
		{"no study", f.f.lab1Reader, func(r *req) { r.Study = "" }, connect.CodeInvalidArgument, "study"},
		{"a study named twice", f.f.lab1Reader, func(r *req) { r.StudyUid = f.a.studyUID }, connect.CodeInvalidArgument, "study"},
		{"a study that is not labels", f.f.lab1Reader, func(r *req) { r.Study = "Smith^John/x" }, connect.CodeInvalidArgument, "study"},
		{"a patient alone", f.f.lab1Reader, func(r *req) { r.Study = f.a.patient }, connect.CodeInvalidArgument, "study"},
		{"a series", f.f.lab1Reader, func(r *req) { r.Study = f.a.ref + "/x" }, connect.CodeInvalidArgument, "study"},
		{"a UID that is not one", f.f.lab1Reader, func(r *req) { r.Study, r.StudyUid = "", "1.2.x" }, connect.CodeInvalidArgument, "study_uid"},
		{"a study that is not there", f.f.lab1Reader, func(r *req) { r.Study = f.a.patient + "/nothere" }, connect.CodeNotFound, "no such study"},
		{"a UID that is not there", f.f.lab1Reader, func(r *req) { r.Study, r.StudyUid = "", "2.25.1" }, connect.CodeNotFound, "no such study"},
		{"a lifetime under a minute", f.f.lab1Reader, func(r *req) { r.Lifetime = durationpb.New(time.Second) }, connect.CodeInvalidArgument, "lifetime"},
		{"a negative lifetime", f.f.lab1Reader, func(r *req) { r.Lifetime = durationpb.New(-time.Hour) }, connect.CodeInvalidArgument, "lifetime"},
		{"a lifetime over the setting", f.f.lab1Reader, func(r *req) { r.Lifetime = durationpb.New(8 * 24 * time.Hour) }, connect.CodeInvalidArgument, "lifetime"},
		{"a description with a control character", f.f.lab1Reader, func(r *req) { r.Description = "a\x00b" }, connect.CodeInvalidArgument, "description"},
		{"a description too long", f.f.lab1Reader, func(r *req) { r.Description = strings.Repeat("a", 257) }, connect.CodeInvalidArgument, "description"},
	} {
		o := f.link(c.as, c.mod)
		if o.code() != c.code || !strings.Contains(o.message(), c.msg) {
			t.Errorf("%s: %v, want %v with %q", c.name, o.err, c.code, c.msg)
		}
	}
	if got := f.events(t); len(got) != 0 {
		t.Fatalf("refused requests wrote the events %v", got)
	}

	o := f.link(f.f.lab1Reader, func(r *req) { r.Description = "for a second opinion" })
	res := mustCall[*v1.CreateStudyLinkResponse](t, "by labels", o)
	l := res.GetLink()
	if l.GetId() == "" || l.GetState() != v1.StudyLinkState_STUDY_LINK_STATE_OPEN || l.GetStudy() != f.a.ref || l.GetStudyUid() != f.a.studyUID ||
		l.GetStudyId() != f.a.id || l.GetKeyId() != f.f.lab1ReaderID || l.GetDescription() != "for a second opinion" || l.GetMasked() || l.GetRevokeTime() != nil {
		t.Errorf("the link: %v", l)
	}
	if life := l.GetExpireTime().AsTime().Sub(l.GetCreateTime().AsTime()); life != 7*24*time.Hour {
		t.Errorf("the link lives %v, want the setting's 7 days", life)
	}
	if !api.StudyLinkShaped(res.GetToken()) || res.GetLinkPath() != "/study-links/lab1/"+res.GetToken()+"/dicom-web" || res.GetTenantPath() != "/tenants/lab1/dicom-web" {
		t.Errorf("the token or its roots: %v %v %v", api.StudyLinkShaped(res.GetToken()), res.GetLinkPath(), res.GetTenantPath())
	}
	f.f.checkAudit(t, "create", o.requestID, wantAudit{log: "lab1", outcome: master.OutcomeDone, tenant: "lab1", object: l.GetId(), details: map[string]string{"study_id": f.a.id}})
	for _, en := range f.f.tenantLog("lab1") {
		text := fmt.Sprintf("%+v", en)
		if strings.Contains(text, res.GetToken()) || (en.RequestID == o.requestID && (strings.Contains(text, f.a.ref) || strings.Contains(text, f.a.studyUID))) {
			t.Errorf("an entry of the log holds the token, a label or the study's UID: %+v", en)
		}
	}

	byUID := f.made(t, func(r *req) { r.Study, r.StudyUid, r.Lifetime = "", f.a.studyUID, durationpb.New(time.Minute) })
	if got := byUID.GetLink(); got.GetStudyId() != f.a.id || got.GetExpireTime().AsTime().Sub(got.GetCreateTime().AsTime()) != time.Minute {
		t.Errorf("by UID: %v", got)
	}
	if byUID.GetToken() == res.GetToken() || byUID.GetLink().GetId() == l.GetId() {
		t.Error("two links share a token or an id")
	}
	if got := f.events(t, res.GetToken(), f.a.ref, f.a.studyUID, f.a.id); !slices.Equal(got, []tenant.EventType{tenant.EventStudyLinkMade, tenant.EventStudyLinkMade}) {
		t.Errorf("the events are %v, want two links made", got)
	}

	// The tenant's bounds: the lifetime is the most one may ask, and the
	// default; the open links a key holds.
	f.f.setSetting(tenantScope("lab1"), "study-link.lifetime", "1h")
	if o := f.link(f.f.lab1Reader, func(r *req) { r.Lifetime = durationpb.New(2 * time.Hour) }); o.code() != connect.CodeInvalidArgument {
		t.Errorf("a lifetime over the tenant's: %v", o.err)
	}
	f.f.setSetting(tenantScope("lab1"), "study-link.per-key", "3")
	third := f.made(t, nil)
	if got := third.GetLink(); got.GetExpireTime().AsTime().Sub(got.GetCreateTime().AsTime()) != time.Hour {
		t.Errorf("the default is not the tenant's lifetime: %v", got)
	}
	if o := f.link(f.f.lab1Reader, nil); o.code() != connect.CodeFailedPrecondition || !strings.Contains(o.message(), "study-link.per-key") {
		t.Errorf("a fourth open link of three: %v", o.err)
	}
	f.revoke(t, third.GetLink().GetId())
	f.made(t, nil)
	if o := f.link(f.f.lab1Admin, nil); o.err != nil {
		t.Errorf("another key is held to the first one's links: %v", o.err)
	}
}

// testGetStudyLink guards GetStudyLink: the key that made a link, and an
// admin on the tenant, read it and its state; another key is told it is not
// found; and no answer holds the token or the path that holds it.
func testGetStudyLink(t *testing.T) {
	f := newLinkFixture(t)
	made := f.made(t, nil)
	other, _ := f.f.key(f.f.onTenant("lab1", master.RoleReader))
	get := func(c caller, id string) outcome {
		return call(f.f.as(c).studyLinks.GetStudyLink, &v1.GetStudyLinkRequest{Tenant: "lab1", Id: id})
	}
	for _, c := range []struct {
		name string
		as   caller
		id   string
		code connect.Code
	}{
		{"the key that made it", f.f.lab1Reader, made.GetLink().GetId(), 0}, {"an admin on the tenant", f.f.lab1Admin, made.GetLink().GetId(), 0},
		{"the local operator", local, made.GetLink().GetId(), 0}, {"another reader", other, made.GetLink().GetId(), connect.CodeNotFound},
		{"without a key", nobody, made.GetLink().GetId(), connect.CodeUnauthenticated}, {"without a grant", f.f.noGrant, made.GetLink().GetId(), connect.CodePermissionDenied},
		{"a link that is not there", f.f.lab1Reader, "nothere", connect.CodeNotFound}, {"an id that is not one", f.f.lab1Reader, "../x", connect.CodeInvalidArgument},
	} {
		o := get(c.as, c.id)
		if o.code() != c.code {
			t.Errorf("%s: %v, want code %v", c.name, o.err, c.code)
		}
		if o.err != nil {
			continue
		}
		if l := o.res.(*v1.GetStudyLinkResponse).GetLink(); l.GetStudy() != f.a.ref || l.GetState() != v1.StudyLinkState_STUDY_LINK_STATE_OPEN {
			t.Errorf("%s: %v", c.name, l)
		}
		if strings.Contains(fmt.Sprint(o.res), made.GetToken()) {
			t.Errorf("%s: the answer holds the token", c.name)
		}
	}
	// Another reader learns no more of a link that is there than of one that
	// is not.
	if there, not := get(other, made.GetLink().GetId()), get(other, "nothere"); there.message() != not.message() {
		t.Errorf("another key's link is told apart: %q and %q", there.message(), not.message())
	}
	state := func() v1.StudyLinkState {
		return mustCall[*v1.GetStudyLinkResponse](t, "get", get(f.f.lab1Reader, made.GetLink().GetId())).GetLink().GetState()
	}
	f.f.advance(8 * 24 * time.Hour)
	if got := state(); got != v1.StudyLinkState_STUDY_LINK_STATE_EXPIRED {
		t.Errorf("a link past its end is %v", got)
	}
	f.revoke(t, made.GetLink().GetId())
	if got := state(); got != v1.StudyLinkState_STUDY_LINK_STATE_REVOKED {
		t.Errorf("a revoked link is %v", got)
	}
}

// testListStudyLinks guards ListStudyLinks: a key lists the links it made, an
// admin all of them, one key's or one study's; one that ended is left out
// unless asked for; paging; and a page token that is not one is refused.
func testListStudyLinks(t *testing.T) {
	f := newLinkFixture(t)
	mine := f.made(t, func(r *v1.CreateStudyLinkRequest) { r.Lifetime = durationpb.New(time.Hour) })
	other, otherID := f.f.key(f.f.onTenant("lab1", master.RoleReader))
	theirs := mustCall[*v1.CreateStudyLinkResponse](t, "another key's", f.link(other, func(r *v1.CreateStudyLinkRequest) { r.Study = f.b.ref }))
	list := func(c caller, r *v1.ListStudyLinksRequest) outcome {
		r.Tenant = "lab1"
		return call(f.f.as(c).studyLinks.ListStudyLinks, r)
	}
	ids := func(c caller, r *v1.ListStudyLinksRequest) []string {
		t.Helper()
		res := mustCall[*v1.ListStudyLinksResponse](t, "list", list(c, r))
		if strings.Contains(fmt.Sprint(res), mine.GetToken()) {
			t.Error("a list holds a token")
		}
		out := []string{}
		for _, l := range res.GetLinks() {
			out = append(out, l.GetId())
		}
		return out
	}
	a, b := mine.GetLink().GetId(), theirs.GetLink().GetId()
	for _, c := range []struct {
		name string
		as   caller
		req  *v1.ListStudyLinksRequest
		want []string
	}{
		{"a reader's own", f.f.lab1Reader, &v1.ListStudyLinksRequest{}, []string{a}},
		{"a reader naming itself", f.f.lab1Reader, &v1.ListStudyLinksRequest{KeyId: f.f.lab1ReaderID}, []string{a}},
		{"an admin's", f.f.lab1Admin, &v1.ListStudyLinksRequest{}, []string{a, b}},
		{"one key's", f.f.lab1Admin, &v1.ListStudyLinksRequest{KeyId: otherID}, []string{b}},
		{"one study's", f.f.lab1Admin, &v1.ListStudyLinksRequest{Study: f.a.ref}, []string{a}},
		{"another's study, to a reader", f.f.lab1Reader, &v1.ListStudyLinksRequest{Study: f.b.ref}, []string{}},
	} {
		got := ids(c.as, c.req)
		slices.Sort(got)
		slices.Sort(c.want)
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	if o := list(f.f.lab1Reader, &v1.ListStudyLinksRequest{KeyId: otherID}); o.code() != connect.CodePermissionDenied {
		t.Errorf("a reader naming another key: %v", o.err)
	}
	for name, r := range map[string]*v1.ListStudyLinksRequest{
		"a key id that is not one": {KeyId: "../x"}, "a study that is not labels": {Study: "x"}, "a page token that is not one": {PageToken: "x"}, "a page size too large": {PageSize: 100000},
	} {
		if o := list(f.f.lab1Admin, r); o.code() != connect.CodeInvalidArgument {
			t.Errorf("%s: %v", name, o.err)
		}
	}
	first := mustCall[*v1.ListStudyLinksResponse](t, "a page of one", list(f.f.lab1Admin, &v1.ListStudyLinksRequest{PageSize: 1}))
	second := mustCall[*v1.ListStudyLinksResponse](t, "the next", list(f.f.lab1Admin, &v1.ListStudyLinksRequest{PageSize: 1, PageToken: first.GetNextPageToken()}))
	if len(first.GetLinks()) != 1 || len(second.GetLinks()) != 1 || first.GetLinks()[0].GetId() == second.GetLinks()[0].GetId() || second.GetNextPageToken() != "" {
		t.Errorf("two pages of one: %v %v", first, second)
	}
	f.f.advance(2 * time.Hour)
	if got := ids(f.f.lab1Reader, &v1.ListStudyLinksRequest{}); len(got) != 0 {
		t.Errorf("an expired link is listed: %v", got)
	}
	if got := ids(f.f.lab1Reader, &v1.ListStudyLinksRequest{IncludeEnded: true}); !slices.Equal(got, []string{a}) {
		t.Errorf("with the ended ones: %v", got)
	}
}

// testRevokeStudyLink guards RevokeStudyLink: the key that made a link, or an
// admin, ends it, with one entry and one event however often it is asked;
// another key is told it is not found.
func testRevokeStudyLink(t *testing.T) {
	f := newLinkFixture(t)
	made, second := f.made(t, nil), f.made(t, nil)
	id := made.GetLink().GetId()
	other, _ := f.f.key(f.f.onTenant("lab1", master.RoleReader))
	revoke := func(c caller, id string) outcome {
		return call(f.f.as(c).studyLinks.RevokeStudyLink, &v1.RevokeStudyLinkRequest{Tenant: "lab1", Id: id})
	}
	for _, c := range []struct {
		name string
		as   caller
		id   string
		code connect.Code
	}{
		{"another reader", other, id, connect.CodeNotFound}, {"without a key", nobody, id, connect.CodeUnauthenticated},
		{"without a grant", f.f.noGrant, id, connect.CodePermissionDenied}, {"a link that is not there", f.f.lab1Reader, "nothere", connect.CodeNotFound},
		{"an id that is not one", f.f.lab1Reader, "../x", connect.CodeInvalidArgument},
	} {
		if o := revoke(c.as, c.id); o.code() != c.code {
			t.Errorf("%s: %v, want code %v", c.name, o.err, c.code)
		}
	}
	o := revoke(f.f.lab1Reader, id)
	l := mustCall[*v1.RevokeStudyLinkResponse](t, "revoke", o).GetLink()
	if l.GetState() != v1.StudyLinkState_STUDY_LINK_STATE_REVOKED || l.GetRevokeTime() == nil || l.GetStudy() != f.a.ref {
		t.Errorf("the revoked link: %v", l)
	}
	f.f.checkAudit(t, "revoke", o.requestID, wantAudit{log: "lab1", outcome: master.OutcomeDone, tenant: "lab1", object: id})
	again := mustCall[*v1.RevokeStudyLinkResponse](t, "again", revoke(f.f.lab1Admin, id)).GetLink()
	if !again.GetRevokeTime().AsTime().Equal(l.GetRevokeTime().AsTime()) {
		t.Error("revoking again moved the time")
	}
	mustCall[*v1.RevokeStudyLinkResponse](t, "an admin revokes another's", revoke(f.f.lab1Admin, second.GetLink().GetId()))
	want := []tenant.EventType{tenant.EventStudyLinkMade, tenant.EventStudyLinkMade, tenant.EventStudyLinkRevoked, tenant.EventStudyLinkRevoked}
	if got := f.events(t, made.GetToken()); !slices.Equal(got, want) {
		t.Errorf("the events are %v, want %v", got, want)
	}
}

// TestMaskedKeyMakesNoLinkToWhatItMayNotSee guards the study a masked key may
// not see (one that holds an instance archived as received): to make a link
// to it, by its labels or its UID, is answered as a study that is not there;
// and an admin's masked key is not told the study of another key's link.
func TestMaskedKeyMakesNoLinkToWhatItMayNotSee(t *testing.T) {
	t.Parallel()
	f, a, mixed, clean := mixedSeries(t)
	f.setSetting(tenantScope("lab1"), "study-link.enabled", "true")
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleAdmin))
	create := func(c caller, r *v1.CreateStudyLinkRequest) outcome {
		r.Tenant = "lab1"
		return call(f.as(c).studyLinks.CreateStudyLink, r)
	}
	hidden, err := a.p.CatalogStudy(ctx, mixed.Patient, mixed.Study)
	if err != nil {
		t.Fatal(err)
	}
	gone := create(masked, &v1.CreateStudyLinkRequest{StudyUid: "2.25.1"})
	for name, r := range map[string]*v1.CreateStudyLinkRequest{
		"by labels": {Study: mixed.Patient + "/" + mixed.Study}, "by UID": {StudyUid: hidden.StudyUID},
	} {
		if o := create(masked, r); o.code() != connect.CodeNotFound || o.message() != gone.message() {
			t.Errorf("%s: %v, want what a study that is not there answers: %v", name, o.err, gone.err)
		}
	}
	made := mustCall[*v1.CreateStudyLinkResponse](t, "a study it may see", create(masked, &v1.CreateStudyLinkRequest{Study: clean.Patient + "/" + clean.Study}))
	if !made.GetLink().GetMasked() {
		t.Errorf("a masked key's link: %v", made.GetLink())
	}
	plain := mustCall[*v1.CreateStudyLinkResponse](t, "the plain reader's", create(f.lab1Reader, &v1.CreateStudyLinkRequest{Study: mixed.Patient + "/" + mixed.Study, Description: "what a person wrote of the study"}))
	id := plain.GetLink().GetId()
	withheld := func(when string, got *v1.StudyLink) {
		t.Helper()
		if got.GetStudy() != "" || got.GetStudyUid() != "" || got.GetDescription() != "" || got.GetId() != id {
			t.Errorf("%s: a masked admin is told of a study it may not see: %v", when, got)
		}
	}
	list := func(c caller) *v1.StudyLink {
		for _, l := range mustCall[*v1.ListStudyLinksResponse](t, "list", call(f.as(c).studyLinks.ListStudyLinks, &v1.ListStudyLinksRequest{Tenant: "lab1"})).GetLinks() {
			if l.GetId() == id {
				return l
			}
		}
		t.Fatal("the link is not listed")
		return nil
	}
	withheld("get", mustCall[*v1.GetStudyLinkResponse](t, "get", call(f.as(masked).studyLinks.GetStudyLink, &v1.GetStudyLinkRequest{Tenant: "lab1", Id: id})).GetLink())
	withheld("list", list(masked))
	if got := list(f.lab1Admin); got.GetDescription() == "" || got.GetStudy() == "" {
		t.Errorf("an admin whose key is not masked is told less: %v", got)
	}
	withheld("revoke", mustCall[*v1.RevokeStudyLinkResponse](t, "revoke", call(f.as(masked).studyLinks.RevokeStudyLink, &v1.RevokeStudyLinkRequest{Tenant: "lab1", Id: id})).GetLink())
}
