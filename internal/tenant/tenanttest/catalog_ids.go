// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"errors"
	"fmt"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The stable ids of the catalog's patients, studies and series
// (tenant.CatalogIDReads, tenant.SeriesCommit.IDs): given when a row is first
// made, answered by every read, kept by every correction but a merge's
// absorbed patient, and found again by ResolveCatalogID.

// rowIDs are the ids of a series, its study and its patient as the
// catalog's reads answer them, by the series' labels.
func (e *penv) rowIDs(p label.Path) tenant.CatalogIDs {
	e.Helper()
	sc, err := e.p.CatalogSeries(e.ctx, p)
	e.ok("CatalogSeries "+p.Patient+"/"+p.Study+"/"+p.Series, err)
	return tenant.CatalogIDs{Patient: sc.PatientID, Study: sc.StudyID, Series: sc.ID}
}

// wantResolved fails unless ResolveCatalogID answers id as the row of level
// at the labels want.
func (e *penv) wantResolved(what, id, level string, want label.Path) tenant.CatalogRef {
	e.Helper()
	ref, err := e.p.ResolveCatalogID(e.ctx, id)
	e.ok("ResolveCatalogID "+what, err)
	if ref.Level != level || ref.Path != want {
		e.Fatalf("%s: the id %s names %+v, want the %s at %+v", what, id, ref, level, want)
	}
	return ref
}

// wantGone fails unless ResolveCatalogID answers id with a bare NotFound:
// no row holds it, and no merge absorbed it.
func (e *penv) wantGone(what, id string) {
	e.Helper()
	_, err := e.p.ResolveCatalogID(e.ctx, id)
	var m *tenant.Merged
	if fault.KindOf(err) != fault.NotFound || errors.As(err, &m) {
		e.Fatalf("%s: the id %s answers %v, want a bare not found", what, id, err)
	}
}

// testCatalogIDsGiven guards the ids every read answers: one of each level
// for each row, distinct, each child carrying its parents' (the study's
// patient and the series' study and patient), and a lookup by an id
// answering the labels a lookup by labels answers; a text that is not an id
// is Invalid and an id no row holds is NotFound.
func testCatalogIDsGiven(e *penv) {
	e.catalogTenant()
	seen := map[string]bool{}
	seriesList := allPages(e, 1000, func(pg master.Page) ([]tenant.CatalogSeries, string, error) {
		got, err := e.p.ListSeries(e.ctx, tenant.SeriesFilter{Order: tenant.OrderLabel}, pg)
		return got.Items, got.Next, err
	})
	if len(seriesList) == 0 {
		e.Fatal("the catalog tenant lists no series")
	}
	for _, sc := range seriesList {
		ids := tenant.CatalogIDs{Patient: sc.PatientID, Study: sc.StudyID, Series: sc.ID}
		if err := ids.Validate(); err != nil || ids.IsZero() {
			e.Fatalf("the series %s/%s/%s has the ids %+v: %v", sc.PatientLabel, sc.StudyLabel, sc.Label, ids, err)
		}
		if seen[sc.ID] {
			e.Fatalf("two series have the id %s", sc.ID)
		}
		seen[sc.ID] = true
		path := label.Path{Patient: sc.PatientLabel, Study: sc.StudyLabel, Series: sc.Label}
		ref := e.wantResolved("a series", sc.ID, "series", path)
		if ref.IDs != ids {
			e.Fatalf("the series' id resolves with the ids %+v, the series' read answers %+v", ref.IDs, ids)
		}
		se, err := e.p.CatalogStudy(e.ctx, sc.PatientLabel, sc.StudyLabel)
		e.ok("CatalogStudy", err)
		if se.ID != sc.StudyID || se.PatientID != sc.PatientID {
			e.Fatalf("the study answers the ids %s of %s, its series names %s of %s", se.ID, se.PatientID, sc.StudyID, sc.PatientID)
		}
		e.wantResolved("a study", se.ID, "study", label.Path{Patient: sc.PatientLabel, Study: sc.StudyLabel})
		sub, err := e.p.CatalogPatient(e.ctx, sc.PatientLabel)
		e.ok("CatalogPatient", err)
		if sub.ID != sc.PatientID {
			e.Fatalf("the patient answers the id %s, its series names %s", sub.ID, sc.PatientID)
		}
		e.wantResolved("a patient", sub.ID, "patient", label.Path{Patient: sc.PatientLabel})
	}
	for _, bad := range []string{"", "pat-a", "pat_SHORT", "xyz_abcdefghijklmnop", "pat_abcdefghijklmno1"} {
		_, err := e.p.ResolveCatalogID(e.ctx, bad)
		e.wantKind(fmt.Sprintf("ResolveCatalogID of %q", bad), err, fault.Invalid)
	}
	e.wantGone("an id no row was given", tenant.NewSeriesID())
}

// openForIDs opens a reception at recv-a for study, with n instances in
// one series, identified with the labels patient and study and its
// instances claimed: what a commit then confirms.
func (e *penv) openForIDs(studyUID, n int, patient, study string) (tenant.Reception, []tenant.ConfirmedInstance, label.Path) {
	e.Helper()
	r, _, err := e.p.OpenReception(e.ctx, "recv-a", uidOf(1, studyUID), e.id("rc"), at(900+studyUID))
	e.ok("OpenReception", err)
	var files []tenant.ReceivedFile
	for k := range n {
		uid := instanceOf(studyUID, 0, k)
		files = append(files, tenant.ReceivedFile{ReceptionID: r.ID, SOPInstanceUID: uid, SeriesUID: seriesOf(studyUID, 0), StudyUID: r.StudyUID,
			SOPClassUID: "1.2.840.10008.5.1.4.1.1.4", TransferSyntaxUID: "1.2.840.10008.1.2.1", Size: int64(700 + k), SHA256: sum(studyUID*1000 + k),
			Incoming: fmt.Sprintf("%s/%s.dcm", r.ID, uid), Caller: tenant.Caller{CallingAETitle: "SCANNER1", CalledAETitle: "ARCHIVE",
				Address: "192.0.2.7:51234"}, Association: "assoc1"})
	}
	_, err = e.p.AddReceivedFiles(e.ctx, files, at(901+studyUID), nil)
	e.ok("AddReceivedFiles", err)
	r, err = e.p.StepReception(e.ctx, tenant.ReceptionStep{ID: r.ID, From: r.State, Event: reception.Quiet, At: at(902 + studyUID)}, nil)
	e.ok("StepReception quiet", err)
	r, err = e.p.StepReception(e.ctx, tenant.ReceptionStep{ID: r.ID, From: r.State, Event: reception.Identify, At: at(903 + studyUID),
		PatientLabel: patient, StudyLabel: study, Storage: "store"}, nil)
	e.ok("StepReception identify", err)
	claims := make([]tenant.InstanceClaim, len(files))
	for i, f := range files {
		claims[i] = claimOf(f)
	}
	_, err = e.p.ClaimInstances(e.ctx, r.ID, claims, at(904+studyUID), nil)
	e.ok("ClaimInstances", err)
	path := label.Path{Patient: patient, Study: study, Series: "ser-ids"}
	var ins []tenant.ConfirmedInstance
	for _, f := range files {
		key, err := layout.InstanceKey(path, f.SOPInstanceUID)
		e.ok("InstanceKey", err)
		ins = append(ins, tenant.ConfirmedInstance{SOPInstanceUID: f.SOPInstanceUID, Key: key, Length: f.Size, Size: f.Size, ArchivedSHA256: f.SHA256})
	}
	return r, ins, path
}

// testCommitIDs guards a commit's ids (tenant.SeriesCommit.IDs): the rows it
// makes take them; a commit whose patient id is not the patient's the
// catalog holds is refused whole as ErrCatalogIDsMoved, a precondition that
// writes nothing; and a second commit of the series with the ids the first
// gave is taken, while one with another study id is refused.
func testCommitIDs(e *penv) {
	e.catalogTenant()
	held, err := e.p.CatalogPatient(e.ctx, "pat-a")
	e.ok("CatalogPatient", err)
	r, ins, path := e.openForIDs(60, 2, "pat-a", "stu-ids")
	commit := func(ids tenant.CatalogIDs, part []tenant.ConfirmedInstance) error {
		_, err := e.p.CommitSeries(e.ctx, tenant.SeriesCommit{ReceptionID: r.ID, StudyUID: r.StudyUID, SeriesUID: seriesOf(60, 0),
			PatientLabel: path.Patient, StudyLabel: path.Study, SeriesLabel: path.Series, IDs: ids, Storage: "store", ManifestSHA256: sum(6000),
			At: at(970), Instances: part})
		return err
	}
	want := tenant.CatalogIDs{Patient: held.ID, Study: tenant.NewStudyID(), Series: tenant.NewSeriesID()}
	wrong := want
	wrong.Patient = tenant.NewPatientID()
	err = commit(wrong, ins[:1])
	if !errors.Is(err, tenant.ErrCatalogIDsMoved) || fault.KindOf(err) != fault.Precondition {
		e.Fatalf("a commit naming another patient id answers %v, want a precondition with ErrCatalogIDsMoved", err)
	}
	if _, err := e.p.CatalogStudy(e.ctx, path.Patient, path.Study); fault.KindOf(err) != fault.NotFound {
		e.Fatalf("a refused commit left its study: %v", err)
	}
	e.wantGone("the study id of a refused commit", wrong.Study)
	e.ok("CommitSeries with the catalog's patient id", commit(want, ins[:1]))
	if got := e.rowIDs(path); got != want {
		e.Fatalf("the rows a commit made have the ids %+v, want those it gave %+v", got, want)
	}
	e.wantResolved("the series a commit made", want.Series, "series", path)
	other := want
	other.Study = tenant.NewStudyID()
	if err := commit(other, ins[1:]); !errors.Is(err, tenant.ErrCatalogIDsMoved) {
		e.Fatalf("a commit naming another study id than its study's answers %v", err)
	}
	e.ok("CommitSeries of the rest with the same ids", commit(want, ins[1:]))
	if sc, err := e.p.CatalogSeries(e.ctx, path); err != nil || sc.Instances != 2 || sc.ID != want.Series {
		e.Fatalf("after the second commit the series is %+v, %v", sc, err)
	}
}

// testIDsThroughCorrections guards what corrections do to the ids: a
// relabel keeps every id, the id resolving to the new labels; a study's
// move keeps the study's and its series' ids, and gives them the
// destination's patient id, an undo the source's again; a delete makes its
// rows' ids not found (never MERGED) and an undo brings them back as they
// were; the events of each name the rows by their ids beside the labels.
func testIDsThroughCorrections(e *cenv) {
	e.setupMove()
	series1 := allSeriesOf(e, "pat-01", "stu-1")[0]
	ids := e.rowIDs(series1)
	dest, err := e.p.CatalogPatient(e.ctx, "pat-02")
	e.ok("CatalogPatient pat-02", err)

	// A relabel of the study keeps every id.
	c, _, err := e.prepareRelabel(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1"}, "stu-7", 500)
	e.ok("PrepareCorrection of a relabel", err)
	e.commit(c.ID, 501, nil)
	relabeled := label.Path{Patient: "pat-01", Study: "stu-7", Series: series1.Series}
	if got := e.rowIDs(relabeled); got != ids {
		e.Fatalf("after a relabel the series has the ids %+v, want %+v", got, ids)
	}
	e.wantResolved("a relabeled study", ids.Study, "study", label.Path{Patient: "pat-01", Study: "stu-7"})
	if ch := e.changedEvents(); len(ch) == 0 || ch[len(ch)-1].StudyID != ids.Study || ch[len(ch)-1].PatientID != ids.Patient {
		e.Fatalf("the relabel's catalog_changed event names %+v, want the study %s", ch, ids.Study)
	}
	e.purgeNow(c.ID, 502)

	// A move keeps the study's and the series' ids; their patient id is
	// the destination's, and the source's again after the undo.
	m, _, err := e.prepareMove(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-7"}, "pat-02", 600)
	e.ok("PrepareCorrection of a move", err)
	e.commitMove(m, 602)
	moved := e.rowIDs(tenant.MovedPath(relabeled, "pat-02"))
	if moved.Series != ids.Series || moved.Study != ids.Study || moved.Patient != dest.ID {
		e.Fatalf("after a move the series has the ids %+v, want its own with the destination's patient %s", moved, dest.ID)
	}
	e.wantResolved("a moved study", ids.Study, "study", label.Path{Patient: "pat-02", Study: "stu-7"})
	if ev := e.moveEvents(); len(ev) == 0 {
		e.Fatal("a move wrote no event")
	} else if sm, ok := ev[len(ev)-1].(*tenant.StudyMoved); !ok || sm.StudyID != ids.Study || sm.FromPatientID != ids.Patient ||
		sm.ToPatientID != dest.ID {
		e.Fatalf("the move's event is %+v, want the study %s from %s to %s", ev[len(ev)-1], ids.Study, ids.Patient, dest.ID)
	}
	_, err = e.p.UndoCorrection(e.ctx, m.ID, "the right patient after all", at(610), e.audit(), nil)
	e.ok("UndoCorrection of a move", err)
	if got := e.rowIDs(relabeled); got != ids {
		e.Fatalf("after a move's undo the series has the ids %+v, want %+v", got, ids)
	}

	// A delete hides the ids; its undo brings them back.
	d := e.prepareDelete(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-7"}, 700)
	e.commit(d.ID, 702, nil)
	e.wantGone("a deleted study", ids.Study)
	e.wantGone("a deleted series", ids.Series)
	if ch := e.changedEvents(); len(ch) == 0 || ch[len(ch)-1].Correction != d.ID || ch[len(ch)-1].StudyID != ids.Study {
		e.Fatalf("the delete's catalog_changed event names %+v, want the study %s", ch, ids.Study)
	}
	_, err = e.p.UndoCorrection(e.ctx, d.ID, "deleted by mistake", at(710), e.audit(), nil)
	e.ok("UndoCorrection of a delete", err)
	if got := e.rowIDs(relabeled); got != ids {
		e.Fatalf("after a delete's undo the series has the ids %+v, want %+v", got, ids)
	}
	e.wantResolved("a study a delete's undo brought back", ids.Study, "study", label.Path{Patient: "pat-01", Study: "stu-7"})
}

// testIDsOfMerge guards a merge's ids: the surviving patient keeps its id
// and the merged studies and series theirs; the absorbed patient's id
// answers not found with a *tenant.Merged naming the survivor's id and the
// merge (ReasonMerged); the merge's event names both ids; an undo makes the
// absorbed patient again with its own id; and an id absorbed by a merge
// whose survivor was merged since names the last survivor.
func testIDsOfMerge(e *cenv) {
	e.setupMove()
	from, err := e.p.CatalogPatient(e.ctx, "pat-01")
	e.ok("CatalogPatient pat-01", err)
	into, err := e.p.CatalogPatient(e.ctx, "pat-02")
	e.ok("CatalogPatient pat-02", err)
	series2 := allSeriesOf(e, "pat-01", "stu-2")[0]
	ids := e.rowIDs(series2)
	c, _, err := e.prepareMove(tenant.CorrectionTarget{Patient: "pat-01"}, "pat-02", 500)
	e.ok("PrepareCorrection of a merge", err)
	e.commitMove(c, 600)
	_, err = e.p.ResolveCatalogID(e.ctx, from.ID)
	var merged *tenant.Merged
	if fault.KindOf(err) != fault.NotFound || !errors.As(err, &merged) || merged.Into != into.ID || merged.Correction != c.ID {
		e.Fatalf("the absorbed patient's id answers %v, want not found merged into %s by %s", err, into.ID, c.ID)
	}
	e.wantResolved("the surviving patient", into.ID, "patient", label.Path{Patient: "pat-02"})
	if got := e.rowIDs(tenant.MovedPath(series2, "pat-02")); got.Series != ids.Series || got.Study != ids.Study || got.Patient != into.ID {
		e.Fatalf("after the merge the series has the ids %+v, want its own under %s", got, into.ID)
	}
	if ev := e.moveEvents(); len(ev) != 1 {
		e.Fatalf("the merge wrote the events %+v", ev)
	} else if sm, ok := ev[0].(*tenant.PatientMerged); !ok || sm.FromPatientID != from.ID || sm.ToPatientID != into.ID {
		e.Fatalf("the merge's event is %+v, want %s into %s", ev[0], from.ID, into.ID)
	}
	_, err = e.p.UndoCorrection(e.ctx, c.ID, "two patients after all", at(700), e.audit(), nil)
	e.ok("UndoCorrection of a merge", err)
	e.wantResolved("the patient a merge's undo made again", from.ID, "patient", label.Path{Patient: "pat-01"})
	if got := e.rowIDs(series2); got != ids {
		e.Fatalf("after the merge's undo the series has the ids %+v, want %+v", got, ids)
	}
	e.wantState(c.ID, record.StateUndone)
	e.ok("MarkSwept", e.p.MarkSwept(e.ctx, c.ID))

	// Merged again, then the survivor merged into a third patient: the
	// first id names the last survivor.
	e.archiveUnder("pat-03", "stu-30", 30, 3001, 30001, 800)
	third, err := e.p.CatalogPatient(e.ctx, "pat-03")
	e.ok("CatalogPatient pat-03", err)
	c1, _, err := e.prepareMove(tenant.CorrectionTarget{Patient: "pat-01"}, "pat-02", 900)
	e.ok("PrepareCorrection of the merge again", err)
	e.commitMove(c1, 902)
	e.purgeNow(c1.ID, 903)
	c2, _, err := e.prepareMove(tenant.CorrectionTarget{Patient: "pat-02"}, "pat-03", 1000)
	e.ok("PrepareCorrection of the survivor's merge", err)
	e.commitMove(c2, 1002)
	_, err = e.p.ResolveCatalogID(e.ctx, from.ID)
	if !errors.As(err, &merged) || merged.Into != third.ID || merged.Correction != c2.ID {
		e.Fatalf("an id absorbed twice answers %v, want merged into %s by %s", err, third.ID, c2.ID)
	}
}

// allSeriesOf returns the labels of a study's series, in label order.
func allSeriesOf(e *cenv, patient, study string) []label.Path {
	e.Helper()
	got, err := e.p.ListSeries(e.ctx, tenant.SeriesFilter{PatientLabel: patient, StudyLabel: study, Order: tenant.OrderLabel}, master.Page{Limit: 100})
	e.ok("ListSeries", err)
	var out []label.Path
	for _, sc := range got.Items {
		out = append(out, label.Path{Patient: sc.PatientLabel, Study: sc.StudyLabel, Series: sc.Label})
	}
	if len(out) == 0 {
		e.Fatalf("the study %s/%s lists no series", patient, study)
	}
	return out
}

// testIDsAfterALabelIsReused guards the ids of a correction's events once
// a label a merge gave up is used again: a patient merged and purged, new
// data arriving under its label (a new patient with an id of its own), then
// that patient relabeled: the relabel's events name the relabeled
// patient's id, never the absorbed one's, since a correction's events take
// their ids from the correction (Correction.TargetIDs), which recorded them
// when it was prepared.
func testIDsAfterALabelIsReused(e *cenv) {
	e.setupMove()
	old, err := e.p.CatalogPatient(e.ctx, "pat-01")
	e.ok("CatalogPatient pat-01", err)
	c, _, err := e.prepareMove(tenant.CorrectionTarget{Patient: "pat-01"}, "pat-02", 500)
	e.ok("PrepareCorrection of a merge", err)
	e.commitMove(c, 600)
	e.purgeNow(c.ID, 610)
	e.archiveUnder("pat-01", "stu-40", 40, 4001, 40001, 700)
	fresh, err := e.p.CatalogPatient(e.ctx, "pat-01")
	e.ok("CatalogPatient of the new pat-01", err)
	if fresh.ID == old.ID {
		e.Fatal("the new pat-01 took the absorbed patient's id")
	}
	r, _, err := e.prepareRelabel(tenant.CorrectionTarget{Patient: "pat-01"}, "pat-09", 800)
	e.ok("PrepareCorrection of a relabel", err)
	if r.TargetIDs.Patient != fresh.ID {
		e.Fatalf("the relabel recorded the target id %q, want the relabeled patient's %s", r.TargetIDs.Patient, fresh.ID)
	}
	e.commit(r.ID, 801, nil)
	e.purgeNow(r.ID, 802)
	n := 0
	for _, ch := range e.changedEvents() {
		if ch.Correction != r.ID {
			continue
		}
		n++
		if ch.PatientID != fresh.ID {
			e.Fatalf("the relabel's %s event names the patient id %q, want the relabeled patient's %s (the absorbed one was %s)", ch.State,
				ch.PatientID, fresh.ID, old.ID)
		}
	}
	if n < 2 {
		e.Fatalf("the relabel wrote %d catalog_changed events, want its publish's and its purge's", n)
	}
}

// testIDsOfAPurge guards the ids of a delete's events in every state, its
// purge's included, written after the rows it hid are gone: each names the
// deleted patient's id, as the delete recorded it.
func testIDsOfAPurge(e *cenv) {
	e.setupMove()
	old, err := e.p.CatalogPatient(e.ctx, "pat-01")
	e.ok("CatalogPatient pat-01", err)
	d := e.prepareDelete(tenant.CorrectionTarget{Patient: "pat-01"}, 500)
	e.commit(d.ID, 501, nil)
	e.purgeNow(d.ID, 600)
	states := map[record.State]bool{}
	for _, ch := range e.changedEvents() {
		if ch.Correction != d.ID {
			continue
		}
		states[ch.State] = true
		if ch.PatientID != old.ID {
			e.Fatalf("the delete's %s event names the patient id %q, want %s", ch.State, ch.PatientID, old.ID)
		}
	}
	if !states[record.StateCommitted] || !states[record.StatePurged] {
		e.Fatalf("the delete's events reached %v, want committed and purged", states)
	}
}

// testIDsOfAReceptionEvent guards the ids of a reception's events: a study
// identified under the labels of a study a delete hid (not purged) is
// another study, so its events never name the hidden study's id; while
// its own study has no study, they name the live patient the labels give
// and no study.
func testIDsOfAReceptionEvent(e *cenv) {
	e.setupMove()
	se, err := e.p.CatalogStudy(e.ctx, "pat-01", "stu-1")
	e.ok("CatalogStudy", err)
	d := e.prepareDelete(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1"}, 500)
	e.commit(d.ID, 501, nil)
	r, _, err := e.p.OpenReception(e.ctx, "recv", uidOf(1, 77), e.id("rc"), at(600))
	e.ok("OpenReception", err)
	f := file(r, 77, 77001)
	f.SeriesUID = uidOf(2, 7701)
	_, err = e.p.AddReceivedFiles(e.ctx, []tenant.ReceivedFile{f}, at(600), nil)
	e.ok("AddReceivedFiles", err)
	r, err = e.p.StepReception(e.ctx, tenant.ReceptionStep{ID: r.ID, From: r.State, Event: reception.Quiet, At: at(601)}, nil)
	e.ok("StepReception quiet", err)
	_, err = e.p.StepReception(e.ctx, tenant.ReceptionStep{ID: r.ID, From: r.State, Event: reception.Identify, At: at(602),
		PatientLabel: "pat-01", StudyLabel: "stu-1", Storage: "store"}, nil)
	e.ok("StepReception identify", err)
	identified := false
	all, _ := e.readAll("", 1000, tenant.EventReceptionStep)
	for _, ev := range all {
		p, ok := ev.Payload.(*tenant.ReceptionStepReached)
		if !ok || p.Reception != r.ID || p.PatientLabel == "" {
			continue
		}
		identified = true
		if p.StudyID != "" || p.PatientID != se.PatientID {
			e.Fatalf("the %s event of a reception of another study names the study %q of the patient %q, want no study of the patient %s"+
				" (the hidden study was %s)", p.Step, p.StudyID, p.PatientID, se.PatientID, se.ID)
		}
	}
	if !identified {
		e.Fatal("the reception wrote no event with its labels")
	}
}

// testIDsBindTheCorrection guards a correction asked for by an id
// (CorrectionPrepare.TargetID, ToID): it is refused, nothing recorded,
// unless the row at its labels holds that id now; asked for with the ids
// the rows hold, it is recorded with them.
func testIDsBindTheCorrection(e *cenv) {
	e.setupMove()
	other, err := e.p.CatalogStudy(e.ctx, "pat-01", "stu-2")
	e.ok("CatalogStudy stu-2", err)
	se, err := e.p.CatalogStudy(e.ctx, "pat-01", "stu-1")
	e.ok("CatalogStudy stu-1", err)
	dest, err := e.p.CatalogPatient(e.ctx, "pat-02")
	e.ok("CatalogPatient pat-02", err)
	target := tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1"}
	p, err := e.p.PreviewDelete(e.ctx, target, at(500))
	e.ok("PreviewDelete", err)
	refused := e.newID(500)
	_, _, err = e.p.PrepareCorrection(e.ctx, tenant.CorrectionPrepare{ID: refused, Kind: record.KindDelete, Target: target,
		Reason: "consent withdrawn", Confirm: p.Confirm, TargetID: other.ID, Now: at(501)}, e.audit(), nil)
	if !errors.Is(err, tenant.ErrTargetChanged) || fault.KindOf(err) != fault.Precondition {
		e.Fatalf("a delete naming another study's id answers %v, want a precondition with ErrTargetChanged", err)
	}
	if _, err := e.p.Correction(e.ctx, refused); fault.KindOf(err) != fault.NotFound {
		e.Fatalf("a refused delete was recorded: %v", err)
	}
	mp, err := e.p.PreviewMove(e.ctx, target, "pat-02", at(600))
	e.ok("PreviewMove", err)
	_, _, err = e.p.PrepareCorrection(e.ctx, tenant.CorrectionPrepare{ID: e.newID(600), Kind: record.KindMove, Target: target, ToLabel: "pat-02",
		Reason: "filed under the wrong patient", Confirm: mp.Confirm, TargetID: se.ID, ToID: se.PatientID, Now: at(601)}, e.audit(), nil)
	if !errors.Is(err, tenant.ErrTargetChanged) {
		e.Fatalf("a move naming another destination's id answers %v, want ErrTargetChanged", err)
	}
	c, made, err := e.p.PrepareCorrection(e.ctx, tenant.CorrectionPrepare{ID: e.newID(700), Kind: record.KindMove, Target: target, ToLabel: "pat-02",
		Reason: "filed under the wrong patient", Confirm: mp.Confirm, TargetID: se.ID, ToID: dest.ID, Now: at(601)}, e.audit(), nil)
	e.ok("PrepareCorrection of a move by the ids its rows hold", err)
	if !made || c.TargetIDs.Study != se.ID || c.TargetIDs.Patient != se.PatientID || c.ToID != dest.ID {
		e.Fatalf("the move was recorded with %+v and %q, want %s of %s to %s", c.TargetIDs, c.ToID, se.ID, se.PatientID, dest.ID)
	}
}

// testIDShapedLabelRefused guards the label rule a stable id's shape adds:
// a relabel to a label with the exact shape of an id is refused as invalid,
// since a request that names a row by such a text means the id.
func testIDShapedLabelRefused(e *cenv) {
	e.setupTwo()
	_, _, err := e.prepareRelabel(tenant.CorrectionTarget{Patient: "pat-01"}, tenant.NewPatientID(), 500)
	e.wantKind("a relabel to an id-shaped label", err, fault.Invalid)
}
