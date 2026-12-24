// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// topicBy is the key id the suite's topic changes are made by.
const topicBy = "K1234567890a"

// changeTopics adds and removes names on the row of p at second s, and
// returns what the change did or its error.
func (e *penv) changeTopics(p label.Path, add, remove []string, s int) (tenant.TopicChanged, error) {
	return e.p.ChangeTopics(e.ctx, tenant.TopicChange{Path: p, Add: add, Remove: remove, By: topicBy, Now: at(s)}, e.audit(), nil)
}

// topicNames returns the names of the row of p, in order, as a read
// answers them (masked or not), or the read's error.
func (e *penv) topicNames(p label.Path, masked bool) ([]string, error) {
	row, err := e.p.TopicsOf(e.ctx, p, masked)
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, t := range row.Topics {
		out = append(out, t.Name)
	}
	return out, nil
}

// wantTopics fails the test unless the row of p holds exactly names.
func (e *penv) wantTopics(when string, p label.Path, names ...string) {
	e.Helper()
	got, err := e.topicNames(p, false)
	if err != nil {
		e.Errorf("%s: the topics of %v: %v", when, p, err)
		return
	}
	if names == nil {
		names = []string{}
	}
	if !slices.Equal(got, names) {
		e.Errorf("%s: %v holds %v, want %v", when, p, got, names)
	}
}

// allTopicNames reads every page of topic names f keeps, limit to a page,
// as level/name=rows.
func (e *penv) allTopicNames(f tenant.TopicNameFilter, limit int) []string {
	e.Helper()
	var out []string
	page := master.Page{Limit: limit}
	for range 100 {
		names, next, err := e.p.ListTopicNames(e.ctx, f, page)
		e.ok("ListTopicNames", err)
		for _, n := range names {
			out = append(out, fmt.Sprintf("%s/%s=%d", n.Level, n.Name, n.Rows))
		}
		if next == "" {
			return out
		}
		page.Cursor = next
	}
	e.Fatal("a list of topic names did not end")
	return nil
}

// topicEvents returns the topics_changed events after the cursor.
func (e *cenv) topicEvents(after string) []*tenant.TopicsChanged {
	e.Helper()
	all, _ := e.readAll(after, 1000, tenant.EventTopicsChanged)
	var out []*tenant.TopicsChanged
	for _, ev := range all {
		p, ok := ev.Payload.(*tenant.TopicsChanged)
		if !ok {
			e.Fatalf("a topics_changed event reads %+v", ev.Payload)
		}
		out = append(out, p)
	}
	return out
}

// testTopics guards a row's topics: an add reads back with who added it and
// when; an add of a name held changes nothing and writes no event; a remove
// takes the name; a change of a row the catalog does not hold is NotFound;
// a name outside the alphabet, a name added and removed, and an empty
// change are Invalid; the 33rd topic of a row is a Precondition failure
// with nothing changed; a guard that refuses rolls back the change, its
// event and its entry; each change that did something writes one
// topics_changed event with the row's labels and ids and the names, and
// its audit entry; topics are not inherited; and the list of names counts
// the rows of each level holding each name, by level then name, paging
// with a level filter.
func testTopics(e *cenv) {
	e.setupTwo()
	ser := label.Path{Patient: "pat-01", Study: "stu-1", Series: "ser-" + uidOf(2, 100)}
	stu := label.Path{Patient: "pat-01", Study: "stu-1"}
	pat := label.Path{Patient: "pat-01"}
	from := e.now()

	got, err := e.changeTopics(ser, []string{"trial-x", "needs-review"}, nil, 10)
	e.ok("ChangeTopics", err)
	if !slices.Equal(got.Added, []string{"needs-review", "trial-x"}) || len(got.Removed) != 0 || len(got.Row.Topics) != 2 {
		e.Fatalf("an add did %+v", got)
	}
	row, err := e.p.TopicsOf(e.ctx, ser, false)
	e.ok("TopicsOf", err)
	if len(row.Topics) != 2 || row.Topics[0] != (tenant.Topic{Name: "needs-review", Added: at(10), AddedBy: topicBy}) ||
		row.IDs.Series == "" || row.IDs.Study == "" || row.IDs.Patient == "" {
		e.Fatalf("the series' topics read %+v", row)
	}
	// Not inherited: the study and patient hold none.
	e.wantTopics("a series' topics", stu)
	e.wantTopics("a series' topics", pat)

	// An add of a name held: nothing done, no event.
	got, err = e.changeTopics(ser, []string{"trial-x"}, nil, 11)
	e.ok("ChangeTopics again", err)
	if len(got.Added) != 0 || len(got.Row.Topics) != 2 {
		e.Errorf("an add of a held name did %+v", got)
	}
	// A remove of one held and one not.
	got, err = e.changeTopics(ser, nil, []string{"needs-review", "never-held"}, 12)
	e.ok("ChangeTopics remove", err)
	if !slices.Equal(got.Removed, []string{"needs-review"}) {
		e.Errorf("a remove did %+v", got)
	}
	e.wantTopics("after a remove", ser, "trial-x")

	ev := e.topicEvents(from)
	if len(ev) != 2 {
		e.Fatalf("%d topics_changed events, want 2 (the add, the remove; not the add that changed nothing): %+v", len(ev), ev)
	}
	if a := ev[0]; a.Level != tenant.TopicSeries || a.PatientLabel != "pat-01" || a.StudyLabel != "stu-1" || a.SeriesLabel != ser.Series ||
		a.SeriesID != row.IDs.Series || a.StudyID != row.IDs.Study || a.PatientID != row.IDs.Patient ||
		!slices.Equal(a.Added, []string{"needs-review", "trial-x"}) || len(a.Removed) != 0 {
		e.Errorf("the add's event is %+v", a)
	}
	if r := ev[1]; !slices.Equal(r.Removed, []string{"needs-review"}) || len(r.Added) != 0 {
		e.Errorf("the remove's event is %+v", r)
	}

	// Refusals.
	_, err = e.changeTopics(label.Path{Patient: "pat-01", Study: "stu-9"}, []string{"x"}, nil, 13)
	e.wantKind("a change of a study the catalog lacks", err, fault.NotFound)
	_, err = e.changeTopics(label.Path{Patient: "pat-77"}, []string{"x"}, nil, 13)
	e.wantKind("a change of a patient the catalog lacks", err, fault.NotFound)
	for _, bad := range []string{"Trial", "with space", "", string(make([]byte, tenant.MaxTopicName+1))} {
		_, err = e.changeTopics(ser, []string{bad}, nil, 13)
		e.wantKind(fmt.Sprintf("a topic %q", bad), err, fault.Invalid)
	}
	_, err = e.changeTopics(ser, []string{"a"}, []string{"a"}, 13)
	e.wantKind("a name added and removed", err, fault.Invalid)
	_, err = e.changeTopics(ser, nil, nil, 13)
	e.wantKind("an empty change", err, fault.Invalid)

	// The bound: 31 more fit beside trial-x, the 33rd does not.
	var more []string
	for i := range tenant.MaxTopicsPerRow - 1 {
		more = append(more, fmt.Sprintf("t%02d", i))
	}
	_, err = e.changeTopics(ser, more, nil, 14)
	e.ok("ChangeTopics to the bound", err)
	_, err = e.changeTopics(ser, []string{"one-too-many"}, nil, 15)
	e.wantKind("the 33rd topic", err, fault.Precondition)
	// A change that removes one and adds one stays at the bound.
	_, err = e.changeTopics(ser, []string{"swapped-in"}, []string{"t00"}, 16)
	e.ok("ChangeTopics at the bound", err)
	if names, _ := e.topicNames(ser, false); len(names) != tenant.MaxTopicsPerRow || slices.Contains(names, "one-too-many") {
		e.Errorf("at the bound the series holds %d topics: %v", len(names), names)
	}

	// A guard that refuses rolls everything back.
	before := e.now()
	a := e.audit()
	_, err = e.p.ChangeTopics(e.ctx, tenant.TopicChange{Path: stu, Add: []string{"guarded"}, By: topicBy, Now: at(17)}, a,
		func(context.Context) error { return fault.New(fault.Denied, "no") })
	e.wantKind("a change its guard refuses", err, fault.Denied)
	e.wantTopics("after a refused guard", stu)
	if len(e.topicEvents(before)) != 0 || e.auditIDs()[a.ID] {
		e.Error("a change its guard refused left its event or its entry")
	}
	// A change writes its entry.
	a = e.audit()
	_, err = e.p.ChangeTopics(e.ctx, tenant.TopicChange{Path: stu, Add: []string{"trial-x"}, By: tenant.TopicLocalOwner, Now: at(18)}, a, nil)
	e.ok("ChangeTopics of a study", err)
	if !e.auditIDs()[a.ID] {
		e.Error("a change of topics wrote no audit entry")
	}
	_, err = e.changeTopics(pat, []string{"trial-x", "cohort-a"}, nil, 19)
	e.ok("ChangeTopics of a patient", err)
	_, err = e.changeTopics(label.Path{Patient: "pat-01", Study: "stu-2", Series: "ser-" + uidOf(2, 200)}, []string{"trial-x"}, nil, 20)
	e.ok("ChangeTopics of another series", err)

	// The names, by level then name, on pages of two, and of one level.
	all := e.allTopicNames(tenant.TopicNameFilter{}, 2)
	want := []string{"patient/cohort-a=1", "patient/trial-x=1", "study/trial-x=1"}
	if len(all) < 4 || !slices.Equal(all[:3], want) || !slices.Contains(all, "series/trial-x=2") || !slices.Contains(all, "series/swapped-in=1") {
		e.Errorf("the topic names are %v", all)
	}
	if got := e.allTopicNames(tenant.TopicNameFilter{Level: tenant.TopicStudy}, 1); !slices.Equal(got, []string{"study/trial-x=1"}) {
		e.Errorf("the study topic names are %v", got)
	}
	page, next, err := e.p.ListTopicNames(e.ctx, tenant.TopicNameFilter{}, master.Page{Limit: 1})
	e.ok("ListTopicNames", err)
	_, _, err = e.p.ListTopicNames(e.ctx, tenant.TopicNameFilter{Masked: true}, master.Page{Limit: 1, Cursor: next})
	e.wantKind("a cursor of another filter", err, fault.Invalid)
	if len(page) != 1 {
		e.Errorf("a page of one holds %v", page)
	}
}

// testTopicsFollowCorrections guards topics through the corrections: a
// series deleted takes its topics out of every read and the list of names,
// its undo brings them back; a study deleted and purged loses its topics
// and its series' for good; a patient deleted and undone has them again; a
// relabel keeps them on the row under its new labels; a study moved keeps
// its own and its series'; a merge gives the patient kept every name of the
// patient merged, its undo gives the merged patient back its own, each with
// a topics_changed event for the names its patient gained; and a merge
// purged keeps nothing for an undo.
func testTopicsFollowCorrections(e *cenv) {
	e.setupMove()
	s1 := label.Path{Patient: "pat-01", Study: "stu-1", Series: "ser-" + uidOf(2, 100)}
	stu1 := label.Path{Patient: "pat-01", Study: "stu-1"}
	stu2 := label.Path{Patient: "pat-01", Study: "stu-2"}
	pat1, pat2 := label.Path{Patient: "pat-01"}, label.Path{Patient: "pat-02"}
	for i, p := range []label.Path{s1, stu1, stu2, pat1} {
		_, err := e.changeTopics(p, []string{"kept", fmt.Sprintf("own-%d", i)}, nil, 10+i)
		e.ok("ChangeTopics", err)
	}
	_, err := e.changeTopics(pat2, []string{"kept", "dest-only"}, nil, 20)
	e.ok("ChangeTopics of pat-02", err)

	// A series deleted and undone.
	c := e.prepareDelete(tenant.CorrectionTarget{Patient: s1.Patient, Study: s1.Study, Series: s1.Series}, 100)
	c = e.commit(c.ID, 110, nil)
	_, err = e.p.TopicsOf(e.ctx, s1, false)
	e.wantKind("the topics of a deleted series", err, fault.NotFound)
	if names := e.allTopicNames(tenant.TopicNameFilter{Level: tenant.TopicSeries}, 10); len(names) != 0 {
		e.Errorf("a deleted series' names are still listed: %v", names)
	}
	_, err = e.p.UndoCorrection(e.ctx, c.ID, "the wrong series", at(120), e.audit(), nil)
	e.ok("UndoCorrection", err)
	e.wantTopics("a series' delete undone", s1, "kept", "own-0")

	// A study deleted and purged: its topics and its series' go for good.
	c = e.prepareDelete(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1"}, 200)
	c = e.commit(c.ID, 210, nil)
	_, err = e.p.TopicsOf(e.ctx, stu1, false)
	e.wantKind("the topics of a deleted study", err, fault.NotFound)
	_, err = e.p.StartPurge(e.ctx, c.ID, c.PurgeAfter, nil, nil)
	e.ok("StartPurge", err)
	_, err = e.p.FinishPurge(e.ctx, tenant.PurgeFinish{ID: c.ID, Now: c.PurgeAfter.Add(1)})
	e.ok("FinishPurge", err)
	for _, l := range []string{tenant.TopicSeries, tenant.TopicStudy} {
		for _, n := range e.allTopicNames(tenant.TopicNameFilter{Level: l}, 10) {
			if n == "study/own-1=1" || n == "series/own-0=1" {
				e.Errorf("a purged study's topic is still listed: %s", n)
			}
		}
	}

	// A patient deleted and undone: its topics, and its study's, again.
	c = e.prepareDelete(tenant.CorrectionTarget{Patient: "pat-01"}, 300)
	c = e.commit(c.ID, 310, nil)
	_, err = e.p.TopicsOf(e.ctx, pat1, false)
	e.wantKind("the topics of a deleted patient", err, fault.NotFound)
	_, err = e.p.UndoCorrection(e.ctx, c.ID, "the wrong patient", at(320), e.audit(), nil)
	e.ok("UndoCorrection of the patient", err)
	e.wantTopics("a patient's delete undone", pat1, "kept", "own-3")
	e.wantTopics("a patient's delete undone", stu2, "kept", "own-2")

	// A relabel of the study: its topics under the new label.
	r, _, err := e.prepareRelabel(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-2"}, "stu-22", 400)
	e.ok("PrepareCorrection of a relabel", err)
	seriesList, err := e.p.CorrectionSeries(e.ctx, r.ID)
	e.ok("CorrectionSeries", err)
	manifests := map[string]tenant.SHA256{}
	for i, s := range seriesList {
		manifests[s.SeriesUID] = sum(1900 + i)
	}
	rc := e.commit(r.ID, 410, manifests)
	stu22 := label.Path{Patient: "pat-01", Study: "stu-22"}
	e.wantTopics("a study relabeled", stu22, "kept", "own-2")
	_, err = e.p.StartPurge(e.ctx, rc.ID, rc.PurgeAfter, nil, nil)
	e.ok("StartPurge of the relabel", err)
	_, err = e.p.FinishPurge(e.ctx, tenant.PurgeFinish{ID: rc.ID, Now: rc.PurgeAfter.Add(1)})
	e.ok("FinishPurge of the relabel", err)

	// A merge of pat-01 into pat-02, undone: the union, then each its own.
	from := e.now()
	m, _, err := e.prepareMove(tenant.CorrectionTarget{Patient: "pat-01"}, "pat-02", 500)
	e.ok("PrepareCorrection of a merge", err)
	e.commitMove(m, 510)
	e.wantTopics("a merge", pat2, "dest-only", "kept", "own-3")
	e.wantTopics("a merge", label.Path{Patient: "pat-02", Study: "stu-22"}, "kept", "own-2")
	// The patient kept gets an event for the name it gained, and only that:
	// a study moves with its topics, which change on no row.
	kept, err := e.p.TopicsOf(e.ctx, pat2, false)
	e.ok("TopicsOf the patient kept", err)
	ev := e.topicEvents(from)
	if len(ev) != 1 || ev[0].Level != tenant.TopicPatient || ev[0].PatientLabel != "pat-02" || ev[0].PatientID != kept.IDs.Patient ||
		!slices.Equal(ev[0].Added, []string{"own-3"}) || len(ev[0].Removed) != 0 {
		e.Errorf("a merge's topics_changed events are %+v, want one for pat-02 adding own-3", ev)
	}
	undone := e.now()
	_, err = e.p.UndoCorrection(e.ctx, m.ID, "two patients after all", at(520), e.audit(), nil)
	e.ok("UndoCorrection of a merge", err)
	e.wantTopics("a merge undone", pat1, "kept", "own-3")
	e.wantTopics("a merge undone", pat2, "dest-only", "kept", "own-3")
	e.wantTopics("a merge undone", stu22, "kept", "own-2")
	// The patient made again gets its names back in an event; the patient
	// kept keeps what it was given, so it gets none.
	back, err := e.p.TopicsOf(e.ctx, pat1, false)
	e.ok("TopicsOf the patient made again", err)
	ev = e.topicEvents(undone)
	if len(ev) != 1 || ev[0].PatientLabel != "pat-01" || ev[0].PatientID != back.IDs.Patient || !slices.Equal(ev[0].Added, []string{"kept", "own-3"}) {
		e.Errorf("an undone merge's topics_changed events are %+v, want one for pat-01 adding kept and own-3", ev)
	}
}

// testTopicsMoveKeeps guards a study's move to another patient: the study
// and its series keep their topics under the new patient, and the patient
// it left keeps its own.
func testTopicsMoveKeeps(e *cenv) {
	e.setupMove()
	s1 := label.Path{Patient: "pat-01", Study: "stu-1", Series: "ser-" + uidOf(2, 100)}
	for i, p := range []label.Path{s1, {Patient: "pat-01", Study: "stu-1"}, {Patient: "pat-01"}} {
		_, err := e.changeTopics(p, []string{fmt.Sprintf("own-%d", i)}, nil, 10+i)
		e.ok("ChangeTopics", err)
	}
	mv, _, err := e.prepareMove(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1"}, "pat-02", 100)
	e.ok("PrepareCorrection of a move", err)
	e.commitMove(mv, 110)
	e.wantTopics("a study moved", label.Path{Patient: "pat-02", Study: "stu-1"}, "own-1")
	e.wantTopics("a study moved", label.Path{Patient: "pat-02", Study: "stu-1", Series: s1.Series}, "own-0")
	e.wantTopics("a study moved", label.Path{Patient: "pat-01"}, "own-2")
	e.wantTopics("a study moved", label.Path{Patient: "pat-02"})
}

// testTopicsMergePurged guards the topics a merge keeps for its undo: once
// the merge is purged, the merged patient's own rows are gone from the
// hidden table, and the patient kept still holds every name.
func testTopicsMergePurged(e *cenv) {
	e.setupMove()
	_, err := e.changeTopics(label.Path{Patient: "pat-01"}, []string{"merged-name"}, nil, 10)
	e.ok("ChangeTopics", err)
	m, _, err := e.prepareMove(tenant.CorrectionTarget{Patient: "pat-01"}, "pat-02", 500)
	e.ok("PrepareCorrection of a merge", err)
	e.commitMove(m, 510)
	_, err = e.p.StartPurge(e.ctx, m.ID, at(700), &master.AuditEntry{ID: e.id("a"), Time: at(700), Method: "PurgeCorrection",
		Outcome: master.OutcomeDone}, nil)
	e.ok("StartPurge of a merge", err)
	f, err := e.p.FinishPurge(e.ctx, tenant.PurgeFinish{ID: m.ID, Now: at(800)})
	e.ok("FinishPurge of a merge", err)
	if f.State != record.StatePurged {
		e.Fatalf("a purged merge is %s", f.State)
	}
	e.wantTopics("a merge purged", label.Path{Patient: "pat-02"}, "merged-name")
	if got := e.allTopicNames(tenant.TopicNameFilter{Level: tenant.TopicPatient}, 10); !slices.Equal(got, []string{"patient/merged-name=1"}) {
		e.Errorf("after a merge's purge the patient names are %v", got)
	}
}

// testTopicsMasked guards what a masked caller is answered: a series or a
// study archived as received, and a patient none of whose studies is
// seen, is NotFound to a change and a read, with nothing changed; a row
// archived de-identified is changed and read as for anyone; and the list
// of names counts only rows it may see, so a name held only by rows
// archived as received is not listed to it.
func testTopicsMasked(e *cenv) {
	e.createReceiver("recv-a", "store", 11112)
	v, _ := e.create(newVersion("research", "one"), 1)
	deid := v.Ref()
	e.archiveStudy(studySpec{receiver: "recv-a", patient: "pat-d", study: "stu-d", studyUID: 1, at: 10, profile: deid,
		seriesList: []seriesSpec{{label: "ser-d", modality: "MR", instances: 1}}})
	e.archiveStudy(studySpec{receiver: "recv-a", patient: "pat-r", study: "stu-r", studyUID: 2, at: 20,
		seriesList: []seriesSpec{{label: "ser-r", modality: "MR", instances: 1}}})
	seen := []label.Path{{Patient: "pat-d"}, {Patient: "pat-d", Study: "stu-d"}, {Patient: "pat-d", Study: "stu-d", Series: "ser-d"}}
	received := []label.Path{{Patient: "pat-r"}, {Patient: "pat-r", Study: "stu-r"}, {Patient: "pat-r", Study: "stu-r", Series: "ser-r"}}
	for i, p := range received {
		_, err := e.changeTopics(p, []string{"only-received"}, nil, 30+i)
		e.ok("ChangeTopics of a row archived as received, unmasked", err)
		_, err = e.p.ChangeTopics(e.ctx, tenant.TopicChange{Path: p, Add: []string{"masked-add"}, By: topicBy, Masked: true, Now: at(40)},
			e.audit(), nil)
		e.wantKind(fmt.Sprintf("a masked change of %v", p), err, fault.NotFound)
		_, err = e.topicNames(p, true)
		e.wantKind(fmt.Sprintf("a masked read of %v", p), err, fault.NotFound)
		e.wantTopics("after a masked change refused", p, "only-received")
	}
	for i, p := range seen {
		_, err := e.p.ChangeTopics(e.ctx, tenant.TopicChange{Path: p, Add: []string{"shared-name"}, By: topicBy, Masked: true, Now: at(50 + i)},
			e.audit(), nil)
		e.ok(fmt.Sprintf("a masked change of %v", p), err)
		if names, err := e.topicNames(p, true); err != nil || !slices.Equal(names, []string{"shared-name"}) {
			e.Errorf("a masked read of %v answers %v, %v", p, names, err)
		}
	}
	masked := e.allTopicNames(tenant.TopicNameFilter{Masked: true}, 10)
	if want := []string{"patient/shared-name=1", "study/shared-name=1", "series/shared-name=1"}; !slices.Equal(masked, want) {
		e.Errorf("a masked list of names is %v, want %v", masked, want)
	}
	all := e.allTopicNames(tenant.TopicNameFilter{}, 10)
	if !slices.Contains(all, "series/only-received=1") || !slices.Contains(all, "patient/only-received=1") {
		e.Errorf("an unmasked list of names is %v", all)
	}
}

// testTopicsConcurrent guards the bound under concurrent changes: adds of
// distinct names to one row from several callers at once never leave it
// holding more than MaxTopicsPerRow.
func testTopicsConcurrent(e *cenv) {
	e.setupTwo()
	p := label.Path{Patient: "pat-01", Study: "stu-2"}
	errs := make(chan error, 8)
	for g := range 8 {
		go func() {
			var names []string
			for i := range 5 {
				names = append(names, fmt.Sprintf("g%d-%d", g, i))
			}
			_, err := e.changeTopics(p, names, nil, 10+g)
			errs <- err
		}()
	}
	for range 8 {
		if err := <-errs; err != nil && fault.KindOf(err) != fault.Precondition {
			e.Errorf("a concurrent add failed: %v", err)
		}
	}
	if names, err := e.topicNames(p, false); err != nil || len(names) > tenant.MaxTopicsPerRow || len(names)%5 != 0 {
		e.Errorf("after concurrent adds the study holds %d topics (%v): each add is all or nothing, at most %d", len(names), err,
			tenant.MaxTopicsPerRow)
	}
}

// testRebuildKeepsTopics guards topics through a rebuild that replaces the
// catalog: the topics of a row both catalogs hold stay on it (they are in
// no file, and follow the row's stable id), and those of a series the new
// catalog lacks go with it, from every read and from the list of names.
func testRebuildKeepsTopics(e *renv) {
	e.rebuildSetup()
	kept := label.Path{Patient: "pat-01", Study: "stu-1", Series: "ser-" + uidOf(2, 100)}
	gone := label.Path{Patient: "pat-01", Study: "stu-1", Series: "ser-" + uidOf(2, 101)}
	stu := label.Path{Patient: "pat-01", Study: "stu-1"}
	pat := label.Path{Patient: "pat-01"}
	for i, p := range []label.Path{kept, gone, stu, pat} {
		_, err := e.changeTopics(p, []string{"before-rebuild", fmt.Sprintf("own-%d", i)}, nil, i)
		e.ok("ChangeTopics", err)
	}
	var shadow []liveSeries
	for _, s := range e.liveSeries() {
		if s.series.SeriesUID != uidOf(2, 101) {
			shadow = append(shadow, s)
		}
	}
	e.createRebuild("rb-topics", tenant.RebuildReplace)
	w := e.claimRebuild(at(10))
	e.build(w, shadow, 1000)
	_, err := e.p.ActivateCatalog(e.ctx, w.Fence(), at(30))
	e.ok("ActivateCatalog", err)
	e.wantTopics("after a rebuild", kept, "before-rebuild", "own-0")
	e.wantTopics("after a rebuild", stu, "before-rebuild", "own-2")
	e.wantTopics("after a rebuild", pat, "before-rebuild", "own-3")
	_, err = e.p.TopicsOf(e.ctx, gone, false)
	e.wantKind("the topics of a series the rebuild dropped", err, fault.NotFound)
	if got := e.allTopicNames(tenant.TopicNameFilter{Level: tenant.TopicSeries}, 10); !slices.Equal(got,
		[]string{"series/before-rebuild=1", "series/own-0=1"}) {
		e.Errorf("after a rebuild the series' names are %v: the dropped series' topics are counted", got)
	}
}

// testRebuildRelinksTopics guards topics through a rebuild that gives a row
// a new integer id: a patient whose files now name it by another label is
// a new row of the shadow under the same stable id, and its topics follow
// it there (moved to the new id), not dropped as a row the new catalog
// lacks, nor left on the label it no longer has.
func testRebuildRelinksTopics(e *renv) {
	e.rebuildSetup()
	pat := label.Path{Patient: "pat-01"}
	ser := label.Path{Patient: "pat-01", Study: "stu-1", Series: "ser-" + uidOf(2, 100)}
	before, err := e.p.TopicsOf(e.ctx, pat, false)
	e.ok("TopicsOf", err)
	for i, p := range []label.Path{pat, ser} {
		_, err := e.changeTopics(p, []string{"follows-the-row", fmt.Sprintf("own-%d", i)}, nil, i)
		e.ok("ChangeTopics", err)
	}
	var shadow []liveSeries
	for _, s := range e.liveSeries() {
		if p := s.series.Path; p.Patient == "pat-01" {
			p.Patient = "pat-09"
			s = e.relabeled(s, p)
		}
		shadow = append(shadow, s)
	}
	// The shadow is written in order of manifest key, as a rebuild lists it.
	slices.SortFunc(shadow, func(a, b liveSeries) int { return strings.Compare(a.key, b.key) })
	e.createRebuild("rb-relink", tenant.RebuildReplace)
	w := e.claimRebuild(at(10))
	e.build(w, shadow, 1000)
	_, err = e.p.ActivateCatalog(e.ctx, w.Fence(), at(30))
	e.ok("ActivateCatalog", err)
	moved := label.Path{Patient: "pat-09"}
	e.wantTopics("after a rebuild that relabeled the patient", moved, "follows-the-row", "own-0")
	e.wantTopics("after a rebuild that relabeled the patient", label.Path{Patient: "pat-09", Study: "stu-1", Series: ser.Series},
		"follows-the-row", "own-1")
	if row, err := e.p.TopicsOf(e.ctx, moved, false); err != nil || row.IDs.Patient != before.IDs.Patient {
		e.Errorf("the relabeled patient reads %+v, %v; want its stable id %s", row.IDs, err, before.IDs.Patient)
	}
	_, err = e.p.TopicsOf(e.ctx, pat, false)
	e.wantKind("the topics of the label the patient no longer has", err, fault.NotFound)
	if got := e.allTopicNames(tenant.TopicNameFilter{Level: tenant.TopicPatient}, 10); !slices.Equal(got,
		[]string{"patient/follows-the-row=1", "patient/own-0=1"}) {
		e.Errorf("after a rebuild that relabeled the patient the patient names are %v", got)
	}
}
