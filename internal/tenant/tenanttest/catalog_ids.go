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

// The stable ids of the catalog's subjects, sessions and scans
// (tenant.CatalogIDReads, tenant.ScanCommit.IDs): given when a row is first
// made, answered by every read, kept by every correction but a merge's
// absorbed subject, and found again by ResolveCatalogID.

// rowIDs are the ids of a scan, its session and its subject as the
// catalog's reads answer them, by the scan's labels.
func (e *penv) rowIDs(p label.Path) tenant.CatalogIDs {
	e.Helper()
	sc, err := e.p.CatalogScan(e.ctx, p)
	e.ok("CatalogScan "+p.Subject+"/"+p.Session+"/"+p.Scan, err)
	return tenant.CatalogIDs{Subject: sc.SubjectID, Session: sc.SessionID, Scan: sc.ID}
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
// for each row, distinct, each child carrying its parents' (the session's
// subject and the scan's session and subject), and a lookup by an id
// answering the labels a lookup by labels answers; a text that is not an id
// is Invalid and an id no row holds is NotFound.
func testCatalogIDsGiven(e *penv) {
	e.catalogTenant()
	seen := map[string]bool{}
	scans := allPages(e, 1000, func(pg master.Page) ([]tenant.CatalogScan, string, error) {
		got, err := e.p.ListScans(e.ctx, tenant.ScanFilter{Order: tenant.OrderLabel}, pg)
		return got.Items, got.Next, err
	})
	if len(scans) == 0 {
		e.Fatal("the catalog tenant lists no scan")
	}
	for _, sc := range scans {
		ids := tenant.CatalogIDs{Subject: sc.SubjectID, Session: sc.SessionID, Scan: sc.ID}
		if err := ids.Validate(); err != nil || ids.IsZero() {
			e.Fatalf("the scan %s/%s/%s has the ids %+v: %v", sc.SubjectLabel, sc.SessionLabel, sc.Label, ids, err)
		}
		if seen[sc.ID] {
			e.Fatalf("two scans have the id %s", sc.ID)
		}
		seen[sc.ID] = true
		path := label.Path{Subject: sc.SubjectLabel, Session: sc.SessionLabel, Scan: sc.Label}
		ref := e.wantResolved("a scan", sc.ID, "scan", path)
		if ref.IDs != ids {
			e.Fatalf("the scan's id resolves with the ids %+v, the scan's read answers %+v", ref.IDs, ids)
		}
		se, err := e.p.CatalogSession(e.ctx, sc.SubjectLabel, sc.SessionLabel)
		e.ok("CatalogSession", err)
		if se.ID != sc.SessionID || se.SubjectID != sc.SubjectID {
			e.Fatalf("the session answers the ids %s of %s, its scan names %s of %s", se.ID, se.SubjectID, sc.SessionID, sc.SubjectID)
		}
		e.wantResolved("a session", se.ID, "session", label.Path{Subject: sc.SubjectLabel, Session: sc.SessionLabel})
		sub, err := e.p.CatalogSubject(e.ctx, sc.SubjectLabel)
		e.ok("CatalogSubject", err)
		if sub.ID != sc.SubjectID {
			e.Fatalf("the subject answers the id %s, its scan names %s", sub.ID, sc.SubjectID)
		}
		e.wantResolved("a subject", sub.ID, "subject", label.Path{Subject: sc.SubjectLabel})
	}
	for _, bad := range []string{"", "sub-a", "sub_SHORT", "xyz_abcdefghijklmnop", "sub_abcdefghijklmno1"} {
		_, err := e.p.ResolveCatalogID(e.ctx, bad)
		e.wantKind(fmt.Sprintf("ResolveCatalogID of %q", bad), err, fault.Invalid)
	}
	e.wantGone("an id no row was given", tenant.NewScanID())
}

// openForIDs opens a reception at recv-a for study, with n instances in
// one series, identified with the labels subject and session and its
// instances claimed: what a commit then confirms.
func (e *penv) openForIDs(study, n int, subject, session string) (tenant.Reception, []tenant.ConfirmedInstance, label.Path) {
	e.Helper()
	r, _, err := e.p.OpenReception(e.ctx, "recv-a", uidOf(1, study), e.id("rc"), at(900+study))
	e.ok("OpenReception", err)
	var files []tenant.ReceivedFile
	for k := range n {
		uid := instanceOf(study, 0, k)
		files = append(files, tenant.ReceivedFile{ReceptionID: r.ID, SOPInstanceUID: uid, SeriesUID: seriesOf(study, 0), StudyUID: r.StudyUID,
			SOPClassUID: "1.2.840.10008.5.1.4.1.1.4", TransferSyntaxUID: "1.2.840.10008.1.2.1", Size: int64(700 + k), SHA256: sum(study*1000 + k),
			Incoming: fmt.Sprintf("%s/%s.dcm", r.ID, uid), Caller: tenant.Caller{CallingAETitle: "SCANNER1", CalledAETitle: "ARCHIVE",
				Address: "192.0.2.7:51234"}, Association: "assoc1"})
	}
	_, err = e.p.AddReceivedFiles(e.ctx, files, at(901+study), nil)
	e.ok("AddReceivedFiles", err)
	r, err = e.p.StepReception(e.ctx, tenant.ReceptionStep{ID: r.ID, From: r.State, Event: reception.Quiet, At: at(902 + study)}, nil)
	e.ok("StepReception quiet", err)
	r, err = e.p.StepReception(e.ctx, tenant.ReceptionStep{ID: r.ID, From: r.State, Event: reception.Identify, At: at(903 + study),
		SubjectLabel: subject, SessionLabel: session, Storage: "store"}, nil)
	e.ok("StepReception identify", err)
	claims := make([]tenant.InstanceClaim, len(files))
	for i, f := range files {
		claims[i] = claimOf(f)
	}
	_, err = e.p.ClaimInstances(e.ctx, r.ID, claims, at(904+study), nil)
	e.ok("ClaimInstances", err)
	path := label.Path{Subject: subject, Session: session, Scan: "scan-ids"}
	var ins []tenant.ConfirmedInstance
	for _, f := range files {
		key, err := layout.InstanceKey(path, f.SOPInstanceUID)
		e.ok("InstanceKey", err)
		ins = append(ins, tenant.ConfirmedInstance{SOPInstanceUID: f.SOPInstanceUID, Key: key, Length: f.Size, Size: f.Size, ArchivedSHA256: f.SHA256})
	}
	return r, ins, path
}

// testCommitIDs guards a commit's ids (tenant.ScanCommit.IDs): the rows it
// makes take them; a commit whose subject id is not the subject's the
// catalog holds is refused whole as ErrCatalogIDsMoved, a precondition that
// writes nothing; and a second commit of the scan with the ids the first
// gave is taken, while one with another session id is refused.
func testCommitIDs(e *penv) {
	e.catalogTenant()
	held, err := e.p.CatalogSubject(e.ctx, "sub-a")
	e.ok("CatalogSubject", err)
	r, ins, path := e.openForIDs(60, 2, "sub-a", "ses-ids")
	commit := func(ids tenant.CatalogIDs, part []tenant.ConfirmedInstance) error {
		_, err := e.p.CommitScan(e.ctx, tenant.ScanCommit{ReceptionID: r.ID, StudyUID: r.StudyUID, SeriesUID: seriesOf(60, 0),
			SubjectLabel: path.Subject, SessionLabel: path.Session, ScanLabel: path.Scan, IDs: ids, Storage: "store", ManifestSHA256: sum(6000),
			At: at(970), Instances: part})
		return err
	}
	want := tenant.CatalogIDs{Subject: held.ID, Session: tenant.NewSessionID(), Scan: tenant.NewScanID()}
	wrong := want
	wrong.Subject = tenant.NewSubjectID()
	err = commit(wrong, ins[:1])
	if !errors.Is(err, tenant.ErrCatalogIDsMoved) || fault.KindOf(err) != fault.Precondition {
		e.Fatalf("a commit naming another subject id answers %v, want a precondition with ErrCatalogIDsMoved", err)
	}
	if _, err := e.p.CatalogSession(e.ctx, path.Subject, path.Session); fault.KindOf(err) != fault.NotFound {
		e.Fatalf("a refused commit left its session: %v", err)
	}
	e.wantGone("the session id of a refused commit", wrong.Session)
	e.ok("CommitScan with the catalog's subject id", commit(want, ins[:1]))
	if got := e.rowIDs(path); got != want {
		e.Fatalf("the rows a commit made have the ids %+v, want those it gave %+v", got, want)
	}
	e.wantResolved("the scan a commit made", want.Scan, "scan", path)
	other := want
	other.Session = tenant.NewSessionID()
	if err := commit(other, ins[1:]); !errors.Is(err, tenant.ErrCatalogIDsMoved) {
		e.Fatalf("a commit naming another session id than its session's answers %v", err)
	}
	e.ok("CommitScan of the rest with the same ids", commit(want, ins[1:]))
	if sc, err := e.p.CatalogScan(e.ctx, path); err != nil || sc.Instances != 2 || sc.ID != want.Scan {
		e.Fatalf("after the second commit the scan is %+v, %v", sc, err)
	}
}

// testIDsThroughCorrections guards what corrections do to the ids: a
// relabel keeps every id, the id resolving to the new labels; a session's
// move keeps the session's and its scans' ids, and gives them the
// destination's subject id, an undo the source's again; a delete makes its
// rows' ids not found (never MERGED) and an undo brings them back as they
// were; the events of each name the rows by their ids beside the labels.
func testIDsThroughCorrections(e *cenv) {
	e.setupMove()
	scan1 := allScansOf(e, "sub-01", "ses-1")[0]
	ids := e.rowIDs(scan1)
	dest, err := e.p.CatalogSubject(e.ctx, "sub-02")
	e.ok("CatalogSubject sub-02", err)

	// A relabel of the session keeps every id.
	c, _, err := e.prepareRelabel(tenant.CorrectionTarget{Subject: "sub-01", Session: "ses-1"}, "ses-7", 500)
	e.ok("PrepareCorrection of a relabel", err)
	e.commit(c.ID, 501, nil)
	relabeled := label.Path{Subject: "sub-01", Session: "ses-7", Scan: scan1.Scan}
	if got := e.rowIDs(relabeled); got != ids {
		e.Fatalf("after a relabel the scan has the ids %+v, want %+v", got, ids)
	}
	e.wantResolved("a relabeled session", ids.Session, "session", label.Path{Subject: "sub-01", Session: "ses-7"})
	if ch := e.changedEvents(); len(ch) == 0 || ch[len(ch)-1].SessionID != ids.Session || ch[len(ch)-1].SubjectID != ids.Subject {
		e.Fatalf("the relabel's catalog_changed event names %+v, want the session %s", ch, ids.Session)
	}
	e.purgeNow(c.ID, 502)

	// A move keeps the session's and the scan's ids; their subject id is
	// the destination's, and the source's again after the undo.
	m, _, err := e.prepareMove(tenant.CorrectionTarget{Subject: "sub-01", Session: "ses-7"}, "sub-02", 600)
	e.ok("PrepareCorrection of a move", err)
	e.commitMove(m, 602)
	moved := e.rowIDs(tenant.MovedPath(relabeled, "sub-02"))
	if moved.Scan != ids.Scan || moved.Session != ids.Session || moved.Subject != dest.ID {
		e.Fatalf("after a move the scan has the ids %+v, want its own with the destination's subject %s", moved, dest.ID)
	}
	e.wantResolved("a moved session", ids.Session, "session", label.Path{Subject: "sub-02", Session: "ses-7"})
	if ev := e.moveEvents(); len(ev) == 0 {
		e.Fatal("a move wrote no event")
	} else if sm, ok := ev[len(ev)-1].(*tenant.SessionMoved); !ok || sm.SessionID != ids.Session || sm.FromSubjectID != ids.Subject ||
		sm.ToSubjectID != dest.ID {
		e.Fatalf("the move's event is %+v, want the session %s from %s to %s", ev[len(ev)-1], ids.Session, ids.Subject, dest.ID)
	}
	_, err = e.p.UndoCorrection(e.ctx, m.ID, "the right patient after all", at(610), e.audit(), nil)
	e.ok("UndoCorrection of a move", err)
	if got := e.rowIDs(relabeled); got != ids {
		e.Fatalf("after a move's undo the scan has the ids %+v, want %+v", got, ids)
	}

	// A delete hides the ids; its undo brings them back.
	d := e.prepareDelete(tenant.CorrectionTarget{Subject: "sub-01", Session: "ses-7"}, 700)
	e.commit(d.ID, 702, nil)
	e.wantGone("a deleted session", ids.Session)
	e.wantGone("a deleted scan", ids.Scan)
	if ch := e.changedEvents(); len(ch) == 0 || ch[len(ch)-1].Correction != d.ID || ch[len(ch)-1].SessionID != ids.Session {
		e.Fatalf("the delete's catalog_changed event names %+v, want the session %s", ch, ids.Session)
	}
	_, err = e.p.UndoCorrection(e.ctx, d.ID, "deleted by mistake", at(710), e.audit(), nil)
	e.ok("UndoCorrection of a delete", err)
	if got := e.rowIDs(relabeled); got != ids {
		e.Fatalf("after a delete's undo the scan has the ids %+v, want %+v", got, ids)
	}
	e.wantResolved("a session a delete's undo brought back", ids.Session, "session", label.Path{Subject: "sub-01", Session: "ses-7"})
}

// testIDsOfMerge guards a merge's ids: the surviving subject keeps its id
// and the merged sessions and scans theirs; the absorbed subject's id
// answers not found with a *tenant.Merged naming the survivor's id and the
// merge (ReasonMerged); the merge's event names both ids; an undo makes the
// absorbed subject again with its own id; and an id absorbed by a merge
// whose survivor was merged since names the last survivor.
func testIDsOfMerge(e *cenv) {
	e.setupMove()
	from, err := e.p.CatalogSubject(e.ctx, "sub-01")
	e.ok("CatalogSubject sub-01", err)
	into, err := e.p.CatalogSubject(e.ctx, "sub-02")
	e.ok("CatalogSubject sub-02", err)
	scan2 := allScansOf(e, "sub-01", "ses-2")[0]
	ids := e.rowIDs(scan2)
	c, _, err := e.prepareMove(tenant.CorrectionTarget{Subject: "sub-01"}, "sub-02", 500)
	e.ok("PrepareCorrection of a merge", err)
	e.commitMove(c, 600)
	_, err = e.p.ResolveCatalogID(e.ctx, from.ID)
	var merged *tenant.Merged
	if fault.KindOf(err) != fault.NotFound || !errors.As(err, &merged) || merged.Into != into.ID || merged.Correction != c.ID {
		e.Fatalf("the absorbed subject's id answers %v, want not found merged into %s by %s", err, into.ID, c.ID)
	}
	e.wantResolved("the surviving subject", into.ID, "subject", label.Path{Subject: "sub-02"})
	if got := e.rowIDs(tenant.MovedPath(scan2, "sub-02")); got.Scan != ids.Scan || got.Session != ids.Session || got.Subject != into.ID {
		e.Fatalf("after the merge the scan has the ids %+v, want its own under %s", got, into.ID)
	}
	if ev := e.moveEvents(); len(ev) != 1 {
		e.Fatalf("the merge wrote the events %+v", ev)
	} else if sm, ok := ev[0].(*tenant.SubjectMerged); !ok || sm.FromSubjectID != from.ID || sm.ToSubjectID != into.ID {
		e.Fatalf("the merge's event is %+v, want %s into %s", ev[0], from.ID, into.ID)
	}
	_, err = e.p.UndoCorrection(e.ctx, c.ID, "two patients after all", at(700), e.audit(), nil)
	e.ok("UndoCorrection of a merge", err)
	e.wantResolved("the subject a merge's undo made again", from.ID, "subject", label.Path{Subject: "sub-01"})
	if got := e.rowIDs(scan2); got != ids {
		e.Fatalf("after the merge's undo the scan has the ids %+v, want %+v", got, ids)
	}
	e.wantState(c.ID, record.StateUndone)
	e.ok("MarkSwept", e.p.MarkSwept(e.ctx, c.ID))

	// Merged again, then the survivor merged into a third subject: the
	// first id names the last survivor.
	e.archiveUnder("sub-03", "ses-30", 30, 3001, 30001, 800)
	third, err := e.p.CatalogSubject(e.ctx, "sub-03")
	e.ok("CatalogSubject sub-03", err)
	c1, _, err := e.prepareMove(tenant.CorrectionTarget{Subject: "sub-01"}, "sub-02", 900)
	e.ok("PrepareCorrection of the merge again", err)
	e.commitMove(c1, 902)
	e.purgeNow(c1.ID, 903)
	c2, _, err := e.prepareMove(tenant.CorrectionTarget{Subject: "sub-02"}, "sub-03", 1000)
	e.ok("PrepareCorrection of the survivor's merge", err)
	e.commitMove(c2, 1002)
	_, err = e.p.ResolveCatalogID(e.ctx, from.ID)
	if !errors.As(err, &merged) || merged.Into != third.ID || merged.Correction != c2.ID {
		e.Fatalf("an id absorbed twice answers %v, want merged into %s by %s", err, third.ID, c2.ID)
	}
}

// allScansOf returns the labels of a session's scans, in label order.
func allScansOf(e *cenv, subject, session string) []label.Path {
	e.Helper()
	got, err := e.p.ListScans(e.ctx, tenant.ScanFilter{SubjectLabel: subject, SessionLabel: session, Order: tenant.OrderLabel}, master.Page{Limit: 100})
	e.ok("ListScans", err)
	var out []label.Path
	for _, sc := range got.Items {
		out = append(out, label.Path{Subject: sc.SubjectLabel, Session: sc.SessionLabel, Scan: sc.Label})
	}
	if len(out) == 0 {
		e.Fatalf("the session %s/%s lists no scan", subject, session)
	}
	return out
}

// testIDsAfterALabelIsReused guards the ids of a correction's events once
// a label a merge gave up is used again: a subject merged and purged, new
// data arriving under its label (a new subject with an id of its own), then
// that subject relabeled: the relabel's events name the relabeled
// subject's id, never the absorbed one's, since a correction's events take
// their ids from the correction (Correction.TargetIDs), which recorded them
// when it was prepared.
func testIDsAfterALabelIsReused(e *cenv) {
	e.setupMove()
	old, err := e.p.CatalogSubject(e.ctx, "sub-01")
	e.ok("CatalogSubject sub-01", err)
	c, _, err := e.prepareMove(tenant.CorrectionTarget{Subject: "sub-01"}, "sub-02", 500)
	e.ok("PrepareCorrection of a merge", err)
	e.commitMove(c, 600)
	e.purgeNow(c.ID, 610)
	e.archiveUnder("sub-01", "ses-40", 40, 4001, 40001, 700)
	fresh, err := e.p.CatalogSubject(e.ctx, "sub-01")
	e.ok("CatalogSubject of the new sub-01", err)
	if fresh.ID == old.ID {
		e.Fatal("the new sub-01 took the absorbed subject's id")
	}
	r, _, err := e.prepareRelabel(tenant.CorrectionTarget{Subject: "sub-01"}, "sub-09", 800)
	e.ok("PrepareCorrection of a relabel", err)
	if r.TargetIDs.Subject != fresh.ID {
		e.Fatalf("the relabel recorded the target id %q, want the relabeled subject's %s", r.TargetIDs.Subject, fresh.ID)
	}
	e.commit(r.ID, 801, nil)
	e.purgeNow(r.ID, 802)
	n := 0
	for _, ch := range e.changedEvents() {
		if ch.Correction != r.ID {
			continue
		}
		n++
		if ch.SubjectID != fresh.ID {
			e.Fatalf("the relabel's %s event names the subject id %q, want the relabeled subject's %s (the absorbed one was %s)", ch.State,
				ch.SubjectID, fresh.ID, old.ID)
		}
	}
	if n < 2 {
		e.Fatalf("the relabel wrote %d catalog_changed events, want its publish's and its purge's", n)
	}
}

// testIDsOfAPurge guards the ids of a delete's events in every state, its
// purge's included, written after the rows it hid are gone: each names the
// deleted subject's id, as the delete recorded it.
func testIDsOfAPurge(e *cenv) {
	e.setupMove()
	old, err := e.p.CatalogSubject(e.ctx, "sub-01")
	e.ok("CatalogSubject sub-01", err)
	d := e.prepareDelete(tenant.CorrectionTarget{Subject: "sub-01"}, 500)
	e.commit(d.ID, 501, nil)
	e.purgeNow(d.ID, 600)
	states := map[record.State]bool{}
	for _, ch := range e.changedEvents() {
		if ch.Correction != d.ID {
			continue
		}
		states[ch.State] = true
		if ch.SubjectID != old.ID {
			e.Fatalf("the delete's %s event names the subject id %q, want %s", ch.State, ch.SubjectID, old.ID)
		}
	}
	if !states[record.StateCommitted] || !states[record.StatePurged] {
		e.Fatalf("the delete's events reached %v, want committed and purged", states)
	}
}

// testIDsOfAReceptionEvent guards the ids of a reception's events: a study
// identified under the labels of a session a delete hid (not purged) is
// another study, so its events never name the hidden session's id; while
// its own study has no session, they name the live subject the labels give
// and no session.
func testIDsOfAReceptionEvent(e *cenv) {
	e.setupMove()
	se, err := e.p.CatalogSession(e.ctx, "sub-01", "ses-1")
	e.ok("CatalogSession", err)
	d := e.prepareDelete(tenant.CorrectionTarget{Subject: "sub-01", Session: "ses-1"}, 500)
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
		SubjectLabel: "sub-01", SessionLabel: "ses-1", Storage: "store"}, nil)
	e.ok("StepReception identify", err)
	identified := false
	all, _ := e.readAll("", 1000, tenant.EventReceptionStep)
	for _, ev := range all {
		p, ok := ev.Payload.(*tenant.ReceptionStepReached)
		if !ok || p.Reception != r.ID || p.SubjectLabel == "" {
			continue
		}
		identified = true
		if p.SessionID != "" || p.SubjectID != se.SubjectID {
			e.Fatalf("the %s event of a reception of another study names the session %q of the subject %q, want no session of the subject %s"+
				" (the hidden session was %s)", p.Step, p.SessionID, p.SubjectID, se.SubjectID, se.ID)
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
	other, err := e.p.CatalogSession(e.ctx, "sub-01", "ses-2")
	e.ok("CatalogSession ses-2", err)
	se, err := e.p.CatalogSession(e.ctx, "sub-01", "ses-1")
	e.ok("CatalogSession ses-1", err)
	dest, err := e.p.CatalogSubject(e.ctx, "sub-02")
	e.ok("CatalogSubject sub-02", err)
	target := tenant.CorrectionTarget{Subject: "sub-01", Session: "ses-1"}
	p, err := e.p.PreviewDelete(e.ctx, target, at(500))
	e.ok("PreviewDelete", err)
	refused := e.newID(500)
	_, _, err = e.p.PrepareCorrection(e.ctx, tenant.CorrectionPrepare{ID: refused, Kind: record.KindDelete, Target: target,
		Reason: "consent withdrawn", Confirm: p.Confirm, TargetID: other.ID, Now: at(501)}, e.audit(), nil)
	if !errors.Is(err, tenant.ErrTargetChanged) || fault.KindOf(err) != fault.Precondition {
		e.Fatalf("a delete naming another session's id answers %v, want a precondition with ErrTargetChanged", err)
	}
	if _, err := e.p.Correction(e.ctx, refused); fault.KindOf(err) != fault.NotFound {
		e.Fatalf("a refused delete was recorded: %v", err)
	}
	mp, err := e.p.PreviewMove(e.ctx, target, "sub-02", at(600))
	e.ok("PreviewMove", err)
	_, _, err = e.p.PrepareCorrection(e.ctx, tenant.CorrectionPrepare{ID: e.newID(600), Kind: record.KindMove, Target: target, ToLabel: "sub-02",
		Reason: "filed under the wrong patient", Confirm: mp.Confirm, TargetID: se.ID, ToID: se.SubjectID, Now: at(601)}, e.audit(), nil)
	if !errors.Is(err, tenant.ErrTargetChanged) {
		e.Fatalf("a move naming another destination's id answers %v, want ErrTargetChanged", err)
	}
	c, made, err := e.p.PrepareCorrection(e.ctx, tenant.CorrectionPrepare{ID: e.newID(700), Kind: record.KindMove, Target: target, ToLabel: "sub-02",
		Reason: "filed under the wrong patient", Confirm: mp.Confirm, TargetID: se.ID, ToID: dest.ID, Now: at(601)}, e.audit(), nil)
	e.ok("PrepareCorrection of a move by the ids its rows hold", err)
	if !made || c.TargetIDs.Session != se.ID || c.TargetIDs.Subject != se.SubjectID || c.ToID != dest.ID {
		e.Fatalf("the move was recorded with %+v and %q, want %s of %s to %s", c.TargetIDs, c.ToID, se.ID, se.SubjectID, dest.ID)
	}
}

// testIDShapedLabelRefused guards the label rule a stable id's shape adds:
// a relabel to a label with the exact shape of an id is refused as invalid,
// since a request that names a row by such a text means the id.
func testIDShapedLabelRefused(e *cenv) {
	e.setupTwo()
	_, _, err := e.prepareRelabel(tenant.CorrectionTarget{Subject: "sub-01"}, tenant.NewSubjectID(), 500)
	e.wantKind("a relabel to an id-shaped label", err, fault.Invalid)
}
