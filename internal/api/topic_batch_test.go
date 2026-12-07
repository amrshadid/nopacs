// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// ghostJob is an id of the form the server makes that no tenant's job has.
const ghostJob = "nosuchjob0000"

// topicsBySearchReq returns a call that changes the topics of every row of
// level the query finds in lab1.
func topicsBySearchReq(level v1.TopicLevel, query string, add, remove []string, validateOnly bool) func(clients) outcome {
	return func(c clients) outcome {
		return call(c.topics.ChangeTopicsBySearch, &v1.ChangeTopicsBySearchRequest{Tenant: "lab1", Level: level, Query: query,
			Add: add, Remove: remove, ValidateOnly: validateOnly})
	}
}

// runTopicsBatch takes lab1's change of topics by search id to its end, as
// the server's runner does, and returns the job as it ended.
func runTopicsBatch(t *testing.T, d *catalogData, id string) tenant.TopicsBatchJob {
	t.Helper()
	tb, ok := d.a.p.(tenant.TopicBatches)
	if !ok {
		t.Fatal("lab1's store keeps no changes of topics by search")
	}
	for range 100 {
		j, err := tb.RunTopicsBatch(context.Background(), id, d.f.now())
		if err != nil {
			t.Fatalf("a step of the job %s: %v", id, err)
		}
		if j.Job.State.Ended() {
			return j
		}
	}
	t.Fatalf("the job %s did not end in 100 steps", id)
	return tenant.TopicsBatchJob{}
}

// jobIDs returns the ids of the jobs of lab1 ListJobs answers the caller.
func jobIDs(t *testing.T, f *placeFixture, as caller) []string {
	t.Helper()
	var out []string
	for _, j := range mustCall[*v1.ListJobsResponse](t, "ListJobs", call(f.as(as).jobs.ListJobs, &v1.ListJobsRequest{Tenant: "lab1", PageSize: 100})).GetJobs() {
		out = append(out, j.GetId())
	}
	return out
}

// testChangeTopicsBySearch guards ChangeTopicsBySearch: the refusals of
// every tenant's method; a reader is refused; each request the contract
// calls invalid is refused, recorded in the tenant's log with what its
// entry may keep (never a name that cannot be a topic); a preview answers
// the rows the search finds and the first of them, makes no job and is
// recorded with the level, the fields compared, the names and no job; a
// change makes a queued job of kind topics_batch, answered with its level,
// search and names and recorded with its id; a second while it runs is a
// precondition failure whose entry names no job; and once the job ended,
// a search answers each row it found with the topic, and no other row.
func testChangeTopicsBySearch(t *testing.T) {
	d := newCatalogData(t)
	d.refusals(t, "ChangeTopicsBySearch", func(c clients, tenant string) outcome {
		return call(c.topics.ChangeTopicsBySearch, &v1.ChangeTopicsBySearchRequest{Tenant: tenant, Level: v1.TopicLevel_TOPIC_LEVEL_SERIES, Add: []string{"x"}})
	})
	writer, _ := d.f.key(d.f.onTenant("lab1", master.RoleWriter))
	series := v1.TopicLevel_TOPIC_LEVEL_SERIES
	const mr = `Modality = "MR"`
	var want []string
	for _, s := range d.seriesList {
		if s.GetModality() == "MR" {
			want = append(want, s.GetLabel())
		}
	}
	if len(want) == 0 || len(want) == len(d.seriesList) {
		t.Fatalf("%d of %d series are MR: the search would tell nothing", len(want), len(d.seriesList))
	}
	bad := func(name string, do func(clients) outcome, msg string, details map[string]string) tcase {
		return tcase{name: name, as: writer, call: do, code: connect.CodeInvalidArgument, msg: msg,
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeFailed, details: details}}
	}
	var jobID string
	d.f.run(t, []tcase{
		{name: "a reader", as: d.f.lab1Reader, call: topicsBySearchReq(series, mr, []string{"cohort-a"}, nil, true), code: connect.CodePermissionDenied},
		bad("no level", topicsBySearchReq(v1.TopicLevel_TOPIC_LEVEL_UNSPECIFIED, "", []string{"a"}, nil, true), "level", nil),
		bad("a level the contract does not define", topicsBySearchReq(77, "", []string{"a"}, nil, true), "level",
			map[string]string{"level": "invalid"}),
		bad("a query that does not parse", topicsBySearchReq(series, `Modality = `, []string{"a"}, nil, true), "query",
			map[string]string{"query": "invalid"}),
		bad("a field the search does not hold", topicsBySearchReq(series, `NoSuchField = "x"`, []string{"a"}, nil, true), "", nil),
		bad("no name", topicsBySearchReq(series, mr, nil, nil, true), "add", nil),
		bad("a name that cannot be a topic", topicsBySearchReq(series, mr, []string{"Real^Name"}, nil, true), "",
			map[string]string{"add": "invalid", "count": "1"}),
		bad("a name added and removed", topicsBySearchReq(series, mr, []string{"a"}, []string{"a"}, true), "", nil),
		{name: "a preview", as: writer, call: topicsBySearchReq(series, mr, []string{"cohort-a"}, nil, true),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone,
				details: map[string]string{"level": "series", "fields": "Modality", "add": "cohort-a", "count": "1"}},
			check: func(t *testing.T, o outcome) {
				r := o.res.(*v1.ChangeTopicsBySearchResponse)
				var got []string
				for _, f := range r.GetFirst() {
					got = append(got, f.GetSeriesLabel())
				}
				slices.Sort(got)
				if r.GetRows() != int64(len(want)) || !slices.Equal(got, want) || r.GetJob() != nil {
					t.Errorf("the preview answers %v, want %d rows %v and no job", r, len(want), want)
				}
			}},
		{name: "a change", as: writer, call: topicsBySearchReq(series, mr, []string{"cohort-a"}, nil, false),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone,
				details: map[string]string{"level": "series", "fields": "Modality", "add": "cohort-a", "count": "1", "job": "*"}},
			check: func(t *testing.T, o outcome) {
				r := o.res.(*v1.ChangeTopicsBySearchResponse)
				j := r.GetJob()
				tb := j.GetTopicsBatch()
				if j.GetState() != v1.JobState_JOB_STATE_QUEUED || tb == nil || tb.GetLevel() != "series" || !strings.Contains(tb.GetQuery(), "MR") ||
					!slices.Equal(tb.GetAdd(), []string{"cohort-a"}) || len(tb.GetRemove()) != 0 || tb.GetMasked() || r.GetRows() != int64(len(want)) {
					t.Errorf("the change answers %v, want a queued topics_batch job of the MR series", r)
				}
				jobID = j.GetId()
			}},
		{name: "another while it runs", as: writer, call: topicsBySearchReq(v1.TopicLevel_TOPIC_LEVEL_PATIENT, "", []string{"cohort-b"}, nil, false),
			code: connect.CodeFailedPrecondition, audit: &wantAudit{log: "lab1", outcome: master.OutcomeFailed}},
	})
	// A preview makes no job, and the entry of a change that failed names
	// none; no entry keeps a name that cannot be a topic.
	jobs := 0
	for _, e := range d.f.tenantLog("lab1") {
		if !strings.HasSuffix(e.Method, "/ChangeTopicsBySearch") {
			continue
		}
		if j, ok := e.Details["job"]; ok {
			jobs++
			if e.Outcome != master.OutcomeDone || j != jobID {
				t.Errorf("an entry %s names the job %s", e.Outcome, j)
			}
		}
		for k, v := range e.Details {
			if strings.Contains(v, "Real^Name") {
				t.Errorf("an entry keeps the name as typed: %s=%q", k, v)
			}
		}
	}
	if jobs != 1 {
		t.Errorf("%d entries name a job, want the one of the change", jobs)
	}
	if ids := jobIDs(t, d.f, d.f.lab1Reader); len(ids) != 1 || ids[0] != jobID {
		t.Errorf("lab1 holds the jobs %v, want only %s: a preview makes none", ids, jobID)
	}
	if j := runTopicsBatch(t, d, jobID); j.Job.State != tenant.JobDone || j.Job.Counts.InstancesSent != int64(len(want)) {
		t.Errorf("the job ended %s having changed %d rows, want done with %d", j.Job.State, j.Job.Counts.InstancesSent, len(want))
	}
	got := mustCall[*v1.GetJobResponse](t, "GetJob", call(d.f.as(d.f.lab1Reader).jobs.GetJob, &v1.GetJobRequest{Tenant: "lab1", Id: jobID})).GetJob()
	if got.GetState() != v1.JobState_JOB_STATE_DONE || got.GetTopicsBatch().GetLevel() != "series" {
		t.Errorf("GetJob answers %v, want the topics_batch job done", got)
	}
	found := mustCall[*v1.SearchResponse](t, "Search", call(d.f.as(d.f.lab1Reader).search.Search,
		&v1.SearchRequest{Tenant: "lab1", Level: v1.SearchLevel_SEARCH_LEVEL_SERIES, PageSize: 100}))
	for _, s := range found.GetSeries() {
		wantTopics := []string(nil)
		if s.GetModality() == "MR" {
			wantTopics = []string{"cohort-a"}
		}
		if !slices.Equal(s.GetTopics(), wantTopics) {
			t.Errorf("a search answers the %s series %s with the topics %v, want %v", s.GetModality(), s.GetLabel(), s.GetTopics(), wantTopics)
		}
	}
	if len(found.GetSeries()) != len(d.seriesList) {
		t.Errorf("a search of every series finds %d, want %d", len(found.GetSeries()), len(d.seriesList))
	}
}

// TestSearchAnswersTopics guards the topics a search answers on each row: a
// patient's and a study's own topics, in order of name, on the row that
// holds them and on no other, at both levels.
func TestSearchAnswersTopics(t *testing.T) {
	t.Parallel()
	d := newCatalogData(t)
	writer, _ := d.f.key(d.f.onTenant("lab1", master.RoleWriter))
	p, st := d.patients[0], d.studies[0]
	mustCall[*v1.AddTopicsResponse](t, "AddTopics", addTopicsReq(&v1.TopicTarget{PatientLabel: p.GetLabel()}, "trial-x", "needs-review")(d.f.as(writer)))
	mustCall[*v1.AddTopicsResponse](t, "AddTopics", addTopicsReq(&v1.TopicTarget{PatientLabel: st.GetPatientLabel(), StudyLabel: st.GetLabel()}, "qc.pass")(d.f.as(writer)))
	search := func(level v1.SearchLevel) *v1.SearchResponse {
		return mustCall[*v1.SearchResponse](t, "Search", call(d.f.as(d.f.lab1Reader).search.Search, &v1.SearchRequest{Tenant: "lab1", Level: level, PageSize: 100}))
	}
	for _, r := range search(v1.SearchLevel_SEARCH_LEVEL_PATIENT).GetPatients() {
		want := []string(nil)
		if r.GetId() == p.GetId() {
			want = []string{"needs-review", "trial-x"}
		}
		if !slices.Equal(r.GetTopics(), want) {
			t.Errorf("the patient %s is answered the topics %v, want %v", r.GetLabel(), r.GetTopics(), want)
		}
	}
	for _, r := range search(v1.SearchLevel_SEARCH_LEVEL_STUDY).GetStudies() {
		want := []string(nil)
		if r.GetId() == st.GetId() {
			want = []string{"qc.pass"}
		}
		if !slices.Equal(r.GetTopics(), want) {
			t.Errorf("the study %s is answered the topics %v, want %v", r.GetLabel(), r.GetTopics(), want)
		}
	}
}

// TestTopicsBatchJobMaskedKey guards the jobs of a change of topics by
// search for a masked key: a job an unmasked key made does not exist for
// it, answered by GetJob, CancelJob, PauseJob, RetryJob, ListJobFailures
// and GetJobReport word for word as an id the tenant does not have, and
// left out of ListJobs, and its refused cancel changes nothing; once that
// job ended, the masked key's own change is answered to it, masked, and
// listed; an unmasked reader reads both.
func TestTopicsBatchJobMaskedKey(t *testing.T) {
	t.Parallel()
	d := newCatalogData(t)
	writer, _ := d.f.key(d.f.onTenant("lab1", master.RoleWriter))
	masked, _ := d.f.maskedKey(d.f.onTenant("lab1", master.RoleOperator))
	series := v1.TopicLevel_TOPIC_LEVEL_SERIES
	authored := mustCall[*v1.ChangeTopicsBySearchResponse](t, "ChangeTopicsBySearch by a writer",
		topicsBySearchReq(series, "", []string{"cohort-a"}, nil, false)(d.f.as(writer))).GetJob().GetId()
	asMasked := d.f.as(masked)
	calls := map[string]func(id string) outcome{
		"GetJob": func(id string) outcome {
			return call(asMasked.jobs.GetJob, &v1.GetJobRequest{Tenant: "lab1", Id: id})
		},
		"CancelJob": func(id string) outcome {
			return call(asMasked.jobs.CancelJob, &v1.CancelJobRequest{Tenant: "lab1", Id: id})
		},
		"PauseJob": func(id string) outcome {
			return call(asMasked.jobs.PauseJob, &v1.PauseJobRequest{Tenant: "lab1", Id: id})
		},
		"RetryJob": func(id string) outcome {
			return call(asMasked.jobs.RetryJob, &v1.RetryJobRequest{Tenant: "lab1", Id: id})
		},
		"ListJobFailures": func(id string) outcome {
			return call(asMasked.jobs.ListJobFailures, &v1.ListJobFailuresRequest{Tenant: "lab1", Id: id})
		},
		"GetJobReport": func(id string) outcome {
			return call(asMasked.jobs.GetJobReport, &v1.GetJobReportRequest{Tenant: "lab1", Id: id})
		},
	}
	for name, do := range calls {
		ghost, hidden := do(ghostJob), do(authored)
		if ghost.code() != connect.CodeNotFound || hidden.code() != ghost.code() || hidden.message() != ghost.message() {
			t.Errorf("%s by a masked key of a job an unmasked key made: %v %q; of no job: %v %q; want the same not found",
				name, hidden.code(), hidden.message(), ghost.code(), ghost.message())
		}
	}
	if ids := jobIDs(t, d.f, masked); slices.Contains(ids, authored) {
		t.Errorf("ListJobs answers a masked key %v, the job an unmasked key made among them", ids)
	}
	if j := mustCall[*v1.GetJobResponse](t, "GetJob by a reader", call(d.f.as(d.f.lab1Reader).jobs.GetJob,
		&v1.GetJobRequest{Tenant: "lab1", Id: authored})).GetJob(); j.GetState() != v1.JobState_JOB_STATE_QUEUED || j.GetTopicsBatch().GetMasked() {
		t.Errorf("after the masked key's refused cancel, the job is %v, want it queued and not masked", j)
	}
	runTopicsBatch(t, d, authored)
	own := mustCall[*v1.ChangeTopicsBySearchResponse](t, "ChangeTopicsBySearch by a masked key",
		topicsBySearchReq(series, "", []string{"cohort-m"}, nil, false)(asMasked)).GetJob()
	if !own.GetTopicsBatch().GetMasked() {
		t.Errorf("a masked key's change answers %v, want it masked", own)
	}
	if j := mustCall[*v1.GetJobResponse](t, "GetJob of its own", calls["GetJob"](own.GetId())).GetJob(); j.GetId() != own.GetId() ||
		!j.GetTopicsBatch().GetMasked() || !slices.Equal(j.GetTopicsBatch().GetAdd(), []string{"cohort-m"}) {
		t.Errorf("a masked key reads its own change as %v", j)
	}
	if ids := jobIDs(t, d.f, masked); !slices.Contains(ids, own.GetId()) || slices.Contains(ids, authored) {
		t.Errorf("ListJobs answers a masked key %v, want %s and not %s", ids, own.GetId(), authored)
	}
	if ids := jobIDs(t, d.f, d.f.lab1Reader); !slices.Contains(ids, own.GetId()) || !slices.Contains(ids, authored) {
		t.Errorf("ListJobs answers a reader %v, want both changes", ids)
	}
}

// TestListJobsMaskedKeyPagesAreFull guards the job list of a masked key: a
// change of topics by search an unmasked key made, newer than the masked
// key's own, is left out by the store, so a page of one job is the visible
// job and never an empty page that carries a next-page token.
func TestListJobsMaskedKeyPagesAreFull(t *testing.T) {
	t.Parallel()
	d := newCatalogData(t)
	writer, _ := d.f.key(d.f.onTenant("lab1", master.RoleWriter))
	masked, _ := d.f.maskedKey(d.f.onTenant("lab1", master.RoleOperator))
	series := v1.TopicLevel_TOPIC_LEVEL_SERIES
	own := mustCall[*v1.ChangeTopicsBySearchResponse](t, "ChangeTopicsBySearch by a masked key",
		topicsBySearchReq(series, "", []string{"cohort-m"}, nil, false)(d.f.as(masked))).GetJob().GetId()
	runTopicsBatch(t, d, own)
	newer := mustCall[*v1.ChangeTopicsBySearchResponse](t, "ChangeTopicsBySearch by a writer",
		topicsBySearchReq(series, "", []string{"cohort-a"}, nil, false)(d.f.as(writer))).GetJob().GetId()
	page := mustCall[*v1.ListJobsResponse](t, "ListJobs of one", call(d.f.as(masked).jobs.ListJobs,
		&v1.ListJobsRequest{Tenant: "lab1", PageSize: 1}))
	if len(page.GetJobs()) != 1 || page.GetJobs()[0].GetId() != own || page.GetNextPageToken() != "" {
		t.Errorf("a masked key's page of one is %v with token %q, want job %s alone and no token (hidden: %s)",
			page.GetJobs(), page.GetNextPageToken(), own, newer)
	}
}
