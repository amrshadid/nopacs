// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"strings"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// newStudyLink returns a valid link named id to the study, with the token
// made from n.
func newStudyLink(id string, n int, se tenant.CatalogStudy) tenant.NewStudyLink {
	return tenant.NewStudyLink{ID: id, OwnerKey: packageOwner, StudyID: se.ID, StudyUID: se.StudyUID, Expires: at(100000),
		TokenSHA256: sum(7000 + n), Description: "second opinion"}
}

// makeStudyLink stores l at the second given and returns it.
func (e *cenv) makeStudyLink(l tenant.NewStudyLink, seconds int) tenant.StudyLink {
	e.Helper()
	made, err := e.p.CreateStudyLink(e.ctx, l, at(seconds), e.audit())
	e.ok("CreateStudyLink "+l.ID, err)
	return made
}

// linkEvents returns the ids the events of type t name, in order.
func (e *eenv) linkEvents(t tenant.EventType) string {
	e.Helper()
	all, _ := e.readAll("", 1000, t)
	var ids []string
	for _, ev := range all {
		p, ok := ev.Payload.(*tenant.StudyLinkChanged)
		if !ok || p.EventType() != t {
			e.Fatalf("an event of type %s carries %T", t, ev.Payload)
		}
		ids = append(ids, p.Link)
	}
	return strings.Join(ids, ",")
}

// testStudyLinksStored guards a link as stored: every field reads back as
// given, by its id and by the SHA-256 of its token; its audit entry and its
// made event, which names the link only, are written with it; an id or a
// token is held once; and each rule of the port refuses as invalid, storing
// nothing.
func testStudyLinksStored(e *cenv) {
	e.setupTwo()
	se, err := e.p.CatalogStudy(e.ctx, "pat-01", "stu-1")
	e.ok("CatalogStudy", err)
	l := newStudyLink("lnk-one", 1, se)
	l.Masked = true
	audit := e.audit()
	made, err := e.p.CreateStudyLink(e.ctx, l, at(50), audit)
	e.ok("CreateStudyLink", err)
	want := tenant.StudyLink{ID: "lnk-one", OwnerKey: packageOwner, StudyID: se.ID, StudyUID: se.StudyUID, Created: at(50).UTC(),
		Expires: at(100000).UTC(), TokenSHA256: sum(7001), Masked: true, Description: "second opinion"}
	if made != want {
		e.Errorf("CreateStudyLink answers %+v, want %+v", made, want)
	}
	for what, read := range map[string]func() (tenant.StudyLink, error){
		"StudyLink":        func() (tenant.StudyLink, error) { return e.p.StudyLink(e.ctx, "lnk-one") },
		"StudyLinkByToken": func() (tenant.StudyLink, error) { return e.p.StudyLinkByToken(e.ctx, sum(7001)) },
	} {
		got, err := read()
		e.ok(what, err)
		if got != want {
			e.Errorf("%s reads back %+v, want %+v", what, got, want)
		}
	}
	if !e.auditIDs()[audit.ID] {
		e.Error("a stored link wrote no audit entry")
	}
	if got := e.linkEvents(tenant.EventStudyLinkMade); got != "lnk-one" {
		e.Errorf("the made events name %q, want lnk-one", got)
	}
	all, _ := e.readAll("", 1000, tenant.EventStudyLinkMade)
	rec, err := tenant.NewEvent(all[0].Payload, at(50))
	e.ok("NewEvent", err)
	if rec.Payload() != `{"link":"lnk-one"}` {
		e.Errorf("the made event holds %s, want the link's id alone", rec.Payload())
	}
	_, err = e.p.StudyLink(e.ctx, "no-such")
	e.wantKind("StudyLink of no such id", err, fault.NotFound)
	_, err = e.p.StudyLinkByToken(e.ctx, sum(1))
	e.wantKind("StudyLinkByToken of no such token", err, fault.NotFound)
	_, err = e.p.StudyLinkByToken(e.ctx, tenant.SHA256{})
	e.wantKind("StudyLinkByToken of no hash", err, fault.NotFound)

	_, err = e.p.CreateStudyLink(e.ctx, newStudyLink("lnk-one", 2, se), at(51), e.audit())
	e.wantKind("a second link of the id", err, fault.Conflict)
	_, err = e.p.CreateStudyLink(e.ctx, newStudyLink("lnk-two", 1, se), at(51), e.audit())
	e.wantKind("a second link of the token", err, fault.Conflict)

	for _, c := range []struct {
		name string
		do   func(*tenant.NewStudyLink)
		say  string
	}{
		{"no id", func(l *tenant.NewStudyLink) { l.ID = "" }, "study link id"},
		{"an owner that is no key's id", func(l *tenant.NewStudyLink) { l.OwnerKey = "a b" }, "owner"},
		{"a series' id", func(l *tenant.NewStudyLink) { l.StudyID = tenant.NewSeriesID() }, "study's id"},
		{"no Study Instance UID", func(l *tenant.NewStudyLink) { l.StudyUID = "" }, "UID"},
		{"an expiry not after the time made", func(l *tenant.NewStudyLink) { l.Expires = at(50) }, "expires after"},
		{"no token hash", func(l *tenant.NewStudyLink) { l.TokenSHA256 = tenant.SHA256{} }, "token"},
		{"a negative bound", func(l *tenant.NewStudyLink) { l.MaxPerOwner = -1 }, "bound"},
		{"a description too long", func(l *tenant.NewStudyLink) {
			l.Description = strings.Repeat("x", tenant.MaxStudyLinkDescription+1)
		}, "description"},
		{"a description with a control character", func(l *tenant.NewStudyLink) { l.Description = "a\nb" }, "control"},
	} {
		bad := newStudyLink("lnk-bad", 9, se)
		c.do(&bad)
		_, err := e.p.CreateStudyLink(e.ctx, bad, at(50), e.audit())
		e.wantInvalid("CreateStudyLink with "+c.name, err, c.say)
	}
	if _, err := e.p.StudyLink(e.ctx, "lnk-bad"); fault.KindOf(err) != fault.NotFound {
		e.Errorf("a refused link was stored: %v", err)
	}
	if got := e.linkEvents(tenant.EventStudyLinkMade); got != "lnk-one" {
		e.Errorf("after the refusals the made events name %q, want lnk-one alone", got)
	}
}

// testStudyLinkLists guards the list: newest first, paged with a cursor bound
// to its filter, kept to one owner or one study, and leaving out the links
// that ended unless asked.
func testStudyLinkLists(e *cenv) {
	e.setupTwo()
	one, err := e.p.CatalogStudy(e.ctx, "pat-01", "stu-1")
	e.ok("CatalogStudy", err)
	two, err := e.p.CatalogStudy(e.ctx, "pat-01", "stu-2")
	e.ok("CatalogStudy", err)
	const bob = "Bob123456789"
	made := func(id string, n int, owner string, seconds, expires int, se tenant.CatalogStudy) {
		l := newStudyLink(id, n, se)
		l.OwnerKey, l.Expires = owner, at(expires)
		e.makeStudyLink(l, seconds)
	}
	made("l1", 1, packageOwner, 10, 1000, one)
	made("l2", 2, bob, 20, 200, one)
	made("l3", 3, packageOwner, 20, 3000, two) // the same second as l2: the id breaks the tie
	made("l4", 4, bob, 30, 4000, two)
	_, err = e.p.RevokeStudyLink(e.ctx, "l4", at(40), e.audit())
	e.ok("RevokeStudyLink", err)
	want := func(what string, f tenant.StudyLinkFilter, limit int, w string) {
		e.Helper()
		var got []string
		for _, l := range allPages(e.penv, limit, func(pg master.Page) ([]tenant.StudyLink, string, error) { return e.p.ListStudyLinks(e.ctx, f, pg) }) {
			got = append(got, l.ID)
		}
		if strings.Join(got, ",") != w {
			e.Errorf("%s lists %v, want %s", what, got, w)
		}
	}
	now := at(100)
	want("the open links", tenant.StudyLinkFilter{Now: now}, 1, "l3,l2,l1")
	want("the open links at 500", tenant.StudyLinkFilter{Now: at(500)}, 10, "l3,l1")
	want("every link", tenant.StudyLinkFilter{IncludeEnded: true}, 1, "l4,l3,l2,l1")
	want("one owner's links", tenant.StudyLinkFilter{OwnerKey: bob, IncludeEnded: true}, 1, "l4,l2")
	want("one study's links", tenant.StudyLinkFilter{StudyID: one.ID, Now: now}, 10, "l2,l1")

	_, _, err = e.p.ListStudyLinks(e.ctx, tenant.StudyLinkFilter{}, master.Page{Limit: 10})
	e.wantInvalid("a list of the open with no time", err, "time")
	_, _, err = e.p.ListStudyLinks(e.ctx, tenant.StudyLinkFilter{OwnerKey: "a b", Now: now}, master.Page{Limit: 10})
	e.wantInvalid("a list of an owner that is no key", err, "owner")
	_, _, err = e.p.ListStudyLinks(e.ctx, tenant.StudyLinkFilter{StudyID: "stu-1", Now: now}, master.Page{Limit: 10})
	e.wantInvalid("a list of a label", err, "study's id")
	_, cur, err := e.p.ListStudyLinks(e.ctx, tenant.StudyLinkFilter{OwnerKey: packageOwner, Now: now}, master.Page{Limit: 1})
	e.ok("ListStudyLinks", err)
	_, _, err = e.p.ListStudyLinks(e.ctx, tenant.StudyLinkFilter{OwnerKey: bob, Now: now}, master.Page{Limit: 1, Cursor: cur})
	e.wantKind("a cursor of one owner's list used for another's", err, fault.Invalid)
}

// testStudyLinkLife guards a link's life: open until its expiry or its
// revoke; a revoke writes its entry and its event once, and a second changes
// nothing; the bound per owner counts only open links; an expiry is told
// once, and never of a revoked link; and the sweep removes what ended before
// a time, an expired link only once its expiry was told.
func testStudyLinkLife(e *cenv) {
	e.setupTwo()
	se, err := e.p.CatalogStudy(e.ctx, "pat-01", "stu-1")
	e.ok("CatalogStudy", err)
	l := e.makeStudyLink(newStudyLink("life", 1, se), 50)
	if !l.Open(at(60)) || l.Open(at(100000)) {
		e.Errorf("a link is open at 60 s (%v) and not at its expiry (%v)", l.Open(at(60)), l.Open(at(100000)))
	}
	first, again := e.audit(), e.audit()
	r, err := e.p.RevokeStudyLink(e.ctx, "life", at(70), first)
	e.ok("RevokeStudyLink", err)
	if !r.Revoked.Equal(at(70)) || r.Open(at(71)) {
		e.Errorf("a revoked link is %+v", r)
	}
	if r2, err := e.p.RevokeStudyLink(e.ctx, "life", at(80), again); err != nil || r2 != r {
		e.Errorf("a second revoke answers %+v, %v; want %+v", r2, err, r)
	}
	if ids := e.auditIDs(); !ids[first.ID] || ids[again.ID] {
		e.Errorf("the revokes wrote entries %v and %v, want the first's alone", ids[first.ID], ids[again.ID])
	}
	if got := e.linkEvents(tenant.EventStudyLinkRevoked); got != "life" {
		e.Errorf("the revoked events name %q, want life once", got)
	}
	_, err = e.p.RevokeStudyLink(e.ctx, "no-such", at(70), e.audit())
	e.wantKind("a revoke of no such link", err, fault.NotFound)

	// The bound: the revoked link does not count, nor one that expired.
	bounded := func(id string, n, seconds, expires int) error {
		b := newStudyLink(id, n, se)
		b.MaxPerOwner, b.Expires = 2, at(expires)
		_, err := e.p.CreateStudyLink(e.ctx, b, at(seconds), e.audit())
		return err
	}
	e.ok("the first open link", bounded("b1", 2, 80, 300))
	e.ok("the second open link", bounded("b2", 3, 80, 400))
	err = bounded("b3", 4, 80, 400)
	e.wantKind("a link past the bound", err, fault.Precondition)
	if err != nil && !strings.Contains(fault.Message(err), "study-link.per-key") {
		e.Errorf("the refusal says %q", fault.Message(err))
	}
	e.ok("a link once one expired", bounded("b3", 4, 300, 400000))

	// The sweep leaves an expired link whose expiry was not told.
	if n, err := e.p.DeleteStudyLinksEndedBefore(e.ctx, at(1000), 10); err != nil || n != 1 {
		e.Errorf("a sweep before the expiries were told removed %d (%v), want the revoked link alone", n, err)
	}
	if n, err := e.p.EndExpiredStudyLinks(e.ctx, at(500), 1); err != nil || n != 1 {
		e.Errorf("telling at most 1 told %d (%v)", n, err)
	}
	if n, err := e.p.EndExpiredStudyLinks(e.ctx, at(500), 10); err != nil || n != 1 {
		e.Errorf("telling the rest told %d (%v), want 1", n, err)
	}
	if n, err := e.p.EndExpiredStudyLinks(e.ctx, at(500), 10); err != nil || n != 0 {
		e.Errorf("telling again told %d (%v), want 0", n, err)
	}
	if got := e.linkEvents(tenant.EventStudyLinkExpired); got != "b1,b2" {
		e.Errorf("the expired events name %q, want b1,b2", got)
	}
	if n, err := e.p.DeleteStudyLinksEndedBefore(e.ctx, at(300), 10); err != nil || n != 0 {
		e.Errorf("a sweep of what ended before 300 removed %d (%v), want 0: ended at the time is not before it", n, err)
	}
	if n, err := e.p.DeleteStudyLinksEndedBefore(e.ctx, at(1000), 10); err != nil || n != 2 {
		e.Errorf("the sweep removed %d (%v), want the two expired", n, err)
	}
	if _, err := e.p.StudyLink(e.ctx, "b3"); err != nil {
		e.Errorf("the sweep took an open link: %v", err)
	}
	for _, limit := range []int{0, tenant.MaxStudyLinkSweep + 1} {
		_, err = e.p.DeleteStudyLinksEndedBefore(e.ctx, at(1000), limit)
		e.wantKind("a sweep out of bounds", err, fault.Invalid)
		_, err = e.p.EndExpiredStudyLinks(e.ctx, at(1000), limit)
		e.wantKind("telling out of bounds", err, fault.Invalid)
	}
}

// testStudyLinkFollowsItsStudy guards what a link opens as its study changes:
// the study under its new labels after a relabel and a move, nothing while it
// is deleted, and the study again once the delete is undone.
func testStudyLinkFollowsItsStudy(e *cenv) {
	e.setupMove()
	se, err := e.p.CatalogStudy(e.ctx, "pat-01", "stu-1")
	e.ok("CatalogStudy", err)
	l := e.makeStudyLink(newStudyLink("follows", 1, se), 50)
	opens := func(what, patient, study string) {
		e.Helper()
		got, err := tenant.StudyOfLink(e.ctx, e.p, l)
		e.ok("StudyOfLink "+what, err)
		if got.PatientLabel != patient || got.Label != study || got.StudyUID != se.StudyUID {
			e.Fatalf("%s the link opens %s/%s (%s), want %s/%s (%s)", what, got.PatientLabel, got.Label, got.StudyUID, patient, study, se.StudyUID)
		}
	}
	opens("as made", "pat-01", "stu-1")
	c, _, err := e.prepareRelabel(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1"}, "stu-7", 500)
	e.ok("PrepareCorrection of a relabel", err)
	e.commit(c.ID, 501, nil)
	e.purgeNow(c.ID, 502)
	opens("after a relabel", "pat-01", "stu-7")
	m, _, err := e.prepareMove(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-7"}, "pat-02", 600)
	e.ok("PrepareCorrection of a move", err)
	e.commitMove(m, 602)
	e.purgeNow(m.ID, 603)
	opens("after a move", "pat-02", "stu-7")
	d := e.prepareDelete(tenant.CorrectionTarget{Patient: "pat-02", Study: "stu-7"}, 700)
	e.commit(d.ID, 702, nil)
	_, err = tenant.StudyOfLink(e.ctx, e.p, l)
	e.wantKind("a deleted study's link", err, fault.NotFound)
	_, err = e.p.UndoCorrection(e.ctx, d.ID, "deleted by mistake", at(710), e.audit(), nil)
	e.ok("UndoCorrection of a delete", err)
	opens("after a delete's undo", "pat-02", "stu-7")
}

// testRebuildKeepsStudyLinks guards an open link across a rebuild of the
// catalog: the rebuild reads each study's id from its metadata files, so the
// link opens the same study after it; and when the files give its id to
// another study (metadata copied by hand from one study's tree to another's),
// the link opens nothing rather than that study.
func testRebuildKeepsStudyLinks(e *renv) {
	e.rebuildSetup()
	one, err := e.p.CatalogStudy(e.ctx, "pat-01", "stu-1")
	e.ok("CatalogStudy", err)
	two, err := e.p.CatalogStudy(e.ctx, "pat-01", "stu-2")
	e.ok("CatalogStudy", err)
	l, err := e.p.CreateStudyLink(e.ctx, newStudyLink("kept", 1, one), at(5), e.audit())
	e.ok("CreateStudyLink", err)
	rebuild := func(id string, start int, held []liveSeries) {
		e.Helper()
		e.createRebuild(id, tenant.RebuildReplace)
		w := e.claimRebuild(at(start))
		e.build(w, held, 1000)
		_, err := e.p.ActivateCatalog(e.ctx, w.Fence(), at(start+20))
		e.ok("ActivateCatalog", err)
		e.ok("DropShadow", e.p.DropShadow(e.ctx, id))
		e.ok("CompleteWork", e.p.CompleteWork(e.ctx, w.Fence(), at(start+21), nil))
		if e.another != nil {
			e.scratch = e.another()
		}
	}
	rebuild("rb-1", 10, e.liveSeries())
	if got, err := e.p.StudyLink(e.ctx, "kept"); err != nil || got != l {
		e.Fatalf("after a rebuild the link is %+v, %v; want %+v", got, err, l)
	}
	got, err := tenant.StudyOfLink(e.ctx, e.p, l)
	e.ok("StudyOfLink after a rebuild", err)
	if got.StudyUID != one.StudyUID || got.ID != one.ID {
		e.Fatalf("after a rebuild the link opens %s (%s), want %s (%s)", got.StudyUID, got.ID, one.StudyUID, one.ID)
	}

	// The linked study's files are lost, and the other's name its id.
	var copied []liveSeries
	for _, s := range e.liveSeries() {
		if s.series.StudyUID == two.StudyUID {
			s.series.IDs.Study = one.ID
			copied = append(copied, s)
		}
	}
	rebuild("rb-2", 100, copied)
	ref, err := e.p.ResolveCatalogID(e.ctx, one.ID)
	e.ok("ResolveCatalogID", err)
	if other, err := e.p.CatalogStudy(e.ctx, ref.Path.Patient, ref.Path.Study); err != nil || other.StudyUID != two.StudyUID {
		e.Fatalf("the id names %+v, %v; want the other study, or the check proves nothing", other, err)
	}
	_, err = tenant.StudyOfLink(e.ctx, e.p, l)
	e.wantKind("a link whose id names another study", err, fault.NotFound)
}
