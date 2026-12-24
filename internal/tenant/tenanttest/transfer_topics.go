// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"fmt"
	"slices"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The tests of what a transfer keeps beside its items: since when a job
// waits, the profile versions its confirmation compares, and the topics it
// carries into the target.

// testTransferWaiting guards since when a job waits: a job made waits not;
// the first mark records its time and a later mark keeps it, as the job's
// own record reads it; the next step started clears it, so a later wait
// counts from its own first mark; a job ended is answered as it is; a job
// that does not exist is NotFound.
func testTransferWaiting(e *tenv) {
	e.transferSetup()
	id := e.id("j")
	_, err := e.queueTransfer(id, tenant.JobTarget{PatientLabel: "pat-01", StudyLabel: "stu-1"}, false, 10)
	e.ok("QueueTransfer", err)
	tj, err := e.p.TransferJob(e.ctx, id)
	e.ok("TransferJob", err)
	if !tj.WaitingSince.IsZero() {
		e.Fatalf("a job just made waits since %v", tj.WaitingSince)
	}
	since, err := e.p.MarkTransferWaiting(e.ctx, id, at(20))
	e.ok("MarkTransferWaiting", err)
	if !since.Equal(at(20)) {
		e.Fatalf("the first mark answered %v, want %v", since, at(20))
	}
	since, err = e.p.MarkTransferWaiting(e.ctx, id, at(30))
	e.ok("MarkTransferWaiting again", err)
	if !since.Equal(at(20)) {
		e.Fatalf("a later mark answered %v, want the first %v", since, at(20))
	}
	if tj, err = e.p.TransferJob(e.ctx, id); err != nil || !tj.WaitingSince.Equal(at(20)) {
		e.Fatalf("the job reads waiting since %v (%v), want %v", tj.WaitingSince, err, at(20))
	}
	tj, err = e.p.StartTransferStep(e.ctx, id, tenant.TransferCopying, at(40))
	e.ok("StartTransferStep copying", err)
	if !tj.WaitingSince.IsZero() {
		e.Fatalf("after a step started the job waits since %v, want no wait", tj.WaitingSince)
	}
	since, err = e.p.MarkTransferWaiting(e.ctx, id, at(50))
	e.ok("MarkTransferWaiting after a step", err)
	if !since.Equal(at(50)) {
		e.Fatalf("a wait after a step answered %v, want its own %v", since, at(50))
	}
	_, err = e.p.EndTransfer(e.ctx, id, tenant.JobFailed, "stopped", at(60))
	e.ok("EndTransfer", err)
	if since, err = e.p.MarkTransferWaiting(e.ctx, id, at(70)); err != nil || !since.Equal(at(50)) {
		e.Fatalf("a mark of an ended job answered %v (%v), want it left at %v", since, err, at(50))
	}
	_, err = e.p.MarkTransferWaiting(e.ctx, "nojob", at(70))
	e.wantKind("a mark of a job that does not exist", err, fault.NotFound)
}

// testTransferFoundProfile guards what a confirmation compares an
// instance's de-identification with: FindTransferred answers the profile
// version the instance records and the one its reception's routing chose in
// place of the receiver's, and the receiver of the reception that archived
// it; an instance archived as received under no route answers neither
// profile.
func testTransferFoundProfile(e *tenv) {
	e.createReceiver("recv", "store", 11112)
	v, _ := e.create(newVersion("by-route", "the route's"), 1)
	chosen := v.Ref()
	e.archiveStudy(studySpec{receiver: "recv", patient: "pat-r", study: "stu-r", studyUID: 5, at: 10, profile: chosen,
		route: tenant.ReceptionRoute{Route: "to-trial", Profile: chosen}, seriesList: []seriesSpec{{label: "ser-r", instances: 1}}})
	e.archiveStudy(studySpec{receiver: "recv", patient: "pat-a", study: "stu-a", studyUID: 6, at: 20,
		seriesList: []seriesSpec{{label: "ser-a", instances: 1}}})
	got, err := e.p.FindTransferred(e.ctx, []string{instanceOf(5, 0, 0), instanceOf(6, 0, 0)})
	e.ok("FindTransferred", err)
	if f := got[instanceOf(5, 0, 0)]; f.Profile != chosen || f.Chosen != chosen || f.Receiver != "recv" {
		e.Errorf("an instance its route de-identified is found as %+v, want %v recorded and chosen", f, chosen)
	}
	if f, ok := got[instanceOf(6, 0, 0)]; !ok || !f.Profile.IsZero() || !f.Chosen.IsZero() || f.Receiver != "recv" {
		e.Errorf("an instance archived as received is found as %+v (%v), want no profile", f, ok)
	}
}

// testTransferCarriesTopics guards the topics a transfer carries into the
// target: each row named gets the names it lacks, recorded added at the
// time by the transfer's key, a name the tenant did not use made; a name it
// holds already keeps when and by whom it was added; each row that gained
// any gets one topics_changed event; a row the catalog does not hold is left
// out and answered missing; carried again, nothing changes and no event is written; a row may
// pass the bound a change keeps, as a merge's may; a masked caller reads
// the carried topics as it reads any (a row archived as received is not
// found); and a name that cannot be a topic, or an author that is not a key,
// is refused.
func testTransferCarriesTopics(e *tenv) {
	items := e.transferSetup()
	ser := items[0].Path
	stu := label.Path{Patient: ser.Patient, Study: ser.Study}
	pat := label.Path{Patient: ser.Patient}
	_, err := e.changeTopics(stu, []string{"kept"}, nil, 5)
	e.ok("ChangeTopics", err)
	from := e.now()
	rows := []tenant.TransferTopics{
		{Path: ser, Names: []string{"trial-x", "needs-review"}},
		{Path: stu, Names: []string{"kept", "cohort-b"}},
		{Path: pat, Names: []string{"consented"}},
		{Path: label.Path{Patient: "pat-01", Study: "stu-9"}, Names: []string{"never-made"}},
	}
	missing, err := e.p.CarryTransferTopics(e.ctx, rows, "k-admin", at(30))
	e.ok("CarryTransferTopics", err)
	if !slices.Equal(missing, []label.Path{rows[3].Path}) {
		e.Errorf("the carry answered %v missing, want the row the catalog does not hold", missing)
	}
	e.wantTopics("carried", ser, "needs-review", "trial-x")
	e.wantTopics("carried", stu, "cohort-b", "kept")
	e.wantTopics("carried", pat, "consented")
	row, err := e.p.TopicsOf(e.ctx, stu, false)
	e.ok("TopicsOf", err)
	for _, x := range row.Topics {
		want := tenant.Topic{Name: x.Name, Added: at(30), AddedBy: "k-admin"}
		if x.Name == "kept" {
			want = tenant.Topic{Name: "kept", Added: at(5), AddedBy: topicBy}
		}
		if x != want {
			e.Errorf("the study's topic reads %+v, want %+v", x, want)
		}
	}
	if names := e.allTopicNames(tenant.TopicNameFilter{}, 10); slices.Contains(names, "study/never-made=1") ||
		!slices.Contains(names, "series/trial-x=1") {
		e.Errorf("after the carry the names are %v", names)
	}
	ev := e.topicEvents(from)
	if len(ev) != 3 {
		e.Fatalf("%d topics_changed events, want one per row that gained a name: %+v", len(ev), ev)
	}
	byLevel := map[string]*tenant.TopicsChanged{}
	for _, x := range ev {
		byLevel[x.Level] = x
	}
	if s := byLevel[tenant.TopicSeries]; s == nil || s.SeriesLabel != ser.Series || !slices.Equal(s.Added, []string{"needs-review", "trial-x"}) || s.SeriesID == "" {
		e.Errorf("the series' event is %+v", s)
	}
	if s := byLevel[tenant.TopicStudy]; s == nil || !slices.Equal(s.Added, []string{"cohort-b"}) || len(s.Removed) != 0 {
		e.Errorf("the study's event is %+v, want only the name it gained", s)
	}
	again := e.now()
	_, err = e.p.CarryTransferTopics(e.ctx, rows, "k-admin", at(31))
	e.ok("CarryTransferTopics again", err)
	if ev := e.topicEvents(again); len(ev) != 0 {
		e.Errorf("a carry run again wrote %+v", ev)
	}

	// Past the bound a change keeps.
	var full []string
	for i := range tenant.MaxTopicsPerRow + 2 {
		full = append(full, fmt.Sprintf("t%02d", i))
	}
	missing, err = e.p.CarryTransferTopics(e.ctx, []tenant.TransferTopics{{Path: pat, Names: full}}, tenant.TopicLocalOwner, at(32))
	e.ok("CarryTransferTopics past the bound", err)
	if len(missing) != 0 {
		e.Errorf("a row the catalog holds was answered missing: %v", missing)
	}
	if names, _ := e.topicNames(pat, false); len(names) != tenant.MaxTopicsPerRow+3 {
		e.Errorf("the patient holds %d topics, want every name carried (%d)", len(names), tenant.MaxTopicsPerRow+3)
	}
	// A masked caller reads a row archived as received as it reads any.
	_, err = e.p.TopicsOf(e.ctx, ser, true)
	e.wantKind("a masked read of a row archived as received", err, fault.NotFound)

	_, err = e.p.CarryTransferTopics(e.ctx, []tenant.TransferTopics{{Path: ser, Names: []string{"Bad Name"}}}, "k-admin", at(33))
	e.wantKind("a name that cannot be a topic", err, fault.Invalid)
	_, err = e.p.CarryTransferTopics(e.ctx, []tenant.TransferTopics{{Path: ser, Names: []string{"x"}}}, "not a key", at(33))
	e.wantKind("an author that is not a key", err, fault.Invalid)
}
