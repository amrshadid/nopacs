// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// finishArchived takes an identified reception whose series are committed
// through archived and verified to done, one second apart from second s.
func (e *eenv) finishArchived(r tenant.Reception, s int) tenant.Reception {
	e.Helper()
	for i, ev := range []reception.Event{reception.Archive, reception.Verify, reception.Finish} {
		var err error
		r, err = e.p.StepReception(e.ctx, tenant.ReceptionStep{ID: r.ID, From: r.State, Event: ev, At: at(s + i)}, nil)
		e.ok("StepReception "+string(ev), err)
	}
	return r
}

// settledEvents returns the study_settled payloads of the feed after
// start, in the order written.
func (e *eenv) settledEvents(start string) []*tenant.StudySettled {
	e.Helper()
	all, _ := e.readAll(start, 100, tenant.EventStudySettled)
	out := make([]*tenant.StudySettled, len(all))
	for i, ev := range all {
		p, ok := ev.Payload.(*tenant.StudySettled)
		if !ok {
			e.Fatalf("an event of type %s carries %T, want a study settled", ev.Type, ev.Payload)
		}
		out[i] = p
	}
	return out
}

// testStudySettled guards the event that says an arrival ended: a
// reception of two series that ends done writes one event with each series'
// stable id and counts, the files quarantined by reason, and its arrival number; a second
// arrival of the study says it is not the first; an arrival whose files were
// all quarantined still writes one; and no payload holds a UID.
func testStudySettled(e *eenv) {
	e.createReceiver("a", "store", 11112)
	start := e.now()
	r := e.archiveStudy(studySpec{receiver: "a", patient: "pat-01", study: "stu-01", studyUID: 1, at: 100, seriesList: []seriesSpec{
		{label: "ser-a", modality: "MR", instances: 3},
		{label: "ser-b", modality: "CT", instances: 2},
	}})
	held := e.heldFile("a", 100, 90)
	held.ReceptionID = r.ID
	tooLarge := tenant.QuarantinedFile{ID: e.id("q"), Reason: tenant.QuarantineTooLarge, Details: map[string]string{"limit": "4294967296"},
		Receiver: "a", ReceptionID: r.ID, Size: 4096, StudyUID: r.StudyUID, Quarantined: at(91)}
	_, err := e.p.HoldFiles(e.ctx, []tenant.QuarantinedFile{held, tooLarge}, nil)
	e.ok("HoldFiles", err)
	if got := e.settledEvents(start); len(got) != 0 {
		e.Fatalf("a reception that has not ended wrote %d settled events", len(got))
	}
	first := e.finishArchived(r, 110)
	got := e.settledEvents(start)
	if len(got) != 1 {
		e.Fatalf("a reception ended done wrote %d settled events, want 1", len(got))
	}
	p := got[0]
	if p.Reception != first.ID || p.Receiver != "a" || p.Arrival != 1 || !p.FirstArrival || p.State != reception.Done ||
		p.PatientLabel != "pat-01" || p.StudyLabel != "stu-01" || p.RetryOf != "" {
		e.Errorf("the settled event = %+v, want the first arrival of pat-01/stu-01 done", p)
	}
	if c := p.Counts; c.FilesArchived != 5 || c.FilesQuarantined != 2 || c.FilesReceived != first.Counts.FilesReceived {
		e.Errorf("the settled event's counts = %+v, want 5 archived and 2 quarantined", c)
	}
	seriesID := func(l string) string {
		sc, err := e.p.CatalogSeries(e.ctx, label.Path{Patient: "pat-01", Study: "stu-01", Series: l})
		e.ok("CatalogSeries", err)
		return sc.ID
	}
	wantSeries := []tenant.SettledSeries{
		{Label: "ser-a", ID: seriesID("ser-a"), InstancesArchivedNow: 3, InstancesInSeriesNow: 3, Bytes: p.Series[0].Bytes},
		{Label: "ser-b", ID: seriesID("ser-b"), InstancesArchivedNow: 2, InstancesInSeriesNow: 2, Bytes: p.Series[1].Bytes},
	}
	if wantSeries[0].ID == "" || wantSeries[0].ID == wantSeries[1].ID {
		e.Fatalf("the series' stable ids are %q and %q, want two of their own", wantSeries[0].ID, wantSeries[1].ID)
	}
	if len(p.Series) != 2 || p.Series[0] != wantSeries[0] || p.Series[1] != wantSeries[1] || p.Series[0].Bytes <= 0 || p.SeriesTruncated {
		e.Errorf("the settled event's series = %+v, want ser-a with 3 and ser-b with 2 instances", p.Series)
	}
	if len(p.Quarantined) != 2 || p.Quarantined[0] != (tenant.QuarantineCount{Code: tenant.QuarantineNotDICOM, Files: 1}) ||
		p.Quarantined[1] != (tenant.QuarantineCount{Code: tenant.QuarantineTooLarge, Files: 1}) {
		e.Errorf("the settled event's quarantine = %+v, want not_dicom 1 and too_large 1", p.Quarantined)
	}

	// A second arrival of the study, after the first ended.
	second := e.openReception("a", 1, at(200))
	_, err = e.p.AddReceivedFiles(e.ctx, []tenant.ReceivedFile{file(second, 1, 500)}, at(201), nil)
	e.ok("AddReceivedFiles", err)
	second = e.stepTo(second, reception.Done, "store")
	got = e.settledEvents(start)
	if len(got) != 2 || got[1].Reception != second.ID || got[1].Arrival != 2 || got[1].FirstArrival {
		e.Fatalf("the second arrival's settled events = %+v, want a second event with arrival 2 and first_arrival false", got)
	}

	// An arrival whose every file was quarantined.
	e.createReceiver("b", "store", 11113)
	all := e.openReception("b", 2, at(300))
	bad := e.heldFile("b", 50, 301)
	bad.ReceptionID = all.ID
	_, err = e.p.HoldFiles(e.ctx, []tenant.QuarantinedFile{bad}, nil)
	e.ok("HoldFiles", err)
	_, err = e.p.StepReception(e.ctx, tenant.ReceptionStep{ID: all.ID, From: reception.Receiving, Event: reception.Quarantine, At: at(302)}, nil)
	e.ok("StepReception quarantine", err)
	got = e.settledEvents(start)
	if len(got) != 3 {
		e.Fatalf("an arrival that was all quarantined left %d settled events in all, want 3", len(got))
	}
	if q := got[2]; q.Reception != all.ID || q.State != reception.Quarantined || len(q.Series) != 0 || q.PatientLabel != "" ||
		len(q.Quarantined) != 1 || q.Quarantined[0] != (tenant.QuarantineCount{Code: tenant.QuarantineNotDICOM, Files: 1}) {
		e.Errorf("the all-quarantined arrival's settled event = %+v, want state quarantined, no series, not_dicom 1", q)
	}

	// No payload carries a UID, a Patient ID or a name: the JSON of each
	// holds none of the study, series or instance UIDs the suite uses.
	for _, ev := range got {
		b, err := json.Marshal(ev)
		e.ok("Marshal", err)
		if strings.Contains(string(b), "2.25.") {
			e.Errorf("a settled event holds a UID: %s", b)
		}
	}
}

// testStudyIngest guards the read of a study's arrivals: every arrival
// of its study in the order they came, each with its state, counts and what
// it brought, equal to what its settled event said; and a study the
// tenant does not have is not found.
func testStudyIngest(e *eenv) {
	e.createReceiver("a", "store", 11112)
	start := e.now()
	r := e.archiveStudy(studySpec{receiver: "a", patient: "pat-01", study: "stu-01", studyUID: 1, at: 100, seriesList: []seriesSpec{
		{label: "ser-a", modality: "MR", instances: 3},
		{label: "ser-b", modality: "CT", instances: 2},
	}})
	e.finishArchived(r, 110)
	second := e.openReception("a", 1, at(200))
	_, err := e.p.AddReceivedFiles(e.ctx, []tenant.ReceivedFile{file(second, 1, 500)}, at(201), nil)
	e.ok("AddReceivedFiles", err)
	// The second arrival is still receiving: the read shows it so far.
	got, err := e.p.StudyIngest(e.ctx, "pat-01", "stu-01")
	e.ok("StudyIngest", err)
	if len(got.Arrivals) != 2 || got.Truncated || got.Unended != 1 {
		e.Fatalf("StudyIngest listed %d arrivals (truncated %v, %d not ended), want 2 with 1 not ended", len(got.Arrivals), got.Truncated, got.Unended)
	}
	a1, a2 := got.Arrivals[0], got.Arrivals[1]
	if a1.Reception.ID != r.ID || a1.Reception.Arrival != 1 || a1.Reception.State != reception.Done || len(a1.Summary.Series) != 2 ||
		a1.Summary.Series[0].Label != "ser-a" || a1.Summary.Series[0].InstancesArchivedNow != 3 || a1.Summary.Series[1].InstancesArchivedNow != 2 {
		e.Errorf("the first arrival = %+v, want %s, arrival 1, done, ser-a with 3 and ser-b with 2", a1, r.ID)
	}
	if a2.Reception.ID != second.ID || a2.Reception.Arrival != 2 || a2.Reception.State != reception.Receiving || len(a2.Summary.Series) != 0 {
		e.Errorf("the second arrival = %+v, want %s, arrival 2, receiving, no series", a2, second.ID)
	}
	if ev := e.settledEvents(start); len(ev) != 1 || !sameSummary(ev[0].IngestSummary, a1.Summary) {
		e.Errorf("the settled event %+v and the read's summary %+v differ", ev, a1.Summary)
	}
	_, err = e.p.StudyIngest(e.ctx, "pat-01", "stu-99")
	e.wantKind("StudyIngest of a study the tenant does not have", err, fault.NotFound)
}

// sameSummary reports whether two summaries say the same.
func sameSummary(a, b tenant.IngestSummary) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// testStudySettledOnGiveUpAndRetry guards the event of a reception that
// ends because its unit of work gave up, by either way a unit is held as
// failed (a claim that finds the last attempt's lease ended, a failed last
// attempt), and of the retry of a failed reception: each writes exactly one
// study_settled event, state failed, in the transaction that failed it, a
// second claim over the same unit writes no other, and a retry's event names
// the reception it runs again.
func testStudySettledOnGiveUpAndRetry(e *eenv) {
	e.createReceiver("a", "store", 11112)
	start := e.now()
	give := func(id string, studyUID int) tenant.Reception {
		r, _ := e.identified("a", studyUID, studyUID)
		_, _, err := e.p.EnqueueWork(e.ctx, tenant.Work{ID: id, Kind: "archive", ReceptionID: r.ID, Due: at(0), MaxAttempts: 1}, T0)
		e.ok("EnqueueWork", err)
		return r
	}

	// A claim that finds the last attempt's lease ended.
	r1 := give("archive-1", 1)
	_, err := e.p.ClaimWork(e.ctx, "archive", "worker-1", at(20), time.Minute)
	e.ok("ClaimWork", err)
	_, err = e.p.ClaimWork(e.ctx, "archive", "worker-2", at(3600), time.Minute)
	e.wantKind("ClaimWork with only a unit whose last lease ended", err, fault.NotFound)
	got := e.settledEvents(start)
	if len(got) != 1 || got[0].Reception != r1.ID || got[0].State != reception.Failed || got[0].RetryOf != "" || got[0].Arrival != 1 {
		e.Fatalf("a reception whose work's lease ended wrote the settled events %+v, want one, failed, of %s", got, r1.ID)
	}
	_, err = e.p.ClaimWork(e.ctx, "archive", "worker-2", at(7200), time.Minute)
	e.wantKind("ClaimWork with nothing left", err, fault.NotFound)
	if got := e.settledEvents(start); len(got) != 1 {
		e.Errorf("a second claim over the same unit left %d settled events, want 1", len(got))
	}

	// A failed last attempt.
	r2 := give("archive-2", 2)
	w, err := e.p.ClaimWork(e.ctx, "archive", "worker-1", at(8000), time.Minute)
	e.ok("ClaimWork", err)
	_, err = e.p.FailWork(e.ctx, w.Fence(), "storage unreachable", at(8001))
	e.ok("FailWork, the last attempt", err)
	got = e.settledEvents(start)
	if len(got) != 2 || got[1].Reception != r2.ID || got[1].State != reception.Failed || got[1].RetryOf != "" {
		e.Fatalf("a reception whose last attempt failed wrote the settled events %+v, want a second, failed, of %s", got, r2.ID)
	}

	// The retry of a failed reception, given up in turn, names its origin.
	_, retry, err := e.p.RetryReception(e.ctx, r1.ID, e.id("rc"), "", at(9000), e.audit(), nil)
	e.ok("RetryReception", err)
	if got := e.settledEvents(start); len(got) != 2 {
		e.Fatalf("making a retry wrote %d settled events in all, want 2: it has not ended", len(got))
	}
	_, _, err = e.p.EnqueueWork(e.ctx, tenant.Work{ID: "archive-retry", Kind: "archive", ReceptionID: retry.ID, Due: at(0), MaxAttempts: 1}, T0)
	e.ok("EnqueueWork", err)
	w, err = e.p.ClaimWork(e.ctx, "archive", "worker-1", at(9100), time.Minute)
	e.ok("ClaimWork", err)
	_, err = e.p.FailWork(e.ctx, w.Fence(), "storage unreachable", at(9101))
	e.ok("FailWork, the retry's last attempt", err)
	got = e.settledEvents(start)
	if len(got) != 3 || got[2].Reception != retry.ID || got[2].State != reception.Failed || got[2].RetryOf != r1.ID {
		e.Fatalf("a retry given up wrote the settled events %+v, want a third, failed, of %s retrying %s", got, retry.ID, r1.ID)
	}
}
