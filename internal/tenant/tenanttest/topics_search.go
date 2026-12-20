// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The paths of setupTwo's three series, as searchAll answers them.
var (
	topicS1 = "pat-01/stu-1/ser-" + uidOf(2, 100)
	topicS2 = "pat-01/stu-1/ser-" + uidOf(2, 101)
	topicS3 = "pat-01/stu-2/ser-" + uidOf(2, 200)
)

// topicPath reads "patient/study/series" back into a path.
func topicPath(p string) label.Path {
	parts := strings.Split(p, "/")
	out := label.Path{Patient: parts[0]}
	if len(parts) > 1 {
		out.Study = parts[1]
	}
	if len(parts) > 2 {
		out.Series = parts[2]
	}
	return out
}

// topicSetup archives setupTwo with its search rows and gives it topics:
// the first series trial-x and needs-review, the third trial-x, study
// stu-1 cohort-a, and patient pat-01 trial-x; the second series and study
// stu-2 none.
func (e *cenv) topicSetup() {
	e.Helper()
	e.setSearchRows()
	e.setupTwo()
	for i, c := range []struct {
		path  string
		names []string
	}{
		{topicS1, []string{"trial-x", "needs-review"}},
		{topicS3, []string{"trial-x"}},
		{"pat-01/stu-1", []string{"cohort-a"}},
		{"pat-01", []string{"trial-x"}},
	} {
		_, err := e.changeTopics(topicPath(c.path), c.names, nil, 10+i)
		e.ok("ChangeTopics", err)
	}
}

// topicFound runs a search at the level and returns the rows it finds,
// sorted.
func (e *cenv) topicFound(level query.Level, cond string) []string {
	e.Helper()
	_, got := e.searchAll(tenant.SearchQuery{Level: level, Condition: e.searchCondition(cond), Now: T0}, 2)
	slices.Sort(got)
	return got
}

// topicFacet returns the facet of topic over the search at the level, as
// value=count in the order it is answered.
func (e *cenv) topicFacet(level query.Level, cond string) []string {
	e.Helper()
	f, err := query.ParseField("topic")
	e.ok("ParseField", err)
	q := tenant.SearchQuery{Level: level, Page: master.Page{Limit: 1}, Facet: &f, CountRows: 1000, Now: T0}
	if cond != "" {
		q.Condition = e.searchCondition(cond)
	}
	r, err := e.p.Search(e.ctx, q)
	e.ok("Search with a facet of topic", err)
	var out []string
	for _, c := range r.Facet {
		out = append(out, c.Value+"="+strconv.FormatInt(c.Count, 10))
	}
	return out
}

// testSearchByTopic guards the search of topics: a topic is matched at the
// level searched only (a series' topic is not its study's), exactly, with
// "=" ignoring case as the names are lowercase; "in", "prefix", "like" and
// "present" are served, and "absent" is refused as for any field of many
// values; "has" reaches the topics of the rows above and below; a facet of
// topic counts the rows holding each name at the level searched, the rows
// holding none under NoValue; and a name held only at another level finds
// nothing.
func testSearchByTopic(e *cenv) {
	e.topicSetup()
	for _, c := range []struct {
		level query.Level
		cond  string
		want  []string
	}{
		{query.LevelSeries, `topic == "trial-x"`, []string{topicS1, topicS3}},
		{query.LevelSeries, `topic = "Trial-X"`, []string{topicS1, topicS3}},
		{query.LevelSeries, `topic == "Trial-X"`, nil},
		{query.LevelSeries, `topic in ("needs-review", "never-held")`, []string{topicS1}},
		{query.LevelSeries, `topic prefix "trial"`, []string{topicS1, topicS3}},
		{query.LevelSeries, `topic like "need*"`, []string{topicS1}},
		{query.LevelSeries, `topic present`, []string{topicS1, topicS3}},
		{query.LevelSeries, `Modality in ("MR", "CT") and not topic == "trial-x"`, []string{topicS2}},
		{query.LevelSeries, `topic == "trial-x" and topic == "needs-review"`, []string{topicS1}},
		{query.LevelSeries, `has study (topic == "cohort-a")`, []string{topicS1, topicS2}},
		{query.LevelSeries, `has patient (topic == "trial-x")`, []string{topicS1, topicS2, topicS3}},
		{query.LevelSeries, `topic == "cohort-a"`, nil},
		{query.LevelStudy, `topic == "cohort-a"`, []string{"pat-01/stu-1"}},
		{query.LevelStudy, `topic == "trial-x"`, nil},
		{query.LevelStudy, `has series (topic == "needs-review")`, []string{"pat-01/stu-1"}},
		{query.LevelStudy, `study.label prefix "stu-" and not has series (topic present)`, nil},
		{query.LevelStudy, `study.label prefix "stu-" and every series (topic == "trial-x")`, []string{"pat-01/stu-2"}},
		{query.LevelPatient, `topic == "trial-x"`, []string{"pat-01"}},
		{query.LevelPatient, `topic == "needs-review"`, nil},
		{query.LevelPatient, `has series (topic == "needs-review") and has study (topic == "cohort-a")`, []string{"pat-01"}},
		{query.LevelInstance, `has series (topic == "needs-review")`, nil},
	} {
		if c.level == query.LevelInstance {
			r, err := e.p.Search(e.ctx, tenant.SearchQuery{Level: c.level, Condition: e.searchCondition(c.cond), Page: master.Page{Limit: 100}, Now: T0})
			e.ok("Search of instances by a series' topic", err)
			if len(r.Instances) == 0 || len(r.Topics) != 0 {
				e.Errorf("%s at %s finds %d instances with %d topic lists, want some instances and no topics", c.cond, c.level, len(r.Instances), len(r.Topics))
			}
			continue
		}
		if got := e.topicFound(c.level, c.cond); !slices.Equal(got, c.want) {
			e.Errorf("%s at %s finds %v, want %v", c.cond, c.level, got, c.want)
		}
	}
	_, err := e.p.Search(e.ctx, tenant.SearchQuery{Level: query.LevelSeries, Condition: e.searchCondition(`topic absent`), Page: master.Page{Limit: 1}, Now: T0})
	e.wantKind("a search of topic absent", err, fault.Invalid)

	if got, want := e.topicFacet(query.LevelSeries, ""), []string{"trial-x=2", "=1", "needs-review=1"}; !slices.Equal(got, want) {
		e.Errorf("the facet of topic over every series is %v, want %v", got, want)
	}
	if got, want := e.topicFacet(query.LevelStudy, ""), []string{"=1", "cohort-a=1"}; !slices.Equal(got, want) {
		e.Errorf("the facet of topic over every study is %v, want %v", got, want)
	}
	if got, want := e.topicFacet(query.LevelPatient, ""), []string{"trial-x=1"}; !slices.Equal(got, want) {
		e.Errorf("the facet of topic over every patient is %v, want %v", got, want)
	}
	if got, want := e.topicFacet(query.LevelSeries, `has study (topic == "cohort-a")`), []string{"=1", "needs-review=1", "trial-x=1"}; !slices.Equal(got, want) {
		e.Errorf("the facet of topic over the series of stu-1 is %v, want %v", got, want)
	}
}

// testSearchAnswersTopics guards the topics a search gives back beside its
// rows (what an export writes): one list for each row of the page, in its
// order, the row's own names in order of name and none for a row holding
// none, read on every page, at each level; asked as a field, a series'
// topics come back among its values too.
func testSearchAnswersTopics(e *cenv) {
	e.topicSetup()
	want := map[string][]string{
		topicS1: {"needs-review", "trial-x"}, topicS2: nil, topicS3: {"trial-x"},
		"pat-01/stu-1": {"cohort-a"}, "pat-01/stu-2": nil, "pat-01": {"trial-x"},
	}
	for _, level := range []query.Level{query.LevelSeries, query.LevelStudy, query.LevelPatient} {
		q := tenant.SearchQuery{Level: level, Page: master.Page{Limit: 2}, Now: T0, Fields: []string{"topic"}}
		seen := 0
		for range 10 {
			r, err := e.p.Search(e.ctx, q)
			e.ok("Search", err)
			rows := append(append(seriesPaths(r.Series), studyPaths(r.Studies)...), patientLabels(r.Patients)...)
			if len(r.Topics) != len(rows) {
				e.Fatalf("a page of %d %s rows holds %d topic lists", len(rows), level, len(r.Topics))
			}
			for i, row := range rows {
				seen++
				if !slices.Equal(r.Topics[i], want[row]) {
					e.Errorf("%s holds %v in the answer, want %v", row, r.Topics[i], want[row])
				}
				if got := r.Values[i]["topic"]; !slices.Equal(got, want[row]) {
					e.Errorf("%s holds %v as the field topic, want %v", row, got, want[row])
				}
			}
			if r.Next == "" {
				break
			}
			q.Page.Cursor = r.Next
		}
		if seen == 0 {
			e.Errorf("a search of every %s found none", level)
		}
	}
}

// runTopicsBatch steps the job until it ends, failing the test when it does
// not within steps.
func (e *cenv) runTopicsBatch(id string, steps int) tenant.TopicsBatchJob {
	e.Helper()
	for range steps {
		j, err := e.p.RunTopicsBatch(e.ctx, id, at(500))
		e.ok("RunTopicsBatch", err)
		if j.Job.State.Ended() {
			return j
		}
	}
	e.Fatalf("a change of topics by search did not end in %d steps", steps)
	return tenant.TopicsBatchJob{}
}

// testTopicsBatch guards a change of topics by search: its preview counts
// the rows and names the first, and makes no job; a job queued keeps its
// search, names and place, and refuses a second of its id; each step
// changes the rows found in order of id from its place, writing one
// topics_changed event a row changed and none for a row that already held
// the change or that is full; the job ends partial when a row could not
// take the names, counting rows changed, unchanged and full; a step of an
// ended job changes nothing; a retry is refused; and a change that removes
// names ends done.
func testTopicsBatch(e *cenv) {
	e.topicSetup()
	// The second series holds the most topics a row may: an add to it is
	// refused.
	var full []string
	for i := range tenant.MaxTopicsPerRow {
		full = append(full, fmt.Sprintf("f%02d", i))
	}
	_, err := e.changeTopics(topicPath(topicS2), full, nil, 30)
	e.ok("ChangeTopics to the bound", err)
	// The third series already holds the name.
	_, err = e.changeTopics(topicPath(topicS3), []string{"batch-a"}, nil, 31)
	e.ok("ChangeTopics", err)

	b := tenant.TopicsBatch{Level: tenant.TopicSeries, Condition: e.searchCondition(`Modality in ("MR", "CT")`), Add: []string{"batch-a"}, Now: at(40)}
	pv, err := e.p.PreviewTopicsBatch(e.ctx, b)
	e.ok("PreviewTopicsBatch", err)
	var first []string
	for _, p := range pv.First {
		first = append(first, p.Patient+"/"+p.Study+"/"+p.Series)
	}
	slices.Sort(first)
	if pv.Rows != 3 || !slices.Equal(first, []string{topicS1, topicS2, topicS3}) {
		e.Errorf("the preview counts %d rows, first %v", pv.Rows, first)
	}
	if _, err := e.p.TopicsBatchJob(e.ctx, "tb-1"); fault.KindOf(err) != fault.NotFound {
		e.Errorf("before a job is queued it reads %v, want NotFound: a preview makes no job", err)
	}
	_, err = e.p.PreviewTopicsBatch(e.ctx, tenant.TopicsBatch{Level: "instance", Add: []string{"x"}, Now: at(40)})
	e.wantKind("a preview of instances", err, fault.Invalid)

	from := e.now()
	a := e.audit()
	j, err := e.p.ChangeTopicsBySearch(e.ctx, tenant.TopicsBatchQueue{TopicsBatch: b, ID: "tb-1", By: topicBy}, a, nil)
	e.ok("ChangeTopicsBySearch", err)
	if j.Kind != tenant.JobTopicsBatch || j.State.Ended() || j.Counts.Series != 3 {
		e.Errorf("the job queued is %+v", j)
	}
	if !e.auditIDs()[a.ID] {
		e.Error("a change of topics by search wrote no audit entry")
	}
	_, err = e.p.ChangeTopicsBySearch(e.ctx, tenant.TopicsBatchQueue{TopicsBatch: b, ID: "tb-1", By: topicBy}, e.audit(), nil)
	e.wantKind("a second job of one id", err, fault.Conflict)
	bj, err := e.p.TopicsBatchJob(e.ctx, "tb-1")
	e.ok("TopicsBatchJob", err)
	if bj.Level != tenant.TopicSeries || bj.Condition != query.Print(b.Condition) || !slices.Equal(bj.Add, b.Add) || len(bj.Remove) != 0 ||
		bj.By != topicBy || bj.Masked || bj.After != 0 || bj.Until <= 0 {
		e.Errorf("the job's state reads %+v", bj)
	}

	end := e.runTopicsBatch("tb-1", 10)
	if end.Job.State != tenant.JobPartial || end.Job.Counts.InstancesSent != 1 || end.Job.Counts.InstancesWarned != 1 || end.Job.Counts.InstancesRefused != 1 ||
		end.After != end.Until {
		e.Errorf("the job ended %s with %+v at %d of %d, want partial: one changed, one unchanged, one full", end.Job.State, end.Job.Counts,
			end.After, end.Until)
	}
	e.wantTopics("after the change by search", topicPath(topicS1), "batch-a", "needs-review", "trial-x")
	e.wantTopics("after the change by search", topicPath(topicS3), "batch-a", "trial-x")
	if names, _ := e.topicNames(topicPath(topicS2), false); slices.Contains(names, "batch-a") {
		e.Error("the full series took the name")
	}
	ev := e.topicEvents(from)
	if len(ev) != 1 || ev[0].SeriesLabel != topicPath(topicS1).Series || !slices.Equal(ev[0].Added, []string{"batch-a"}) {
		e.Errorf("the change by search wrote %+v, want one event for the series changed", ev)
	}
	again, err := e.p.RunTopicsBatch(e.ctx, "tb-1", at(600))
	e.ok("RunTopicsBatch of an ended job", err)
	if again.Job.State != end.Job.State || again.Job.Counts != end.Job.Counts || len(e.topicEvents(from)) != 1 {
		e.Errorf("a step of an ended job changed it: %+v", again.Job)
	}
	_, _, err = e.p.RetryJob(e.ctx, "tb-1", "tb-1-again", at(610), e.audit(), nil)
	e.wantKind("a retry of a change by search", err, fault.Precondition)

	// A remove, by a study's topic, from the series below it.
	rm := tenant.TopicsBatch{Level: tenant.TopicSeries, Condition: e.searchCondition(`has study (topic == "cohort-a")`), Remove: []string{"trial-x"}, Now: at(700)}
	_, err = e.p.ChangeTopicsBySearch(e.ctx, tenant.TopicsBatchQueue{TopicsBatch: rm, ID: "tb-2", By: tenant.TopicLocalOwner}, e.audit(), nil)
	e.ok("ChangeTopicsBySearch of a remove", err)
	end = e.runTopicsBatch("tb-2", 10)
	if end.Job.State != tenant.JobDone || end.Job.Counts.InstancesSent != 1 || end.Job.Counts.InstancesWarned != 1 {
		e.Errorf("the remove ended %s with %+v, want done: one changed, one that held none", end.Job.State, end.Job.Counts)
	}
	e.wantTopics("after the remove by search", topicPath(topicS1), "batch-a", "needs-review")
	e.wantTopics("after the remove by search", topicPath(topicS3), "batch-a", "trial-x")

	// A job canceled before its first step changes nothing.
	cb := tenant.TopicsBatch{Level: tenant.TopicStudy, Condition: e.searchCondition(`study.label prefix "stu-"`), Add: []string{"never-added"}, Now: at(800)}
	_, err = e.p.ChangeTopicsBySearch(e.ctx, tenant.TopicsBatchQueue{TopicsBatch: cb, ID: "tb-3", By: topicBy}, e.audit(), nil)
	e.ok("ChangeTopicsBySearch to cancel", err)
	_, err = e.p.CancelJob(e.ctx, "tb-3", at(810), e.audit(), nil)
	e.ok("CancelJob", err)
	end = e.runTopicsBatch("tb-3", 1)
	if end.Job.State != tenant.JobCanceled || end.Job.Counts.InstancesSent != 0 {
		e.Errorf("a canceled change ran: %s %+v", end.Job.State, end.Job.Counts)
	}
	e.wantTopics("after a canceled change by search", topicPath("pat-01/stu-2"))
}

// testTopicsBatchMasked guards a masked caller's change by search: its
// preview and its job count only the rows it may see, and the rows
// archived as received are left as they were; the same change unmasked
// reaches them.
func testTopicsBatchMasked(e *cenv) {
	e.createReceiver("recv-a", "store", 11112)
	v, _ := e.create(newVersion("research", "one"), 1)
	e.archiveStudy(studySpec{receiver: "recv-a", patient: "pat-d", study: "stu-d", studyUID: 1, at: 10, profile: v.Ref(),
		seriesList: []seriesSpec{{label: "ser-d", modality: "MR", instances: 1}}})
	e.archiveStudy(studySpec{receiver: "recv-a", patient: "pat-r", study: "stu-r", studyUID: 2, at: 20,
		seriesList: []seriesSpec{{label: "ser-r", modality: "MR", instances: 1}}})
	seen := label.Path{Patient: "pat-d", Study: "stu-d", Series: "ser-d"}
	received := label.Path{Patient: "pat-r", Study: "stu-r", Series: "ser-r"}
	b := tenant.TopicsBatch{Level: tenant.TopicSeries, Condition: e.searchCondition(`has study (study.label prefix "stu-")`), Add: []string{"masked-batch"},
		Masked: true, Now: at(30)}
	pv, err := e.p.PreviewTopicsBatch(e.ctx, b)
	e.ok("PreviewTopicsBatch masked", err)
	if pv.Rows != 1 || len(pv.First) != 1 || pv.First[0] != seen {
		e.Errorf("a masked preview counts %d rows, first %v, want ser-d alone", pv.Rows, pv.First)
	}
	_, err = e.p.ChangeTopicsBySearch(e.ctx, tenant.TopicsBatchQueue{TopicsBatch: b, ID: "tb-m", By: topicBy}, e.audit(), nil)
	e.ok("ChangeTopicsBySearch masked", err)
	end := e.runTopicsBatch("tb-m", 10)
	if end.Job.State != tenant.JobDone || end.Job.Counts.InstancesSent != 1 || !end.Masked {
		e.Errorf("a masked change ended %s with %+v", end.Job.State, end.Job.Counts)
	}
	e.wantTopics("a masked change by search", seen, "masked-batch")
	e.wantTopics("a masked change by search", received)

	b.Masked, b.Add = false, []string{"open-batch"}
	_, err = e.p.ChangeTopicsBySearch(e.ctx, tenant.TopicsBatchQueue{TopicsBatch: b, ID: "tb-o", By: topicBy}, e.audit(), nil)
	e.ok("ChangeTopicsBySearch unmasked", err)
	if end := e.runTopicsBatch("tb-o", 10); end.Job.Counts.InstancesSent != 2 {
		e.Errorf("an unmasked change changed %d rows, want 2", end.Job.Counts.InstancesSent)
	}
	e.wantTopics("an unmasked change by search", received, "open-batch")
}

// testTopicsBatchSearchMoves guards a change of topics by search whose
// search finds other rows than it did when the job was queued: a second
// job is refused while one has not ended; a row that matches only since
// is reached and counted, the totals growing with it, and the job ends
// done instead of failing every step; and a job whose search names an
// extra attribute removed since ends failed with the reason at its next
// step instead of failing every step for ever.
func testTopicsBatchSearchMoves(e *cenv) {
	_, _, err := e.p.AddSearchExtra(e.ctx, tenant.SearchExtraAdd{JobID: "xa-1", Attribute: "ContrastBolusAgent", Now: at(5)}, e.audit(), nil)
	e.ok("AddSearchExtra on an empty tenant", err)
	e.topicSetup()

	b := tenant.TopicsBatch{Level: tenant.TopicSeries, Condition: e.searchCondition(`topic == "trial-x"`), Add: []string{"grown"}, Now: at(40)}
	j, err := e.p.ChangeTopicsBySearch(e.ctx, tenant.TopicsBatchQueue{TopicsBatch: b, ID: "tb-g", By: topicBy}, e.audit(), nil)
	e.ok("ChangeTopicsBySearch", err)
	if j.Counts.Series != 2 {
		e.Errorf("the job was queued over %d rows, want the 2 series holding trial-x", j.Counts.Series)
	}
	_, err = e.p.ChangeTopicsBySearch(e.ctx, tenant.TopicsBatchQueue{TopicsBatch: b, ID: "tb-g2", By: topicBy}, e.audit(), nil)
	e.wantKind("a second change by search while one has not ended", err, fault.Precondition)

	// The second series, between the two the job matched, takes the topic.
	_, err = e.changeTopics(topicPath(topicS2), []string{"trial-x"}, nil, 45)
	e.ok("ChangeTopics", err)
	end := e.runTopicsBatch("tb-g", 10)
	if end.Job.State != tenant.JobDone || end.Job.Counts.InstancesSent != 3 || end.Job.Counts.Series != 3 || end.Job.Counts.SeriesDone != 3 {
		e.Errorf("the job ended %s with %+v, want done over the 3 series it reached", end.Job.State, end.Job.Counts)
	}
	e.wantTopics("a row that matched only since", topicPath(topicS2), "grown", "trial-x")

	rm := tenant.TopicsBatch{Level: tenant.TopicSeries, Condition: e.searchCondition(`topic == "trial-x" or ContrastBolusAgent == "x"`),
		Remove: []string{"grown"}, Now: at(50)}
	_, err = e.p.ChangeTopicsBySearch(e.ctx, tenant.TopicsBatchQueue{TopicsBatch: rm, ID: "tb-x", By: topicBy}, e.audit(), nil)
	e.ok("ChangeTopicsBySearch naming an extra attribute", err)
	_, err = e.p.RemoveSearchExtra(e.ctx, tenant.SearchExtraRemove{JobID: "xr-1", Attribute: "ContrastBolusAgent", Now: at(55)}, e.audit(), nil)
	e.ok("RemoveSearchExtra", err)
	failed, err := e.p.RunTopicsBatch(e.ctx, "tb-x", at(60))
	e.ok("RunTopicsBatch after the attribute was removed", err)
	if failed.Job.State != tenant.JobFailed || !strings.Contains(failed.Job.Reason, "ContrastBolusAgent") || failed.Job.Counts.InstancesSent != 0 {
		e.Errorf("the job whose attribute was removed is %s (%q) with %+v, want failed naming it", failed.Job.State, failed.Job.Reason, failed.Job.Counts)
	}
	e.wantTopics("a job that failed", topicPath(topicS2), "grown", "trial-x")
}
