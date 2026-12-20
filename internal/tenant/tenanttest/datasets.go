// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// datasetClock returns a clock that always answers second s.
func datasetClock(s int) func() time.Time { return func() time.Time { return at(s) } }

// newDataset returns a valid snapshot named id of every instance of the
// tenant, made at second 50.
func newDataset(id string) tenant.NewDataset {
	return tenant.NewDataset{ID: id, By: packageOwner, Description: "training set", Level: query.LevelPatient,
		MaxMembers: 100000, MaxDatasets: 100, Now: datasetClock(50)}
}

// makeDataset stores d and returns it.
func (e *cenv) makeDataset(d tenant.NewDataset) tenant.Dataset {
	e.Helper()
	made, err := e.p.CreateDataset(e.ctx, d, e.audit())
	e.ok("CreateDataset "+d.ID, err)
	return made
}

// datasetMembers returns every member of the snapshot id, read limit a page,
// and fails unless a page before the last is full.
func (e *cenv) datasetMembers(id string, masked bool, limit int) []tenant.DatasetMemberNow {
	e.Helper()
	return allPages(e.penv, limit, func(pg master.Page) ([]tenant.DatasetMemberNow, string, error) {
		got, next, err := e.p.ListDatasetMembers(e.ctx, id, masked, pg)
		if err == nil && next != "" && len(got) != pg.Limit {
			e.Fatalf("a page before the last holds %d members, want %d", len(got), pg.Limit)
		}
		return got, next, err
	})
}

// wantMembers fails unless the snapshot holds exactly files, in the order of
// their SOP Instance UIDs, each with the bytes archived, and its totals and
// digest are of those members.
func (e *cenv) wantMembers(d tenant.Dataset, files ...tenant.ReceivedFile) []tenant.DatasetMemberNow {
	e.Helper()
	want := map[string]tenant.ReceivedFile{}
	for _, f := range files {
		want[f.SOPInstanceUID] = f
	}
	got := e.datasetMembers(d.ID, false, 400)
	if len(got) != len(want) || d.Members != int64(len(want)) {
		e.Fatalf("the snapshot holds %d members and says %d, want %d", len(got), d.Members, len(want))
	}
	h, bytes, last := sha256.New(), int64(0), ""
	for i, m := range got {
		f, ok := want[m.SOPInstanceUID]
		if !ok || m.SHA256 != f.SHA256 || m.Size != f.Size || m.SeriesUID != f.SeriesUID || m.StudyUID != f.StudyUID || m.Revision != 1 || m.PatientID == "" {
			e.Fatalf("member %d is %+v, want the instance as archived: %+v (held %v)", i, m.DatasetMember, f, ok)
		}
		if m.Ord != i || m.SOPInstanceUID <= last {
			e.Fatalf("member %d has the place %d after %s, want ascending UIDs", i, m.Ord, last)
		}
		last = m.SOPInstanceUID
		bytes += m.Size
		h.Write([]byte(m.Line()))
	}
	if bytes != d.Bytes || [32]byte(h.Sum(nil)) != d.Digest {
		e.Errorf("the snapshot says %d bytes and digest %s, its members make %d and %x", d.Bytes, d.Digest, bytes, h.Sum(nil))
	}
	return got
}

// testDatasetsStored guards a snapshot as stored: its fields read back, its
// members are the instances named with the bytes the catalog serves, its
// digest is of their lines, its audit entry is written with it, and each
// refusal stores nothing.
func testDatasetsStored(e *cenv) {
	a, b := e.setupTwo()
	audit := e.audit()
	d, err := e.p.CreateDataset(e.ctx, newDataset("all"), audit)
	e.ok("CreateDataset", err)
	if d.ID != "all" || d.By != packageOwner || d.Masked || d.Description != "training set" || !d.Created.Equal(at(50)) {
		e.Errorf("CreateDataset answers %+v", d)
	}
	if got, err := e.p.Dataset(e.ctx, "all"); err != nil || got != d {
		e.Errorf("Dataset reads back %+v, %v; want %+v", got, err, d)
	}
	if !e.auditIDs()[audit.ID] {
		e.Error("a stored snapshot wrote no audit entry")
	}
	for _, m := range e.wantMembers(d, append(append([]tenant.ReceivedFile(nil), a.files...), b.files...)...) {
		if m.State != tenant.DatasetCurrent || m.CurrentRevision != 1 || m.Instance.Key == "" || m.Instance.Storage != "store" ||
			m.Path.Patient != "pat-01" || m.NowSeriesUID != m.SeriesUID || m.NowStudyUID != m.StudyUID {
			e.Fatalf("an unchanged member is %+v", m)
		}
	}

	// Every way of naming members, alone and together; what two name is held once.
	first := a.files[0]
	for i, c := range []struct {
		name  string
		level query.Level
		text  string
		uids  []string
		want  []tenant.ReceivedFile
	}{
		{"a study's UID", "", "", []string{uidOf(1, 1)}, a.files},
		{"a series' UID", "", "", []string{first.SeriesUID}, a.files[:3]},
		{"an instance's UID, twice", "", "", []string{first.SOPInstanceUID, first.SOPInstanceUID}, a.files[:1]},
		{"a study and an instance of it and of another", "", "", []string{uidOf(1, 1), first.SOPInstanceUID, b.files[1].SOPInstanceUID},
			append(append([]tenant.ReceivedFile(nil), a.files...), b.files[1])},
		{"a search of studies", query.LevelStudy, `study.label = "stu-2"`, nil, b.files},
		{"a search of series", query.LevelSeries, `has study (study.label = "stu-1")`, nil, a.files},
		{"a search and a UID", query.LevelStudy, `study.label = "stu-2"`, []string{first.SOPInstanceUID},
			append(append([]tenant.ReceivedFile(nil), b.files...), first)},
	} {
		nd := newDataset(fmt.Sprintf("of-%d", i))
		nd.Level, nd.UIDs = c.level, c.uids
		if c.text != "" {
			nd.Condition = e.searchCondition(c.text)
		}
		got, err := e.p.CreateDataset(e.ctx, nd, e.audit())
		e.ok("CreateDataset of "+c.name, err)
		e.wantMembers(got, c.want...)
	}

	_, err = e.p.CreateDataset(e.ctx, newDataset("all"), e.audit())
	e.wantKind("a second snapshot of the id", err, fault.Conflict)
	for _, c := range []struct {
		name string
		do   func(*tenant.NewDataset)
		kind fault.Kind
		say  string
	}{
		{"no id", func(d *tenant.NewDataset) { d.ID = "" }, fault.Invalid, "dataset id"},
		{"a maker that is no key", func(d *tenant.NewDataset) { d.By = "a b" }, fault.Invalid, "maker"},
		{"nothing named", func(d *tenant.NewDataset) { d.Level = "" }, fault.Invalid, "search or from UIDs"},
		{"a UID that is none", func(d *tenant.NewDataset) { d.UIDs = []string{"x"} }, fault.Invalid, "UID"},
		{"a UID the tenant lacks", func(d *tenant.NewDataset) { d.UIDs = []string{first.SOPInstanceUID, "2.25.999"} }, fault.NotFound, "1 of the 2"},
		{"a search that finds nothing", func(d *tenant.NewDataset) { d.Condition = e.searchCondition(`patient.label = "none"`) }, fault.Invalid, "no instance"},
		{"more members than allowed", func(d *tenant.NewDataset) { d.MaxMembers = 7 }, fault.Precondition, "8 instances"},
		{"more snapshots than allowed", func(d *tenant.NewDataset) { d.MaxDatasets = 8 }, fault.Precondition, "dataset.snapshots"},
		{"a description with a control character", func(d *tenant.NewDataset) { d.Description = "a\nb" }, fault.Invalid, "control"},
	} {
		bad, refused := newDataset("bad"), e.audit()
		c.do(&bad)
		_, err := e.p.CreateDataset(e.ctx, bad, refused)
		e.wantKind("CreateDataset with "+c.name, err, c.kind)
		if err != nil && !strings.Contains(err.Error(), c.say) {
			e.Errorf("CreateDataset with %s says %q, want it to hold %q", c.name, err, c.say)
		}
		if e.auditIDs()[refused.ID] {
			e.Errorf("CreateDataset with %s wrote its audit entry", c.name)
		}
	}
	if _, err := e.p.Dataset(e.ctx, "bad"); fault.KindOf(err) != fault.NotFound {
		e.Errorf("a refused snapshot was stored: %v", err)
	}
	_, _, err = e.p.ListDatasetMembers(e.ctx, "bad", false, master.Page{Limit: 10})
	e.wantKind("the members of no snapshot", err, fault.NotFound)
}

// testDatasetLists guards the lists: snapshots newest first, members in
// order, each cursor bound to its own list, snapshot and reader.
func testDatasetLists(e *cenv) {
	e.setupTwo()
	for _, d := range []struct {
		id string
		s  int
	}{{"d1", 10}, {"d2", 20}, {"d3", 20}, {"d4", 30}} {
		n := newDataset(d.id)
		n.Now = datasetClock(d.s)
		e.makeDataset(n)
	}
	var ids []string
	for _, d := range allPages(e.penv, 1, func(pg master.Page) ([]tenant.Dataset, string, error) { return e.p.ListDatasets(e.ctx, pg) }) {
		ids = append(ids, d.ID)
	}
	if got := strings.Join(ids, ","); got != "d4,d3,d2,d1" {
		e.Errorf("the snapshots are listed %s, want newest first", got)
	}
	_, cur, err := e.p.ListDatasetMembers(e.ctx, "d1", false, master.Page{Limit: 3})
	e.ok("ListDatasetMembers", err)
	_, _, err = e.p.ListDatasetMembers(e.ctx, "d2", false, master.Page{Limit: 3, Cursor: cur})
	e.wantKind("a cursor of another snapshot", err, fault.Invalid)
	_, _, err = e.p.ListDatasetMembers(e.ctx, "d1", true, master.Page{Limit: 3, Cursor: cur})
	e.wantKind("an unmasked reader's cursor used masked", err, fault.Invalid)
	if got := e.datasetMembers("d1", false, 3); len(got) != 8 {
		e.Errorf("in pages of 3 a snapshot lists %d members, want 8", len(got))
	}
}

// testDatasetFollowsTheCatalog guards what becomes of members: an add changes
// nothing; a replaced instance is superseded, with the revision served now
// and the correction, while the snapshot keeps the bytes it named; a deleted
// one is withdrawn, purged or not, and the snapshot holds no delete or purge
// back; an undo makes a member current again. The stored list never changes.
func testDatasetFollowsTheCatalog(e *cenv) {
	a, b := e.setupTwo()
	d := e.makeDataset(newDataset("kept"))
	all := append(append([]tenant.ReceivedFile(nil), a.files...), b.files...)
	states := func(when string, want map[string]tenant.DatasetMemberState) map[string]tenant.DatasetMemberNow {
		e.Helper()
		out := map[string]tenant.DatasetMemberNow{}
		for _, m := range e.wantMembers(d, all...) {
			w := want[m.SOPInstanceUID]
			if w == "" {
				w = tenant.DatasetCurrent
			}
			if m.State != w {
				e.Errorf("%s the member %s is %s, want %s", when, m.SOPInstanceUID, m.State, w)
			}
			out[m.SOPInstanceUID] = m
		}
		return out
	}
	e.finish(e.archive("recv", 1, 1, 1, 50000, at(300), "stu-1"))
	states("after an add", nil)

	series := func(f tenant.ReceivedFile, study string) tenant.CorrectionTarget {
		return tenant.CorrectionTarget{Patient: "pat-01", Study: study, Series: "ser-" + f.SeriesUID}
	}
	// The second series of study 1 is edited: revision 2 of its three.
	c, targets, err := e.prepareEdit(series(a.files[3], "stu-1"), 500)
	e.ok("PrepareCorrection of an edit", err)
	e.commitEdit(c, targets, 510)
	want := map[string]tenant.DatasetMemberState{}
	for _, f := range a.files[3:6] {
		want[f.SOPInstanceUID] = tenant.DatasetSuperseded
	}
	m := states("after an edit", want)[a.files[3].SOPInstanceUID]
	if m.CurrentRevision != 2 || m.Correction != c.ID || m.Instance.ArchivedSHA256 == m.SHA256 {
		e.Errorf("a replaced member is %+v, want revision 2 by %s", m, c.ID)
	}
	// A snapshot made now names the revision served now.
	now := e.makeDataset(newDataset("after"))
	revised := 0
	for _, m := range e.datasetMembers(now.ID, false, 100) {
		if m.Revision == 2 && m.State == tenant.DatasetCurrent && m.Size == 900 {
			revised++
		}
	}
	if revised != 3 {
		e.Errorf("a snapshot made after the edit names %d members at revision 2, want 3", revised)
	}

	// Study 2 is deleted, undone, deleted again and purged.
	del := e.prepareDelete(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-2"}, 600)
	e.commit(del.ID, 610, nil)
	for _, f := range b.files {
		want[f.SOPInstanceUID] = tenant.DatasetWithdrawn
	}
	if m := states("after a delete", want)[b.files[0].SOPInstanceUID]; m.Correction != del.ID || m.CurrentRevision != 0 || m.Instance.Key != "" {
		e.Errorf("a deleted member is %+v, want its correction %s and no place", m, del.ID)
	}
	_, err = e.p.UndoCorrection(e.ctx, del.ID, "the wrong study", at(620), e.audit(), nil)
	e.ok("UndoCorrection", err)
	for _, f := range b.files {
		delete(want, f.SOPInstanceUID)
	}
	states("after the undo", want)
	del = e.prepareDelete(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-2"}, 700)
	e.commit(del.ID, 710, nil)
	e.purgeNow(del.ID, 720)
	for _, f := range b.files {
		want[f.SOPInstanceUID] = tenant.DatasetWithdrawn
	}
	states("after the purge", want)

	gone := e.audit()
	e.ok("DeleteDataset", e.p.DeleteDataset(e.ctx, "kept", gone))
	if !e.auditIDs()[gone.ID] {
		e.Error("a deleted snapshot wrote no audit entry")
	}
	_, err = e.p.Dataset(e.ctx, "kept")
	e.wantKind("a deleted snapshot", err, fault.NotFound)
	again := e.audit()
	e.wantKind("a second delete", e.p.DeleteDataset(e.ctx, "kept", again), fault.NotFound)
	if e.auditIDs()[again.ID] {
		e.Error("a delete of no snapshot wrote its audit entry")
	}
	// The id is free and none of the deleted snapshot's members is left to it.
	one := newDataset("kept")
	one.Level, one.UIDs = "", []string{a.files[0].SOPInstanceUID}
	e.wantMembers(e.makeDataset(one), a.files[0])
}

// testDatasetMasked guards what a masked key makes and reads: only instances
// a profile de-identified in a series that holds none archived as received; a
// UID of another answered as one the tenant lacks; and a member that stops
// being readable left out of every page, with the totals then withheld.
func testDatasetMasked(e *cenv) {
	e.createReceiver("recv", "store", 11112)
	v, _, err := e.p.CreateProfileVersion(e.ctx, newVersion("research", "one"), at(0), e.audit(), nil)
	e.ok("CreateProfileVersion", err)
	e.profile = v.Ref()
	clean := e.archive("recv", 1, 2, 2, 0, at(0), "stu-1")
	e.finish(clean)
	e.profile = tenant.ProfileRef{}
	plain := e.archive("recv", 2, 1, 2, 10000, at(100), "stu-2")
	e.finish(plain)

	n := newDataset("masked")
	n.Masked = true
	d := e.makeDataset(n)
	for _, m := range e.wantMembers(d, clean.files...) {
		if m.Profile != v.Ref() {
			e.Errorf("a member de-identified by %v names %v", v.Ref(), m.Profile)
		}
	}
	withheld := func(when, id string, want bool) {
		e.Helper()
		if got, err := e.p.DatasetWithheld(e.ctx, id); err != nil || got != want {
			e.Errorf("%s the snapshot %s is withheld %v, %v; want %v", when, id, got, err, want)
		}
	}
	withheld("made masked", "masked", false)
	var said []string
	for _, uid := range []string{plain.files[0].SOPInstanceUID, plain.files[0].SeriesUID, plain.files[0].StudyUID, "2.25.424242"} {
		bad := newDataset("bad")
		bad.Level, bad.Masked, bad.UIDs = "", true, []string{uid}
		_, err := e.p.CreateDataset(e.ctx, bad, e.audit())
		e.wantKind("a masked snapshot of "+uid, err, fault.NotFound)
		said = append(said, strings.ReplaceAll(fmt.Sprint(err), uid, "UID"))
	}
	for _, s := range said {
		if s != said[3] {
			e.Errorf("a masked key is told %q of an instance archived as received and %q of none", s, said[3])
		}
	}
	e.makeDataset(newDataset("every"))
	withheld("with members as received", "every", true)
	if got := e.datasetMembers("every", true, 3); len(got) != 4 {
		e.Errorf("a masked key reads %d members of a snapshot of every instance, want the 4 de-identified", len(got))
	}

	// An instance archived as received joins the first series: its members,
	// which the masked key read until now, are no longer its to read.
	e.finish(e.archive("recv", 1, 1, 1, 5000, at(200), "stu-1"))
	withheld("a series as received", "masked", true)
	for _, m := range e.datasetMembers("masked", true, 1) {
		if m.SeriesUID == clean.files[0].SeriesUID {
			e.Errorf("a masked key reads %s of a series that holds an instance as received", m.SOPInstanceUID)
		}
	}
	if got := e.datasetMembers("masked", true, 1); len(got) != 2 || !got[0].StudyAsReceived {
		e.Errorf("a masked key reads %d members, want the other series' 2, of a study marked as received", len(got))
	}
}

// testDatasetBoundHoldsAtOnce guards the bound on a tenant's snapshots
// against creates that arrive together.
func testDatasetBoundHoldsAtOnce(e *cenv) {
	e.setupTwo()
	e.raceToTheBound("dataset snapshot", func(owner string, n int, audit master.AuditEntry) error {
		d := newDataset(fmt.Sprintf("race-%d", n))
		d.By, d.MaxDatasets = owner, int64(n/raceCreates+1)
		_, err := e.p.CreateDataset(e.ctx, d, audit)
		return err
	})
}

// testRebuildKeepsDatasets guards that a rebuild of the catalog leaves a
// snapshot as it was, its members found again in the new catalog.
func testRebuildKeepsDatasets(e *renv) {
	e.rebuildSetup()
	d, err := e.p.CreateDataset(e.ctx, newDataset("kept"), e.audit())
	e.ok("CreateDataset", err)
	read := func() []tenant.DatasetMemberNow {
		return allPages(e.penv, 100, func(pg master.Page) ([]tenant.DatasetMemberNow, string, error) {
			return e.p.ListDatasetMembers(e.ctx, "kept", false, pg)
		})
	}
	before := read()
	e.createRebuild("rb-1", tenant.RebuildReplace)
	w := e.claimRebuild(at(60))
	e.build(w, e.liveSeries(), 1000)
	_, err = e.p.ActivateCatalog(e.ctx, w.Fence(), at(80))
	e.ok("ActivateCatalog", err)
	e.ok("DropShadow", e.p.DropShadow(e.ctx, "rb-1"))
	e.ok("CompleteWork", e.p.CompleteWork(e.ctx, w.Fence(), at(81), nil))
	if got, err := e.p.Dataset(e.ctx, "kept"); err != nil || got != d {
		e.Fatalf("after a rebuild the snapshot is %+v, %v; want %+v", got, err, d)
	}
	after := read()
	if len(after) != len(before) || len(after) == 0 {
		e.Fatalf("after a rebuild the snapshot lists %d members, want %d", len(after), len(before))
	}
	for i, m := range after {
		if m.DatasetMember != before[i].DatasetMember || m.State != tenant.DatasetCurrent {
			e.Errorf("after a rebuild member %d is %+v, want %+v, current", i, m, before[i].DatasetMember)
		}
	}
}

// DatasetStore is a store a test of snapshots runs on, and what sets the
// step called inside the transaction that makes one.
type DatasetStore struct {
	Store   EventStore
	SetStep func(func(done string))
	// Inside says another change commits while that transaction runs, rather
	// than wait for its end.
	Inside bool
}

// RunDatasetMoments runs the tests that a snapshot of more than a thousand
// members is of one moment and is made whole or not at all, on stores whose
// transaction calls back between its statements.
func RunDatasetMoments(t *testing.T, open func(tb testing.TB, id string) DatasetStore) {
	setup := func(t *testing.T) (*cenv, DatasetStore, []tenant.ReceivedFile) {
		s := open(t, SuiteTenant)
		e := &cenv{senv: &senv{eenv: &eenv{penv: &penv{env: &env{T: t, s: s.Store, ctx: context.Background()}, p: s.Store}, ev: s.Store}}}
		e.createReceiver("recv", "store", 11112)
		a, b := e.archive("recv", 1, 1, 960, 0, at(0), "stu-1"), e.archive("recv", 2, 2, 40, 10000, at(10), "stu-2")
		e.finish(a)
		e.finish(b)
		return e, s, append(b.files, a.files...)
	}
	for _, at := range []string{"fixed", "named", "written"} {
		t.Run("ChangedWhile/"+at, func(t *testing.T) {
			t.Parallel()
			e, s, files := setup(t)
			testDatasetOfOneMoment(e, s, files, at)
		})
	}
	t.Run("CanceledLeavesNothing", func(t *testing.T) {
		t.Parallel()
		e, s, files := setup(t)
		testDatasetCanceled(e, s, files)
	})
}

// testDatasetOfOneMoment guards that a snapshot is the catalog at the moment
// it records: while it is made, at each point between its statements (step), a
// replace of one series, a delete of another and the archiving of a study are
// published, and none of the three is in it. Where one writer runs at a time
// they are published once it ended; where many do, they commit inside it.
func testDatasetOfOneMoment(e *cenv, s DatasetStore, files []tenant.ReceivedFile, step string) {
	target := func(i int) tenant.CorrectionTarget {
		return tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-2", Series: "ser-" + files[i*40].SeriesUID}
	}
	edit, targets, err := e.prepareEdit(target(0), 500)
	e.ok("PrepareCorrection of an edit", err)
	del := e.prepareDelete(target(1), 505)
	changed := make(chan struct{})
	started := false
	change := func() {
		if started {
			return
		}
		started = true
		go func() {
			defer close(changed)
			e.commitEdit(edit, targets, 510)
			e.commit(del.ID, 520, nil)
			e.finish(e.archive("recv", 3, 1, 5, 90000, at(530), "stu-3"))
		}()
		wait := time.Second
		if s.Inside {
			wait = time.Minute
		}
		select {
		case <-changed:
			if !s.Inside {
				e.Error("a change was published inside the only writer's transaction")
			}
		case <-time.After(wait):
			if s.Inside {
				e.Error("the changes were not published while the snapshot was made")
			}
		}
	}
	d := newDataset("moment")
	asked := 0
	d.Now = func() time.Time {
		// Asked for the count first, then as soon as the transaction's view is
		// fixed.
		if asked++; asked == 2 && step == "fixed" {
			change()
		}
		return at(50)
	}
	s.SetStep(func(done string) {
		if done == step {
			change()
		}
	})
	made, err := e.p.CreateDataset(e.ctx, d, e.audit())
	e.ok("CreateDataset while the catalog changes", err)
	s.SetStep(nil)
	if !started {
		e.Fatalf("nothing changed at %q, so the test proves nothing", step)
	}
	<-changed
	counts := map[tenant.DatasetMemberState]int{}
	for _, m := range e.wantMembers(made, files...) {
		counts[m.State]++
	}
	if counts[tenant.DatasetCurrent] != 960 || counts[tenant.DatasetSuperseded] != 40 || counts[tenant.DatasetWithdrawn] != 40 {
		e.Errorf("after the changes the members are %v, want 960 current, 40 superseded and 40 withdrawn", counts)
	}
}

// testDatasetCanceled guards that a snapshot whose caller goes away while it
// is made leaves no row of itself and no audit entry, and that it is then
// made again under the same id.
func testDatasetCanceled(e *cenv, s DatasetStore, files []tenant.ReceivedFile) {
	for _, step := range []string{"named", "written"} {
		ctx, cancel := context.WithCancel(e.ctx)
		s.SetStep(func(done string) {
			if done == step {
				cancel()
			}
		})
		audit := e.audit()
		_, err := e.p.CreateDataset(ctx, newDataset("again"), audit)
		cancel()
		if err == nil {
			e.Fatalf("a snapshot canceled once %s was made", step)
		}
		if _, err := e.p.Dataset(e.ctx, "again"); fault.KindOf(err) != fault.NotFound {
			e.Errorf("canceled once %s, the snapshot reads %v", step, err)
		}
		if e.auditIDs()[audit.ID] {
			e.Errorf("canceled once %s, the snapshot wrote its audit entry", step)
		}
	}
	s.SetStep(nil)
	// Members left by the canceled ones would hold the new one's places.
	e.wantMembers(e.makeDataset(newDataset("again")), files...)
}

// testDatasetMoved guards a snapshot whose study was moved to another
// patient: its members keep the patient they were of, each says who holds it
// now, and it is withheld from a masked key, which the catalog no longer
// answers the first patient's id for it; the members of no moved study are as
// they were.
func testDatasetMoved(e *cenv) {
	v, _, err := e.p.CreateProfileVersion(e.ctx, newVersion("research", "one"), at(0), e.audit(), nil)
	e.ok("CreateProfileVersion", err)
	e.profile = v.Ref()
	moved, _ := e.setupMove()
	n := newDataset("moved")
	n.Masked = true
	d := e.makeDataset(n)
	if got, err := e.p.DatasetWithheld(e.ctx, d.ID); err != nil || got {
		e.Fatalf("before the move the snapshot is withheld %v, %v", got, err)
	}
	c, _, err := e.prepareMove(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1"}, "pat-02", 600)
	e.ok("prepare the move", err)
	e.commitMove(c, 602)
	ofMoved := 0
	for _, m := range e.datasetMembers(d.ID, true, 3) {
		if m.PatientID == "" || m.NowPatientID == "" {
			e.Errorf("%s is of patient %q, now %q", m.SOPInstanceUID, m.PatientID, m.NowPatientID)
		}
		is := m.StudyUID == moved.files[0].StudyUID
		if is {
			ofMoved++
		}
		if (m.NowPatientID != m.PatientID) != is {
			e.Errorf("%s, of the moved study %v, is of patient %s and now of %s", m.SOPInstanceUID, is, m.PatientID, m.NowPatientID)
		}
	}
	if ofMoved != len(moved.files) {
		e.Errorf("%d members are of the moved study, want %d", ofMoved, len(moved.files))
	}
	if got, err := e.p.DatasetWithheld(e.ctx, d.ID); err != nil || !got {
		e.Errorf("after the move the snapshot is withheld %v, %v; want true", got, err)
	}
}
