// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"fmt"
	"slices"
	"sync"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// What becomes of a prepared record when files are archived, when its expiry
// passes, and when many callers meet at once.

// commitOf returns the commit of the instances ins, as openForIDs answers
// them, of the reception r under the labels p with the ids given.
func commitOf(r tenant.Reception, n int, p label.Path, ids tenant.CatalogIDs, ins []tenant.ConfirmedInstance) tenant.SeriesCommit {
	return tenant.SeriesCommit{ReceptionID: r.ID, StudyUID: r.StudyUID, SeriesUID: seriesOf(n, 0), PatientLabel: p.Patient, StudyLabel: p.Study,
		SeriesLabel: p.Series, IDs: ids, Storage: "store", ManifestSHA256: sum(6000 + n), At: at(970 + n), Instances: ins}
}

// archiveAs archives one instance of study n under the labels, with the ids.
func (e *penv) archiveAs(n int, patient, study string, ids tenant.CatalogIDs) {
	e.Helper()
	r, ins, p := e.openForIDs(n, 1, patient, study)
	_, err := e.p.CommitSeries(e.ctx, commitOf(r, n, p, ids, ins))
	e.ok("CommitSeries", err)
}

// freshIDs returns new ids for a study's rows.
func freshIDs() tenant.CatalogIDs {
	return tenant.CatalogIDs{Patient: tenant.NewPatientID(), Study: tenant.NewStudyID(), Series: tenant.NewSeriesID()}
}

// wantStudyState fails unless the prepared study of the id is at the state,
// and returns it.
func (e *penv) wantStudyState(what, id string, want tenant.PreparedState) tenant.PreparedStudy {
	e.Helper()
	s, err := e.p.PreparedStudy(e.ctx, id)
	e.ok("PreparedStudy "+what, err)
	if s.State != want {
		e.Fatalf("%s: the study is %s, want %s", what, s.State, want)
	}
	return s
}

// testPreparedFilled guards the commit that archives a prepared study's first
// files: the catalog's rows take the prepared ids, and the study's and its
// patient's records are filled in the same transaction, so a commit refused
// fills nothing; a later commit changes them no more; another study prepared
// under the patient still waits; and a filled record is matched to nothing,
// cannot be removed, and frees no label or UID the catalog now holds.
func testPreparedFilled(e *penv) {
	e.createReceiver("recv-a", "store", 11112)
	s := e.prepare(newPreparedStudy("pat-01", "stu-1", 1, 10))
	next := e.prepare(newPreparedStudy("pat-01", "stu-2", 2, 11))
	ids := tenant.CatalogIDs{Patient: s.PatientID, Study: s.ID, Series: tenant.NewSeriesID()}
	r, ins, p := e.openForIDs(1, 2, "pat-01", "stu-1")
	unclaimed := ins[1]
	unclaimed.SOPInstanceUID = uidOf(3, 777777)
	if _, err := e.p.CommitSeries(e.ctx, commitOf(r, 1, p, ids, []tenant.ConfirmedInstance{ins[0], unclaimed})); err == nil {
		e.Fatal("a commit of an instance never claimed was taken; the check would prove nothing")
	}
	e.wantStudyState("after a refused commit", s.ID, tenant.PreparedWaiting)
	first := commitOf(r, 1, p, ids, ins[:1])
	_, err := e.p.CommitSeries(e.ctx, first)
	e.ok("CommitSeries", err)
	if got := e.rowIDs(p); got != ids {
		e.Errorf("the catalog's rows have the ids %+v, want the prepared %+v", got, ids)
	}
	filled := e.wantStudyState("after the commit", s.ID, tenant.PreparedFilled)
	if !filled.Filled.Equal(first.At) || filled.Label != "stu-1" {
		e.Errorf("the filled study is %+v, want filled at %v", filled, first.At)
	}
	pat, err := e.p.PreparedPatient(e.ctx, s.PatientID)
	if err != nil || pat.State != tenant.PreparedFilled || !pat.Filled.Equal(first.At) {
		e.Errorf("the filled study's patient is %+v, %v", pat, err)
	}
	e.wantStudyState("the other study of the patient", next.ID, tenant.PreparedWaiting)
	second := commitOf(r, 1, p, ids, ins[1:])
	second.At = at(2000)
	_, err = e.p.CommitSeries(e.ctx, second)
	e.ok("CommitSeries of the rest", err)
	if again := e.wantStudyState("after a second commit", s.ID, tenant.PreparedFilled); again != filled {
		e.Errorf("a second commit left %+v, want %+v", again, filled)
	}

	if got := e.matches(joinDigest(2), 2100); len(got) != 0 {
		e.Errorf("a filled study is matched: %v", got)
	}
	_, err = e.p.RemovePreparedStudy(e.ctx, s.ID, e.audit(), nil)
	e.wantPrecondition("removing a filled study", err)
	_, err = e.p.RemovePreparedPatient(e.ctx, s.PatientID, e.audit(), nil)
	e.wantPrecondition("removing a filled patient", err)
	_, err = e.p.BindPreparedStudy(e.ctx, s.ID, preparedUID(8), mintedAs(1), at(2100), e.audit(), nil)
	e.wantPrecondition("binding a filled study", err)
	for what, c := range map[string]tenant.NewPreparedStudy{
		"labels archived":               newPreparedStudy("pat-01", "STU-1", 3, 2100),
		"a UID archived":                newPreparedStudy("pat-09", "stu-9", 1, 2100),
		"an archived patient's variant": newPreparedStudy("PAT-01", "stu-9", 3, 2100),
		"a UID archived as received": func() tenant.NewPreparedStudy {
			c := newPreparedStudy("pat-09", "stu-9", 8, 2100)
			c.UID = tenant.NewPreparedUID(joinDigest(800), joinDigest(801), "2.25.8000", uidOf(1, 1))
			return c
		}(),
	} {
		_, err := e.p.CreatePreparedStudy(e.ctx, c, e.audit(), nil)
		e.wantKind("a study of "+what, err, fault.Conflict)
	}
	_, err = e.p.CreatePreparedPatient(e.ctx, newPreparedPatient("pat-01", 2100), e.audit(), nil)
	e.wantKind("a patient archived", err, fault.Conflict)
	if joined := e.prepare(newPreparedStudy("pat-01", "stu-3", 3, 2100)); joined.PatientID != s.PatientID {
		e.Errorf("a study prepared under an archived patient is of %s, want %s", joined.PatientID, s.PatientID)
	}

	// The next study's commit fills its record, its patient's filled already.
	e.archiveAs(2, "pat-01", "stu-2", tenant.CatalogIDs{Patient: s.PatientID, Study: next.ID, Series: tenant.NewSeriesID()})
	e.wantStudyState("the second study", next.ID, tenant.PreparedFilled)
}

// testPreparedArchivedElsewhere guards the records a commit left behind, one
// already on its way when they were made: a study arriving is refused while
// its reception is open; one whose UID, or whose patient's label, the catalog
// holds under another id is ended with its cause and one audit entry, its
// waiting studies following the archived patient; and a study the catalog
// does not hold is left waiting whatever the sweep was told.
func testPreparedArchivedElsewhere(e *penv) {
	e.createReceiver("recv-a", "store", 11112)
	s := e.prepare(newPreparedStudy("pat-01", "stu-1", 1, 10))
	kept := e.prepare(newPreparedStudy("pat-01", "stu-2", 2, 11))
	other := freshIDs()
	e.archiveAs(1, "pat-01", "stu-rule", other)
	e.openReception("recv-a", 3, at(900))
	_, err := e.p.CreatePreparedStudy(e.ctx, newPreparedStudy("pat-03", "stu-3", 3, 901), e.audit(), nil)
	e.wantPrecondition("a study arriving", err)

	n, err := e.p.ReconcilePrepared(e.ctx, at(1000), 10, e.endAudit)
	if err != nil || n != 3 {
		e.Errorf("ReconcilePrepared changed %d (%v), want the patient and its two studies", n, err)
	}
	p, err := e.p.PreparedPatient(e.ctx, s.PatientID)
	e.ok("PreparedPatient", err)
	if p.State != tenant.PreparedExpired || p.Cause != tenant.PreparedArchivedElsewhere {
		e.Errorf("the patient archived under another id is %+v", p)
	}
	if got := e.wantStudyState("the patient's other study", kept.ID, tenant.PreparedWaiting); got.PatientID != other.Patient {
		e.Errorf("the study waiting is of the patient %s, want the archived one %s", got.PatientID, other.Patient)
	}
	found := e.matches(joinDigest(2), 1000)
	if !slices.Equal(found, []string{s.ID}) {
		e.Fatalf("the archived UID finds %v, want the study prepared for it", found)
	}
	told := []tenant.ArchivedElsewhere{{ID: s.ID, StudyUID: uidOf(1, 1)}, {ID: kept.ID, StudyUID: uidOf(1, 2)}, {ID: tenant.NewStudyID(), StudyUID: uidOf(1, 1)}}
	for i, want := range []int{1, 0} {
		if n, err := e.p.EndPreparedStudies(e.ctx, told, at(1001), e.endAudit); err != nil || n != want {
			e.Errorf("pass %d ended %d studies (%v), want %d", i+1, n, err, want)
		}
	}
	if got := e.wantStudyState("the study archived elsewhere", s.ID, tenant.PreparedExpired); got.Cause != tenant.PreparedArchivedElsewhere {
		e.Errorf("its cause is %q", got.Cause)
	}
	e.wantStudyState("the study not archived", kept.ID, tenant.PreparedWaiting)
	for _, id := range []string{s.ID, s.PatientID} {
		if got := e.endsOf(id); !slices.Equal(got, []string{string(tenant.PreparedArchivedElsewhere)}) {
			e.Errorf("the entries of the end of %s give the causes %v, want one", id, got)
		}
	}
	// Its labels are free; its UID is the catalog's.
	e.prepare(newPreparedStudy("pat-01", "stu-1", 5, 1100))
}

// testPreparedExpires guards the expiry: at it, and not before, a waiting
// record is removed with one audit entry and its labels and UID are free; a
// patient stays while a study of it waits; one ended before is removed with no
// second entry; and a filled record stays.
func testPreparedExpires(e *penv) {
	e.createReceiver("recv-a", "store", 11112)
	make := func(patient, study string, n, expires int) tenant.PreparedStudy {
		s := newPreparedStudy(patient, study, n, n)
		s.Expires = at(expires)
		return e.prepare(s)
	}
	short, long := make("pat-01", "stu-1", 1, 2000), make("pat-01", "stu-2", 2, 5000)
	filled := make("pat-02", "stu-1", 3, 2000)
	e.archiveAs(3, "pat-02", "stu-1", tenant.CatalogIDs{Patient: filled.PatientID, Study: filled.ID, Series: tenant.NewSeriesID()})
	elsewhere := make("pat-02", "stu-9", 4, 2000)
	e.archiveAs(4, "pat-02", "stu-rule", tenant.CatalogIDs{Patient: filled.PatientID, Study: tenant.NewStudyID(), Series: tenant.NewSeriesID()})
	if n, err := e.p.EndPreparedStudies(e.ctx, []tenant.ArchivedElsewhere{{ID: elsewhere.ID, StudyUID: uidOf(1, 4)}}, at(1500), e.endAudit); err != nil || n != 1 {
		e.Fatalf("EndPreparedStudies ended %d (%v), want 1", n, err)
	}
	sweep := func(seconds, want int) {
		e.Helper()
		e.trustClock(seconds)
		if n, err := e.p.RemoveExpiredPrepared(e.ctx, at(seconds), 10, e.endAudit); err != nil || n != want {
			e.Errorf("the pass at %d removed %d (%v), want %d", seconds, n, err, want)
		}
	}
	sweep(1999, 0)
	sweep(2000, 2)
	sweep(2000, 0)
	for _, id := range []string{short.ID, elsewhere.ID} {
		if _, err := e.p.PreparedStudy(e.ctx, id); fault.KindOf(err) != fault.NotFound {
			e.Errorf("the expired study %s is still there: %v", id, err)
		}
	}
	if got := e.endsOf(short.ID); !slices.Equal(got, []string{string(tenant.PreparedNothingArrived)}) {
		e.Errorf("the entries of the expired study give the causes %v", got)
	}
	if got := e.endsOf(elsewhere.ID); len(got) != 1 {
		e.Errorf("the study ended before has %d entries, want its first alone: %v", len(got), got)
	}
	e.wantStudyState("the study not due", long.ID, tenant.PreparedWaiting)
	e.wantStudyState("the study filled", filled.ID, tenant.PreparedFilled)
	if _, err := e.p.PreparedPatient(e.ctx, long.PatientID); err != nil {
		e.Errorf("the patient a study waits under was removed: %v", err)
	}
	make("pat-01", "stu-1", 1, 5000)
	sweep(5000, 3)
}

// atOnce runs f for each of n callers at once, between the stores given in
// turn, and returns their errors.
func (e *penv) atOnce(n int, stores []tenant.Pipeline, f func(p tenant.Pipeline, i int) error) []error {
	errs := make([]error, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range n {
		wg.Go(func() {
			<-start
			errs[i] = whileBusy(func() error { return f(stores[i%len(stores)], i) })
		})
	}
	close(start)
	wg.Wait()
	return errs
}

// wantTaken fails unless exactly want of the errors are nil and each other has
// the kind.
func (e *penv) wantTaken(what string, errs []error, want int, kind fault.Kind) {
	e.Helper()
	taken := 0
	for _, err := range errs {
		switch {
		case err == nil:
			taken++
		case fault.KindOf(err) != kind:
			e.Errorf("%s: a caller is refused with %v, want %v", what, err, kind)
		}
	}
	if taken != want {
		e.Errorf("%s: %d of %d callers at once were taken, want %d", what, taken, len(errs), want)
	}
}

// countPrepared counts the tenant's prepared studies and patients.
func (e *penv) countPrepared() (studies, patients int) {
	e.Helper()
	s := allPages(e, 100, func(pg master.Page) ([]tenant.PreparedStudy, string, error) {
		return e.p.ListPreparedStudies(e.ctx, tenant.PreparedFilter{}, pg)
	})
	p := allPages(e, 100, func(pg master.Page) ([]tenant.PreparedPatient, string, error) {
		return e.p.ListPreparedPatients(e.ctx, tenant.PreparedFilter{}, pg)
	})
	return len(s), len(p)
}

// testPreparedAtOnce guards a label, a UID and the bound against callers at
// once, on two instances of the store: one of many is taken and the rest are
// Conflicts, whether they share the labels, the labels but for case, or the
// UID; and no more than the bound wait, however many ask.
func testPreparedAtOnce(e *penv, other tenant.Pipeline) {
	const callers = 12
	stores := []tenant.Pipeline{e.p, other}
	create := func(what string, of func(i int) tenant.NewPreparedStudy) []error {
		return e.atOnce(callers, stores, func(p tenant.Pipeline, i int) error {
			_, err := p.CreatePreparedStudy(e.ctx, of(i), e.audit(), nil)
			return err
		})
	}
	labels := []string{"stu-1", "STU-1", "Stu-1"}
	e.wantTaken("the same labels", create("labels", func(i int) tenant.NewPreparedStudy {
		return newPreparedStudy("pat-01", labels[i%len(labels)], 100+i, 10)
	}), 1, fault.Conflict)
	e.wantTaken("the same UID", create("UID", func(i int) tenant.NewPreparedStudy {
		return newPreparedStudy("pat-02", fmt.Sprintf("stu-%d", i), 200, 10)
	}), 1, fault.Conflict)
	e.wantTaken("the same patient", e.atOnce(callers, stores, func(p tenant.Pipeline, _ int) error {
		_, err := p.CreatePreparedPatient(e.ctx, newPreparedPatient("pat-03", 10), e.audit(), nil)
		return err
	}), 1, fault.Conflict)
	if s, p := e.countPrepared(); s != 2 || p != 3 {
		e.Errorf("%d studies and %d patients are prepared, want 2 and 3", s, p)
	}
	e.wantTaken("a bound of 5 with 2 waiting", create("bound", func(i int) tenant.NewPreparedStudy {
		s := newPreparedStudy("pat-01", fmt.Sprintf("bounded-%d", i), 300+i, 10)
		s.MaxWaiting = 5
		return s
	}), 3, fault.Precondition)
	if s, _ := e.countPrepared(); s != 5 {
		e.Errorf("%d studies wait past a bound of 5", s)
	}
}

// testPreparedMeetsCommit guards a create and a removal that race a commit.
// A study prepared while files of its UID are archived under other labels is
// either refused, or found and ended by the sweep: never left waiting for a
// study the catalog holds. A record removed while a commit takes its ids is
// either gone or filled: never waiting beside the catalog's row of its id.
func testPreparedMeetsCommit(e *penv, other tenant.Pipeline) {
	e.createReceiver("recv-a", "store", 11112)
	const rounds = 8
	for n := range rounds {
		prepared := newPreparedStudy(fmt.Sprintf("pat-new-%d", n), "stu-1", n, 10)
		var made error
		var wg sync.WaitGroup
		create := func() {
			made = whileBusy(func() error {
				_, err := other.CreatePreparedStudy(e.ctx, prepared, e.audit(), nil)
				return err
			})
		}
		patient := fmt.Sprintf("pat-%d", n)
		switch n % 3 {
		case 0: // Just before the files, whose labels were read already.
			create()
			e.ok("a create before the files", made)
			e.archiveAs(n, patient, "stu-rule", freshIDs())
		case 1: // Beside the commit alone: the reception is open, or its study archived.
			r, ins, p := e.openForIDs(n, 1, patient, "stu-rule")
			wg.Go(create)
			_, err := e.p.CommitSeries(e.ctx, commitOf(r, n, p, freshIDs(), ins))
			wg.Wait()
			e.ok("CommitSeries racing a create", err)
			if made == nil {
				e.Errorf("round %d: a study was prepared while its files were committed", n)
			}
		default: // Beside the whole of it.
			wg.Go(create)
			e.archiveAs(n, patient, "stu-rule", freshIDs())
			wg.Wait()
		}
		if made != nil {
			if k := fault.KindOf(made); k != fault.Conflict && k != fault.Precondition {
				e.Errorf("round %d: a create racing the commit answers %v", n, made)
			}
			continue
		}
		var told []tenant.ArchivedElsewhere
		for _, id := range e.matches(joinDigest(2*n), 1000) {
			told = append(told, tenant.ArchivedElsewhere{ID: id, StudyUID: uidOf(1, n)})
		}
		if ended, err := e.p.EndPreparedStudies(e.ctx, told, at(1000), e.endAudit); err != nil || ended != 1 {
			e.Errorf("round %d: the sweep ended %d studies (%v), want the one prepared", n, ended, err)
		}
		e.wantStudyState("a study archived elsewhere", prepared.ID, tenant.PreparedExpired)
	}

	for k := range rounds {
		n := 100 + k
		s := e.prepare(newPreparedStudy(fmt.Sprintf("pat-r%d", k), "stu-1", n, 10))
		var removed error
		var wg sync.WaitGroup
		r, ins, p := e.openForIDs(n, 1, s.PatientLabel, s.Label)
		remove := func() {
			removed = whileBusy(func() error {
				_, err := other.RemovePreparedStudy(e.ctx, s.ID, e.audit(), nil)
				return err
			})
		}
		if k%2 == 0 {
			remove()
		} else {
			wg.Go(remove)
		}
		_, err := e.p.CommitSeries(e.ctx, commitOf(r, n, p, tenant.CatalogIDs{Patient: s.PatientID, Study: s.ID, Series: tenant.NewSeriesID()}, ins))
		wg.Wait()
		e.ok("CommitSeries racing a removal", err)
		if removed == nil {
			if _, err := e.p.PreparedStudy(e.ctx, s.ID); fault.KindOf(err) != fault.NotFound {
				e.Errorf("round %d: the removed study is still there: %v", k, err)
			}
			continue
		}
		e.wantPrecondition("a removal after the commit", removed)
		e.wantStudyState("a study filled first", s.ID, tenant.PreparedFilled)
	}
}

// testRebuildKeepsPrepared guards the prepared records across a rebuild of the
// catalog: those waiting still wait and are found, and those filled or ended
// stay as they are. When the storages hold files archived for a study the database has
// waiting, as after an older backup is restored and the catalog rebuilt, the
// record is filled by the next look, not removed as one nothing arrived for.
func testRebuildKeepsPrepared(e *renv) {
	e.rebuildSetup()
	e.createReceiver("recv-a", "store", 11113)
	waiting := e.prepare(newPreparedStudy("pat-50", "stu-1", 50, 10))
	filled := e.prepare(newPreparedStudy("pat-60", "stu-1", 60, 11))
	e.archiveAs(60, "pat-60", "stu-1", tenant.CatalogIDs{Patient: filled.PatientID, Study: filled.ID, Series: tenant.NewSeriesID()})
	filled = e.wantStudyState("before the rebuild", filled.ID, tenant.PreparedFilled)
	// One ended, its study archived under other labels; it expires late enough
	// to outlast the sweep below.
	late := newPreparedStudy("pat-70", "stu-1", 70, 12)
	late.Expires = at(500000)
	ended := e.prepare(late)
	e.archiveAs(70, "pat-70", "stu-rule", freshIDs())
	e.reconcile(13)
	if n, err := e.p.EndPreparedStudies(e.ctx, []tenant.ArchivedElsewhere{{ID: ended.ID, StudyUID: uidOf(1, 70)}}, at(14), e.endAudit); err != nil || n != 1 {
		e.Fatalf("EndPreparedStudies ended %d (%v), want 1", n, err)
	}
	ended = e.wantStudyState("before the rebuild", ended.ID, tenant.PreparedExpired)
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
	held := e.liveSeries()
	rebuild("rb-1", 10, held)
	if got := e.wantStudyState("a rebuild", waiting.ID, tenant.PreparedWaiting); got != waiting {
		e.Errorf("after a rebuild the waiting study is %+v, want %+v", got, waiting)
	}
	if got := e.wantStudyState("a rebuild", filled.ID, tenant.PreparedFilled); got != filled {
		e.Errorf("after a rebuild the filled study is %+v, want %+v", got, filled)
	}
	if got := e.wantStudyState("a rebuild", ended.ID, tenant.PreparedExpired); got != ended {
		e.Errorf("after a rebuild the ended study is %+v, want %+v", got, ended)
	}
	if got := e.matches(joinDigest(100), 20); !slices.Equal(got, []string{waiting.ID}) {
		e.Errorf("after a rebuild the study waiting is found as %v", got)
	}
	if n, err := e.p.ReconcilePrepared(e.ctx, at(90), 10, e.endAudit); err != nil || n != 0 {
		e.Errorf("with nothing out of step ReconcilePrepared changed %d (%v)", n, err)
	}

	// The storages' files of pat-60 name the waiting study's ids.
	for i := range held {
		if held[i].series.StudyUID == uidOf(1, 60) {
			held[i].series.IDs.Patient, held[i].series.IDs.Study = waiting.PatientID, waiting.ID
		}
	}
	rebuild("rb-2", 100, held)
	_, err := e.changeStudy(relabelOf(waiting.ID, "stu-9", waiting.Updated, 120))
	e.wantPrecondition("a change of a waiting study the catalog has", err)
	if n, err := e.p.ReconcilePrepared(e.ctx, at(200000), 10, e.endAudit); err != nil || n != 2 {
		e.Errorf("ReconcilePrepared changed %d (%v), want the study and its patient", n, err)
	}
	e.wantStudyState("the study the storages hold", waiting.ID, tenant.PreparedFilled)
	e.trustClock(200000)
	if n, err := e.p.RemoveExpiredPrepared(e.ctx, at(200000), 10, e.endAudit); err != nil || n != 0 {
		e.Errorf("past every expiry the sweep removed %d (%v), want none: both are filled", n, err)
	}
	if got := e.endsOf(waiting.ID); len(got) != 0 {
		e.Errorf("the filled study has the entries of an end: %v", got)
	}
}
