// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// settledEvents reads every study_settled event of the tenant's feed, in
// commit order.
func (e *env) settledEvents() []*tenant.StudySettled {
	e.t.Helper()
	feed, ok := e.store.(tenant.Feed)
	if !ok {
		e.t.Fatal("the tenant store has no event feed")
	}
	page, err := feed.ReadEvents(e.ctx, "", []tenant.EventType{tenant.EventStudySettled}, 100)
	if err != nil {
		e.t.Fatal(err)
	}
	var out []*tenant.StudySettled
	for _, ev := range page.Events {
		if p, ok := ev.Payload.(*tenant.StudySettled); ok {
			out = append(out, p)
		}
	}
	return out
}

// ingest reads the study's arrivals as the completion read answers them,
// with whether every arrival has ended (the API's settled).
func (e *env) ingest(patient, study string) (tenant.StudyIngest, bool) {
	e.t.Helper()
	got, err := e.store.StudyIngest(e.ctx, patient, study)
	if err != nil {
		e.t.Fatal(err)
	}
	settled := true
	for _, a := range got.Arrivals {
		if !a.Reception.State.Ended() {
			settled = false
		}
	}
	return got, settled
}

// seriesSince lists the labels of the series first archived at or after
// since, the newest first.
func (e *env) seriesSince(since time.Time) []string {
	e.t.Helper()
	page, err := e.store.ListSeries(e.ctx, tenant.SeriesFilter{Order: tenant.OrderNewest, Range: tenant.TimeRange{Start: since}},
		master.Page{Limit: 100})
	if err != nil {
		e.t.Fatal(err)
	}
	var out []string
	for _, s := range page.Items {
		out = append(out, s.Label)
	}
	return out
}

// TestASeriesAfterSettlingIsANewArrival guards what a study answers when
// one of its series comes after it settled: the quiet period is counted
// from the last file of a reception, a settled reception never reopens, and
// a file of the study after it starts the next arrival. The read of the
// study's arrivals turns from settled to not settled at once and back once
// the new arrival ends; each arrival writes its own study_settled, the
// later one naming only the series it brought; the series list by archive
// time finds the new series, and the study list by archive time does not,
// since a study keeps the time it was first archived. An exact duplicate
// of an instance after that is an arrival too, settled with no series and
// counted duplicate, and it moves no catalog time.
func TestASeriesAfterSettlingIsANewArrival(t *testing.T) {
	e := newEnv(t, envOptions{})

	// Series 1: the two files of one series.
	e.send(studyFiles[:2]...)
	first := e.settle(1)[0]
	patient, study := first.PatientLabel, first.StudyLabel
	got, settled := e.ingest(patient, study)
	if !settled || len(got.Arrivals) != 1 || len(got.Arrivals[0].Summary.Series) != 1 {
		t.Fatalf("after series 1: settled %v, arrivals %+v", settled, got.Arrivals)
	}
	if ev := e.settledEvents(); len(ev) != 1 || !ev[0].FirstArrival || len(ev[0].Series) != 1 {
		t.Fatalf("after series 1: settled events %+v", ev)
	}
	series1 := got.Arrivals[0].Summary.Series[0].Label
	before, err := e.store.CatalogStudy(e.ctx, patient, study)
	if err != nil {
		t.Fatal(err)
	}

	// Series 2 of the same Study Instance UID, a minute later.
	e.clock.Advance(time.Minute)
	sent := e.clock.Now()
	e.send(studyFiles[2:]...)
	got, settled = e.ingest(patient, study)
	if settled || len(got.Arrivals) != 2 || got.Arrivals[0].Reception.ID != first.ID || !got.Arrivals[0].Reception.State.Ended() ||
		got.Arrivals[1].Reception.Arrival != 2 || got.Arrivals[1].Reception.State.Ended() {
		t.Fatalf("at once after series 2: settled %v, arrivals %+v", settled, got.Arrivals)
	}
	if ev := e.settledEvents(); len(ev) != 1 {
		t.Fatalf("a study_settled was written before the second arrival ended: %+v", ev)
	}
	e.settle(2)
	got, settled = e.ingest(patient, study)
	if !settled || len(got.Arrivals) != 2 {
		t.Fatalf("after series 2 settled: settled %v, arrivals %+v", settled, got.Arrivals)
	}
	ev := e.settledEvents()
	if len(ev) != 2 || ev[1].FirstArrival || ev[1].Arrival != 2 || ev[1].StudyLabel != study || len(ev[1].Series) != 1 ||
		ev[1].Series[0].Label == series1 || ev[1].Series[0].InstancesArchivedNow != 5 {
		t.Fatalf("after series 2 settled: settled events %+v", ev)
	}
	series2 := ev[1].Series[0].Label
	if s := e.seriesSince(sent); len(s) != 1 || s[0] != series2 {
		t.Fatalf("series archived since series 2 was sent: %v, want [%s]", s, series2)
	}
	studies, err := e.store.ListStudies(e.ctx, tenant.StudyFilter{Order: tenant.OrderNewest, Range: tenant.TimeRange{Start: sent}},
		master.Page{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(studies.Items) != 0 {
		t.Fatalf("a study first archived before series 2 is listed as archived since: %+v", studies.Items)
	}
	after, err := e.store.CatalogStudy(e.ctx, patient, study)
	if err != nil {
		t.Fatal(err)
	}
	if !after.Created.Equal(before.Created) || !after.Updated.After(before.Updated) {
		t.Fatalf("study times before %v/%v, after series 2 %v/%v", before.Created, before.Updated, after.Created, after.Updated)
	}

	// An exact duplicate of an instance of series 1, a minute later.
	e.clock.Advance(time.Minute)
	dupSent := e.clock.Now()
	e.send(studyFiles[0])
	if _, settled = e.ingest(patient, study); settled {
		t.Fatal("at once after the duplicate the study still reads settled")
	}
	rs := byArrival(e.settle(3))
	third := rs[2]
	if !done(third) || third.Arrival != 3 || third.Counts.FilesDuplicate != 1 || third.Counts.FilesArchived != 0 {
		t.Fatalf("the duplicate's arrival %+v", third)
	}
	if _, settled = e.ingest(patient, study); !settled {
		t.Fatal("after the duplicate's arrival ended the study does not read settled")
	}
	ev = e.settledEvents()
	if len(ev) != 3 || ev[2].Arrival != 3 || len(ev[2].Series) != 0 || ev[2].Counts.FilesDuplicate != 1 {
		t.Fatalf("after the duplicate: settled events %+v", ev)
	}
	if s := e.seriesSince(dupSent); len(s) != 0 {
		t.Fatalf("a duplicate made a series archived since: %v", s)
	}
	last, err := e.store.CatalogStudy(e.ctx, patient, study)
	if err != nil {
		t.Fatal(err)
	}
	if !last.Updated.Equal(after.Updated) {
		t.Fatalf("a duplicate moved the study's update time from %v to %v", after.Updated, last.Updated)
	}
}
