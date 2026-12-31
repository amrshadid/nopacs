// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"reflect"
	"slices"
	"strings"

	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// dropped returns file n of the study as dropped by the rule of version 1 of
// receiver "recv", 100+n bytes.
func dropped(rule string, studyUID, n int) tenant.DiscardedFile {
	return tenant.DiscardedFile{Receiver: "recv", Version: 1, Rule: rule, Reason: "not read here", StudyUID: uidOf(1, studyUID),
		Size: int64(100 + n), Incoming: "recv/" + rule + "-" + uidOf(studyUID, n)}
}

// dropEvents returns the files_dropped events of the store, in order.
func (e *penv) dropEvents() []tenant.FilesDropped {
	e.Helper()
	page, err := e.p.(tenant.Events).ReadEvents(e.ctx, "", []tenant.EventType{tenant.EventFilesDropped}, 100)
	e.ok("ReadEvents", err)
	var out []tenant.FilesDropped
	for _, ev := range page.Events {
		out = append(out, *ev.Payload.(*tenant.FilesDropped))
	}
	return out
}

// testDiscards guards the record of the files discard rules dropped: a batch
// counts each rule's files, bytes and studies with the first and the last
// time, writes one audit entry and one event for each rule and none for a
// file, traces each place as dropped until it is forgotten, and counts a
// batch recorded again nothing; the file sent again under another place is
// counted again; one bad file refuses the whole batch, nothing written; the
// files kept because a rule could not be evaluated are counted apart; the
// counts of a study are answered alone; and no UID of a file but its study's
// is kept anywhere the port answers.
func testDiscards(e *penv) {
	batch := []tenant.DiscardedFile{dropped("localizer", 1, 1), dropped("localizer", 1, 2), dropped("localizer", 2, 3), dropped("dose", 1, 4)}
	e.ok("RecordDiscards", e.p.RecordDiscards(e.ctx, "lab", batch, at(10)))
	before, err := e.p.RouteHits(e.ctx, "recv", 0)
	e.ok("RouteHits", err)
	want := []tenant.RouteHit{
		{Version: 1, Phase: tenant.PhaseDiscard, Rule: "dose", Files: 1, Bytes: 104, Studies: 1, First: at(10), Last: at(10)},
		{Version: 1, Phase: tenant.PhaseDiscard, Rule: "localizer", Files: 3, Bytes: 306, Studies: 2, First: at(10), Last: at(10)},
	}
	if !sameHits(before, want) {
		e.Errorf("the hits are %+v, want %+v", before, want)
	}
	e.ok("RecordDiscards again", e.p.RecordDiscards(e.ctx, "lab", batch, at(11)))
	if again, err := e.p.RouteHits(e.ctx, "recv", 1); err != nil || !sameHits(again, want) {
		e.Errorf("after the same batch again the hits are %+v (%v), want them unchanged", again, err)
	}
	events := e.dropEvents()
	if len(events) != 2 || events[0] != (tenant.FilesDropped{Receiver: "recv", RuleSet: 1, Rule: "localizer", Reason: "not read here", Files: 3, Bytes: 306, Studies: 2}) ||
		events[1].Rule != "dose" || events[1].Files != 1 {
		e.Errorf("the events are %+v, want one for each rule", events)
	}
	entries, _, err := e.p.ListAudit(e.ctx, master.AuditFilter{Method: reception.AuditMethodDropped}, master.Page{Limit: 10})
	e.ok("ListAudit", err)
	if len(entries) != 2 {
		e.Fatalf("%d audit entries of files dropped, want one for each rule", len(entries))
	}
	for _, a := range entries {
		if a.Object != "recv@1" || a.TenantName != "lab" || a.Reason != "not read here" || a.Outcome != master.OutcomeDone ||
			a.Details[reception.AuditDetailRule] == "localizer" && (a.Details[reception.AuditDetailFiles] != "3" ||
				a.Details[reception.AuditDetailBytes] != "306" || a.Details[reception.AuditDetailStudies] != "2") {
			e.Errorf("an audit entry of files dropped is %+v", a)
		}
		for k, v := range a.Details {
			if strings.Contains(v, "2.25.") {
				e.Errorf("the audit entry's %s holds a UID: %q", k, v)
			}
		}
	}

	// The places: each says its file is dropped, and no longer once it is
	// forgotten.
	place := batch[0].Incoming
	traces, err := e.p.IncomingTraces(e.ctx, []string{place, "recv/none"})
	e.ok("IncomingTraces", err)
	if v := tenant.JudgeIncoming(traces); len(traces) != 1 || !v[place].Dropped || !v[place].LetGo {
		e.Errorf("the traces are %+v, want the place dropped", traces)
	}
	places, err := e.p.DiscardedPlaces(e.ctx, "", 3)
	e.ok("DiscardedPlaces", err)
	rest, err := e.p.DiscardedPlaces(e.ctx, places[len(places)-1], 3)
	e.ok("DiscardedPlaces after", err)
	if len(places) != 3 || len(rest) != 1 || !slices.IsSorted(append(slices.Clone(places), rest...)) {
		e.Errorf("the places are %q then %q, want the four in order", places, rest)
	}
	e.ok("ForgetDiscarded", e.p.ForgetDiscarded(e.ctx, places))
	if left, err := e.p.DiscardedPlaces(e.ctx, "", 10); err != nil || !slices.Equal(left, rest) {
		e.Errorf("after three were forgotten %q are left (%v), want %q", left, err, rest)
	}

	// The same file sent again lands at another place: dropped again, and
	// counted again, of the one study.
	resent := batch[3]
	resent.Incoming += "-again"
	e.ok("RecordDiscards of a file sent again", e.p.RecordDiscards(e.ctx, "lab", []tenant.DiscardedFile{resent}, at(20)))
	e.ok("RecordUnjudged", e.p.RecordUnjudged(e.ctx, []tenant.UnjudgedFile{{Receiver: "recv", Version: 1, Rule: "dose", StudyUID: uidOf(1, 3)},
		{Receiver: "recv", Version: 1, Rule: "dose", StudyUID: uidOf(1, 3)}}, at(30)))
	want[0] = tenant.RouteHit{Version: 1, Phase: tenant.PhaseDiscard, Rule: "dose", Files: 2, Bytes: 208, Studies: 1, Unjudged: 2, First: at(10), Last: at(30)}
	if got, err := e.p.RouteHits(e.ctx, "recv", 1); err != nil || !sameHits(got, want) {
		e.Errorf("the hits are %+v (%v), want %+v", got, err, want)
	}
	if got, err := e.p.RouteHits(e.ctx, "recv", 2); err != nil || len(got) != 0 {
		e.Errorf("the hits of a version that dropped nothing are %+v (%v)", got, err)
	}
	if got, err := e.p.StudyDiscards(e.ctx, "recv", uidOf(1, 2)); err != nil || len(got) != 1 || got[0].Rule != "localizer" || got[0].Files != 1 {
		e.Errorf("the hits of one study are %+v (%v), want its one file", got, err)
	}

	bad := dropped("localizer", 5, 2)
	bad.Reason = "two\nlines"
	err = e.p.RecordDiscards(e.ctx, "lab", []tenant.DiscardedFile{dropped("localizer", 5, 1), bad}, at(40))
	e.wantKind("a batch with a file no record can be made of", err, fault.Invalid)
	if got, err := e.p.StudyDiscards(e.ctx, "recv", uidOf(1, 5)); err != nil || len(got) != 0 {
		e.Errorf("a refused batch counted %+v (%v), want nothing", got, err)
	}
	err = e.p.RecordDiscards(e.ctx, "lab", make([]tenant.DiscardedFile, tenant.MaxDiscardBatch+1), at(40))
	e.wantKind("more files than one batch holds", err, fault.Invalid)
}

// sameHits reports whether two lists of hits are the same, whatever the
// zones of their times.
func sameHits(a, b []tenant.RouteHit) bool {
	utc := func(in []tenant.RouteHit) []tenant.RouteHit {
		out := slices.Clone(in)
		for i := range out {
			out[i].First, out[i].Last = out[i].First.UTC(), out[i].Last.UTC()
		}
		return out
	}
	return reflect.DeepEqual(utc(a), utc(b))
}

// testDiscardedMPPS guards an MPPS that names an instance a discard rule
// dropped: with the trace the receiver keeps of it, the study is complete
// without it, its event and its summary counting it dropped and not archived;
// an MPPS that named a series alone, dropped whole, ends too, its study never
// made, with mpps_expired;
// and the traces go with the MPPS past their time.
func testDiscardedMPPS(e *penv) {
	e.createReceiver("wl", "store", 11136)
	drop := func(studyUID, series, instance, s int) {
		e.Helper()
		d := dropped("localizer", studyUID, instance)
		d.Receiver, d.Trace, d.SeriesUID, d.SOPInstanceUID = "wl", true, seriesOf(studyUID, series), instanceOf(studyUID, series, instance)
		e.ok("RecordDiscards", e.p.RecordDiscards(e.ctx, "lab", []tenant.DiscardedFile{d}, at(s)))
	}
	named := func(id string, n, studyUID int, instances ...tenant.MPPSInstance) {
		e.Helper()
		_, err := e.p.CreateMPPS(e.ctx, mppsCreate(id, uidOf(4, n), uidOf(1, studyUID), instances...), master.AuditEntry{})
		e.ok("CreateMPPS", err)
		_, err = e.p.SetMPPS(e.ctx, tenant.MPPSSet{UID: uidOf(4, n), Status: tenant.MPPSCompleted, RemoveAt: at(5000), Now: at(40)}, master.AuditEntry{})
		e.ok("SetMPPS", err)
	}
	e.archiveStudy(studySpec{receiver: "wl", patient: "S45", study: "S45_CT1", studyUID: 45, at: 30, date: "20261201",
		seriesList: []seriesSpec{{label: "1", modality: "CT", instances: 1}}})
	named("m45", 45, 45, tenant.MPPSInstance{SeriesUID: seriesOf(45, 0), SOPInstanceUID: instanceOf(45, 0, 0)},
		tenant.MPPSInstance{SeriesUID: seriesOf(45, 1), SOPInstanceUID: instanceOf(45, 1, 7)})
	named("m46", 46, 46, tenant.MPPSInstance{SeriesUID: seriesOf(46, 0)})
	if n, err := e.p.CompleteMPPS(e.ctx, "wl", at(41)); err != nil || n != 0 {
		e.Fatalf("before the files were dropped %d completed (%v), want 0", n, err)
	}
	// The drop makes the check due at once, not after its delay.
	drop(45, 1, 7, 42)
	drop(46, 0, 3, 42)
	if n, err := e.p.CompleteMPPS(e.ctx, "wl", at(43)); err != nil || n != 2 {
		e.Errorf("once the rest was dropped %d completed (%v), want 2", n, err)
	}
	page, err := e.p.(tenant.Events).ReadEvents(e.ctx, "", []tenant.EventType{tenant.EventStudyCompleted}, 10)
	e.ok("ReadEvents", err)
	if len(page.Events) != 1 {
		e.Fatalf("%d study_completed events, want the one of the study archived", len(page.Events))
	}
	if p := page.Events[0].Payload.(*tenant.StudyCompleted); p.MPPS != "m45" || p.Expected != 2 || p.Archived != 1 || p.Dropped != 1 || len(p.Quarantined) != 0 {
		e.Errorf("study_completed %+v, want 2 expected, 1 archived, 1 dropped", p)
	}
	// The other study was dropped whole, so the archive never makes it: a
	// platform that waits for it is told it never comes.
	page, err = e.p.(tenant.Events).ReadEvents(e.ctx, "", []tenant.EventType{tenant.EventMPPSExpired}, 10)
	e.ok("ReadEvents", err)
	if len(page.Events) != 1 || page.Events[0].Payload.(*tenant.MPPSExpiredEvent).MPPS != "m46" {
		e.Errorf("the mpps_expired events are %+v, want the one of the study dropped whole", page.Events)
	}
	in, err := e.p.StudyIngest(e.ctx, "S45", "S45_CT1")
	e.ok("StudyIngest", err)
	if len(in.Arrivals) != 1 || in.Arrivals[0].Summary.MPPS != (tenant.MPPSSummary{State: "completed", Expected: 2, Arrived: 1, Dropped: 1}) {
		e.Errorf("the arrival's summary: %+v", in.Arrivals)
	}
	// Past their time the traces are gone: the same step reported again
	// would wait for the instance.
	_, err = e.p.RemoveMPPS(e.ctx, at(43).Add(2*tenant.DiscardTraceKeep), 100)
	e.ok("RemoveMPPS", err)
	named("m47", 47, 46, tenant.MPPSInstance{SeriesUID: seriesOf(46, 0)})
	if n, err := e.p.CompleteMPPS(e.ctx, "wl", at(44)); err != nil || n != 0 {
		e.Errorf("after the traces were removed %d completed (%v), want 0", n, err)
	}
}

// testDiscardedRetrieve guards what a retrieve's study counts as dropped:
// what the receiver dropped of the study before its last start is kept apart,
// since each start asks for the study whole and what an earlier one dropped
// comes again; and what the pull brought is kept with its end and added up on
// the job.
func testDiscardedRetrieve(e *tenv) {
	e.createReceiver("scanner", "store", 11112)
	_, err := e.p.AddNode(e.ctx, dimseNode("pacs", "scanner"), at(1), e.audit(), nil)
	e.ok("AddNode", err)
	id, _ := e.queueRetrieve(2, 3)
	drop := func(n, s int) {
		e.Helper()
		d := dropped("localizer", 1, n)
		d.Receiver = "scanner"
		e.ok("RecordDiscards", e.p.RecordDiscards(e.ctx, "lab", []tenant.DiscardedFile{d}, at(s)))
	}
	drop(1, 4)
	drop(2, 4)
	e.ok("StartRetrieveStudy", e.p.StartRetrieveStudy(e.ctx, id, 1, uidOf(1, 1), at(5)))
	drop(3, 6)
	e.ok("StartRetrieveStudy again", e.p.StartRetrieveStudy(e.ctx, id, 1, uidOf(1, 1), at(7)))
	e.ok("RecordRetrieveAnswer", e.p.RecordRetrieveAnswer(e.ctx, tenant.RetrieveAnswer{JobID: id, Unit: 1, NodeCompleted: 1, Now: at(8)}))
	e.ok("FinishRetrieveStudy", e.p.FinishRetrieveStudy(e.ctx, tenant.RetrieveArrival{JobID: id, Unit: 1, Dropped: 1, Now: at(9)}))
	st, err := e.p.RetrieveStudies(e.ctx, id, 0, 1)
	e.ok("RetrieveStudies", err)
	if len(st) != 1 || st[0].DroppedBefore != 3 || st[0].Dropped != 1 {
		e.Errorf("the study is %+v, want 3 dropped before it and 1 by it", st)
	}
	if rj, err := e.p.RetrieveJob(e.ctx, id); err != nil || rj.Dropped != 1 {
		e.Errorf("the job counts %d dropped (%v), want 1", rj.Dropped, err)
	}
}

// testDiscardedImport guards the drop of a file an import handed in: it is
// counted skipped under its own code on the unit and the job, whose counts
// reconcile, and listed nowhere; the same file handed in again, under
// another place, is counted neither by the job nor by the rule; and a drop
// under a lease that was lost writes nothing.
func testDiscardedImport(e *ienv) {
	e.setupImport()
	w := e.listingOnly("j", "p")
	arrival := func(n int, path string) tenant.DiscardedFile {
		d := dropped("localizer", 7, n)
		d.Receiver = importReceiver
		d.Import = &tenant.ImportArrival{Fence: w.Fence(), Path: path, Size: d.Size}
		return d
	}
	first := arrival(1, "p/1.dcm")
	e.ok("RecordDiscards", e.p.RecordDiscards(e.ctx, "lab", []tenant.DiscardedFile{first}, at(5)))
	again := first
	again.Incoming += "-again"
	e.ok("RecordDiscards of the path again", e.p.RecordDiscards(e.ctx, "lab", []tenant.DiscardedFile{again}, at(6)))
	lost := arrival(2, "p/2.dcm")
	lost.Import.Fence.Attempt++
	if err := e.p.RecordDiscards(e.ctx, "lab", []tenant.DiscardedFile{lost}, at(7)); err == nil {
		e.Error("a drop under a lost lease was recorded")
	}
	hits, err := e.p.RouteHits(e.ctx, importReceiver, 0)
	e.ok("RouteHits", err)
	if len(hits) != 1 || hits[0].Files != 1 || hits[0].Bytes != first.Size {
		e.Errorf("the rule's hits are %+v, want the one file once", hits)
	}
	e.endWalk(w, at(8))
	j := e.reconciled("a file dropped", "j")
	if c := j.Import.Counts; c.Found != 1 || c.Skipped[tenant.SkipDroppedByRule] != 1 || c.HandedIn != 0 || c.Processing != 0 {
		e.Errorf("the job counts %+v, want one found and dropped by a rule", c)
	}
	if got := e.files("j", tenant.ImportFileFilter{}); len(got) != 0 {
		e.Errorf("the job lists %q, want no list of the files dropped", paths(got))
	}
}

// testDiscardsWithdrawn guards what a purging delete leaves of the counts:
// the files dropped stay counted by the rule, and no longer under the
// deleted study's UID.
func testDiscardsWithdrawn(e *cenv) {
	e.setupTwo()
	target := tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-2"}
	keep, gone := dropped("localizer", 1, 1), dropped("localizer", 2, 2)
	e.ok("RecordDiscards", e.p.RecordDiscards(e.ctx, "lab", []tenant.DiscardedFile{keep, gone}, at(300)))
	c := e.prepareDelete(target, 401)
	seriesList, err := e.p.CorrectionSeries(e.ctx, c.ID)
	e.ok("CorrectionSeries", err)
	snaps := map[string]tenant.SeriesSnapshot{seriesList[0].SeriesUID: {Manifest: sum(61), ManifestSize: 61, Metadata: sum(62), MetadataSize: 62}}
	_, err = e.p.CommitCorrection(e.ctx, tenant.CorrectionCommit{ID: c.ID, Now: at(600), Grace: grace, Snapshots: snaps})
	e.ok("CommitCorrection", err)
	_, err = e.p.StartPurge(e.ctx, c.ID, at(601), &master.AuditEntry{ID: e.id("a"), Time: at(601), Method: "PurgeCorrection",
		Outcome: master.OutcomeDone}, nil)
	e.ok("StartPurge", err)
	_, err = e.p.ClearWithdrawn(e.ctx, c.ID)
	e.ok("ClearWithdrawn", err)
	if got, err := e.p.StudyDiscards(e.ctx, "recv", gone.StudyUID); err != nil || len(got) != 0 {
		e.Errorf("the purged study's UID still answers %+v (%v)", got, err)
	}
	if got, err := e.p.StudyDiscards(e.ctx, "recv", keep.StudyUID); err != nil || len(got) != 1 {
		e.Errorf("the other study answers %+v (%v), want its count", got, err)
	}
	hits, err := e.p.RouteHits(e.ctx, "recv", 0)
	e.ok("RouteHits", err)
	files := int64(0)
	for _, h := range hits {
		if h.Phase == tenant.PhaseDiscard {
			files += h.Files
		}
	}
	if files != 2 {
		e.Errorf("the rule counts %d files after the purge, want the 2 it dropped", files)
	}
}
