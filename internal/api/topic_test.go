// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/master"
)

// seriesTarget names a series by its labels, as a topic's target.
func seriesTarget(s *v1.Series) *v1.TopicTarget {
	return &v1.TopicTarget{PatientLabel: s.GetPatientLabel(), StudyLabel: s.GetStudyLabel(), SeriesLabel: s.GetLabel()}
}

// addTopicsReq returns a call that adds the topics to the target.
func addTopicsReq(target *v1.TopicTarget, topics ...string) func(clients) outcome {
	return func(c clients) outcome {
		return call(c.topics.AddTopics, &v1.AddTopicsRequest{Tenant: "lab1", Target: target, Topics: topics})
	}
}

// removeTopicsReq returns a call that removes the topics from the target.
func removeTopicsReq(target *v1.TopicTarget, topics ...string) func(clients) outcome {
	return func(c clients) outcome {
		return call(c.topics.RemoveTopics, &v1.RemoveTopicsRequest{Tenant: "lab1", Target: target, Topics: topics})
	}
}

// getTopicsReq returns a call that reads the target's topics.
func getTopicsReq(target *v1.TopicTarget) func(clients) outcome {
	return func(c clients) outcome {
		return call(c.topics.GetTopics, &v1.GetTopicsRequest{Tenant: "lab1", Target: target})
	}
}

// listTopicNamesReq returns a call that lists the topic names of a level.
func listTopicNamesReq(level v1.TopicLevel) func(clients) outcome {
	return func(c clients) outcome {
		return call(c.topics.ListTopicNames, &v1.ListTopicNamesRequest{Tenant: "lab1", Level: level, PageSize: 100})
	}
}

// topicNamesOf returns the names of a row's topics, in the order answered.
func topicNamesOf(r *v1.RowTopics) []string {
	var out []string
	for _, e := range r.GetTopics() {
		out = append(out, e.GetTopic())
	}
	return out
}

// testAddTopics guards what AddTopics refuses and records: the refusals of
// every tenant's method; reader is refused and writer may; the entry names
// the row's labels and holds the names asked; a name that cannot be a topic
// is invalid and recorded as "invalid", never as typed; no names, a name
// twice and a target that names no row are invalid; a row the catalog does
// not hold is not found; a name held already is not added again; and the
// key that added a topic is answered with it.
func testAddTopics(t *testing.T) {
	d := newCatalogData(t)
	d.refusals(t, "AddTopics", func(c clients, tenant string) outcome {
		return call(c.topics.AddTopics, &v1.AddTopicsRequest{Tenant: tenant, Target: &v1.TopicTarget{PatientLabel: "P1"}, Topics: []string{"x"}})
	})
	writer, writerID := d.f.key(d.f.onTenant("lab1", master.RoleWriter))
	s := d.seriesList[0]
	target := seriesTarget(s)
	object := s.GetPatientLabel() + "/" + s.GetStudyLabel() + "/" + s.GetLabel()
	failed := func(name string, do func(clients) outcome, code connect.Code, msg string) tcase {
		return tcase{name: name, as: writer, call: do, code: code, msg: msg, audit: &wantAudit{log: "lab1", outcome: master.OutcomeFailed}}
	}
	d.f.run(t, []tcase{
		{name: "a reader", as: d.f.lab1Reader, call: addTopicsReq(target, "cohort-a"), code: connect.CodePermissionDenied},
		{name: "added", as: writer, call: addTopicsReq(target, "qc.pass", "cohort-a"),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: object, details: map[string]string{"topics": "qc.pass,cohort-a"}},
			check: func(t *testing.T, o outcome) {
				r := o.res.(*v1.AddTopicsResponse)
				if !slices.Equal(r.GetAdded(), []string{"cohort-a", "qc.pass"}) || !slices.Equal(topicNamesOf(r.GetRow()), []string{"cohort-a", "qc.pass"}) ||
					r.GetRow().GetLevel() != v1.TopicLevel_TOPIC_LEVEL_SERIES || r.GetRow().GetSeriesId() != s.GetId() {
					t.Errorf("the add answers %v", r)
				}
				for _, e := range r.GetRow().GetTopics() {
					if e.GetAddedByKeyId() != writerID || e.GetAdded() == nil {
						t.Errorf("the topic %v is answered without its key %s", e, writerID)
					}
				}
			}},
		{name: "held already", as: writer, call: addTopicsReq(target, "cohort-a"), check: func(t *testing.T, o outcome) {
			if r := o.res.(*v1.AddTopicsResponse); len(r.GetAdded()) != 0 || len(r.GetRow().GetTopics()) != 2 {
				t.Errorf("an add of a name held already answers %v", r)
			}
		}},
		{name: "a name that cannot be a topic", as: writer, call: addTopicsReq(target, "Real^Name"), code: connect.CodeInvalidArgument, msg: "topics",
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeFailed, details: map[string]string{"topics": "invalid"}}},
		failed("no names", addTopicsReq(target), connect.CodeInvalidArgument, "topics"),
		failed("a name twice", addTopicsReq(target, "a", "a"), connect.CodeInvalidArgument, "topics"),
		failed("no target", addTopicsReq(nil, "a"), connect.CodeInvalidArgument, "target"),
		failed("a series without its study", addTopicsReq(&v1.TopicTarget{PatientLabel: s.GetPatientLabel(), SeriesLabel: s.GetLabel()}, "a"),
			connect.CodeInvalidArgument, "target"),
		failed("no such row", addTopicsReq(&v1.TopicTarget{PatientLabel: "pat-nosuchsubject"}, "a"), connect.CodeNotFound, ""),
	})
	// What an entry keeps of a name that cannot be one is never the name.
	o := addTopicsReq(target, "Real^Name")(d.f.as(writer))
	if strings.Contains(o.message(), "Real^Name") {
		t.Errorf("the refusal repeats the name: %q", o.message())
	}
}

// testRemoveTopics guards RemoveTopics: the refusals of every tenant's
// method; reader is refused; a name the row does not hold is left out of
// what is answered removed; the entry names the row and the names asked.
func testRemoveTopics(t *testing.T) {
	d := newCatalogData(t)
	d.refusals(t, "RemoveTopics", func(c clients, tenant string) outcome {
		return call(c.topics.RemoveTopics, &v1.RemoveTopicsRequest{Tenant: tenant, Target: &v1.TopicTarget{PatientLabel: "P1"}, Topics: []string{"x"}})
	})
	writer, _ := d.f.key(d.f.onTenant("lab1", master.RoleWriter))
	p := d.patients[0]
	target := &v1.TopicTarget{PatientLabel: p.GetLabel()}
	mustCall[*v1.AddTopicsResponse](t, "AddTopics", addTopicsReq(target, "cohort-a", "cohort-b")(d.f.as(writer)))
	d.f.run(t, []tcase{
		{name: "a reader", as: d.f.lab1Reader, call: removeTopicsReq(target, "cohort-a"), code: connect.CodePermissionDenied},
		{name: "removed", as: writer, call: removeTopicsReq(target, "cohort-a", "never-held"),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: p.GetLabel(), details: map[string]string{"topics": "cohort-a,never-held"}},
			check: func(t *testing.T, o outcome) {
				r := o.res.(*v1.RemoveTopicsResponse)
				if !slices.Equal(r.GetRemoved(), []string{"cohort-a"}) || !slices.Equal(topicNamesOf(r.GetRow()), []string{"cohort-b"}) ||
					r.GetRow().GetLevel() != v1.TopicLevel_TOPIC_LEVEL_PATIENT {
					t.Errorf("the removal answers %v", r)
				}
			}},
	})
}

// testGetTopics guards GetTopics: the refusals of every tenant's method; a
// reader reads a study's topics, the entry naming the study; a row the
// catalog does not hold is not found.
func testGetTopics(t *testing.T) {
	d := newCatalogData(t)
	d.refusals(t, "GetTopics", func(c clients, tenant string) outcome {
		return call(c.topics.GetTopics, &v1.GetTopicsRequest{Tenant: tenant, Target: &v1.TopicTarget{PatientLabel: "P1"}})
	})
	writer, _ := d.f.key(d.f.onTenant("lab1", master.RoleWriter))
	st := d.studies[0]
	target := &v1.TopicTarget{PatientLabel: st.GetPatientLabel(), StudyLabel: st.GetLabel()}
	mustCall[*v1.AddTopicsResponse](t, "AddTopics", addTopicsReq(target, "trial-7")(d.f.as(writer)))
	d.f.run(t, []tcase{
		{name: "read", as: d.f.lab1Reader, call: getTopicsReq(target),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: st.GetPatientLabel() + "/" + st.GetLabel()},
			check: func(t *testing.T, o outcome) {
				r := o.res.(*v1.GetTopicsResponse).GetRow()
				if !slices.Equal(topicNamesOf(r), []string{"trial-7"}) || r.GetStudyId() != st.GetId() || r.GetLevel() != v1.TopicLevel_TOPIC_LEVEL_STUDY {
					t.Errorf("the read answers %v", r)
				}
			}},
		{name: "no such row", as: d.f.lab1Reader, call: getTopicsReq(&v1.TopicTarget{PatientLabel: st.GetPatientLabel(), StudyLabel: "stu-nosuchstudy"}),
			code: connect.CodeNotFound, audit: &wantAudit{log: "lab1", outcome: master.OutcomeFailed}},
	})
}

// testListTopicNames guards ListTopicNames: the refusals of every tenant's
// method; names counted by the rows that hold them, by level; a level the
// contract does not define is invalid, recorded as "invalid"; a page token
// of a list of another level is refused.
func testListTopicNames(t *testing.T) {
	d := newCatalogData(t)
	d.refusals(t, "ListTopicNames", func(c clients, tenant string) outcome {
		return call(c.topics.ListTopicNames, &v1.ListTopicNamesRequest{Tenant: tenant})
	})
	writer, _ := d.f.key(d.f.onTenant("lab1", master.RoleWriter))
	for _, s := range d.seriesList[:2] {
		mustCall[*v1.AddTopicsResponse](t, "AddTopics", addTopicsReq(seriesTarget(s), "cohort-a", "qc.pass")(d.f.as(writer)))
	}
	mustCall[*v1.AddTopicsResponse](t, "AddTopics", addTopicsReq(&v1.TopicTarget{PatientLabel: d.patients[0].GetLabel()}, "cohort-a")(d.f.as(writer)))
	first := mustCall[*v1.ListTopicNamesResponse](t, "ListTopicNames", call(d.f.as(d.f.lab1Reader).topics.ListTopicNames,
		&v1.ListTopicNamesRequest{Tenant: "lab1", Level: v1.TopicLevel_TOPIC_LEVEL_SERIES, PageSize: 1}))
	d.f.run(t, []tcase{
		{name: "every level", as: d.f.lab1Reader, call: listTopicNamesReq(v1.TopicLevel_TOPIC_LEVEL_UNSPECIFIED),
			audit: inTenant("lab1", master.OutcomeDone), check: func(t *testing.T, o outcome) {
				var got []string
				for _, n := range o.res.(*v1.ListTopicNamesResponse).GetNames() {
					got = append(got, n.GetLevel().String()+":"+n.GetTopic()+":"+strconv.FormatInt(n.GetRows(), 10))
				}
				want := []string{"TOPIC_LEVEL_PATIENT:cohort-a:1", "TOPIC_LEVEL_SERIES:cohort-a:2", "TOPIC_LEVEL_SERIES:qc.pass:2"}
				if !slices.Equal(got, want) {
					t.Errorf("the names are %v, want %v", got, want)
				}
			}},
		{name: "one level", as: d.f.lab1Reader, call: listTopicNamesReq(v1.TopicLevel_TOPIC_LEVEL_PATIENT),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, details: map[string]string{"level": "TOPIC_LEVEL_PATIENT"}},
			check: func(t *testing.T, o outcome) {
				if n := o.res.(*v1.ListTopicNamesResponse).GetNames(); len(n) != 1 || n[0].GetTopic() != "cohort-a" {
					t.Errorf("the patients' names are %v", n)
				}
			}},
		{name: "a level the contract does not define", as: d.f.lab1Reader, call: listTopicNamesReq(77), code: connect.CodeInvalidArgument, msg: "level",
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeFailed, details: map[string]string{"level": "invalid"}}},
		{name: "a token of another level", as: d.f.lab1Reader, code: connect.CodeInvalidArgument, call: func(c clients) outcome {
			return call(c.topics.ListTopicNames, &v1.ListTopicNamesRequest{Tenant: "lab1", Level: v1.TopicLevel_TOPIC_LEVEL_PATIENT, PageToken: first.GetNextPageToken()})
		}},
	})
}

// TestTopicsMaskedKey guards topics for a key that may not see what was
// archived as received: a series archived as received, its study and a
// patient whose studies are all such, are answered not found to it, for a
// read, an add and a removal alike, while a writer that is not masked
// reads and changes them; a masked writer adds topics to a de-identified
// series it may see; and a name held only by rows archived as received is
// not listed to it, nor counted.
func TestTopicsMaskedKey(t *testing.T) {
	t.Parallel()
	d := newCatalogData(t)
	writer, _ := d.f.key(d.f.onTenant("lab1", master.RoleWriter))
	maskedWriter, _ := d.f.maskedKey(d.f.onTenant("lab1", master.RoleWriter))
	seen := mustCall[*v1.ListSeriesResponse](t, "ListSeries masked", call(d.f.as(maskedWriter).catalog.ListSeries,
		&v1.ListSeriesRequest{Tenant: "lab1", PageSize: 1000})).GetSeries()
	var raw, clean *v1.Series
	for _, s := range seen {
		if s.GetValuesWithheld() && raw == nil {
			raw = s
		}
		if !s.GetValuesWithheld() && clean == nil {
			clean = s
		}
	}
	if raw == nil {
		t.Fatal("no series is archived as received: the test proves nothing")
	}
	rawTarget := seriesTarget(raw)
	mustCall[*v1.AddTopicsResponse](t, "AddTopics by a writer", addTopicsReq(rawTarget, "raw-only")(d.f.as(writer)))
	for name, do := range map[string]func(clients) outcome{
		"GetTopics":    getTopicsReq(rawTarget),
		"AddTopics":    addTopicsReq(rawTarget, "masked-add"),
		"RemoveTopics": removeTopicsReq(rawTarget, "raw-only"),
	} {
		if o := do(d.f.as(maskedWriter)); o.code() != connect.CodeNotFound {
			t.Errorf("%s by a masked key on a series archived as received: %v, want not found", name, o.err)
		}
	}
	if r := mustCall[*v1.GetTopicsResponse](t, "GetTopics by a writer", getTopicsReq(rawTarget)(d.f.as(writer))).GetRow(); !slices.Equal(topicNamesOf(r), []string{"raw-only"}) {
		t.Errorf("the masked key's refused removal changed the row: %v", r)
	}
	names := func(as caller) []string {
		var out []string
		for _, n := range mustCall[*v1.ListTopicNamesResponse](t, "ListTopicNames", listTopicNamesReq(v1.TopicLevel_TOPIC_LEVEL_UNSPECIFIED)(d.f.as(as))).GetNames() {
			out = append(out, n.GetTopic())
		}
		return out
	}
	if got := names(maskedWriter); slices.Contains(got, "raw-only") {
		t.Errorf("a masked key lists %v, a name held only by a series archived as received among them", got)
	}
	if got := names(writer); !slices.Contains(got, "raw-only") {
		t.Errorf("a writer lists %v, want raw-only", got)
	}
	if clean != nil {
		r := mustCall[*v1.AddTopicsResponse](t, "AddTopics by a masked writer", addTopicsReq(seriesTarget(clean), "masked-ok")(d.f.as(maskedWriter)))
		if !slices.Equal(r.GetAdded(), []string{"masked-ok"}) {
			t.Errorf("a masked writer's add to a de-identified series answers %v", r)
		}
		if got := names(maskedWriter); !slices.Contains(got, "masked-ok") {
			t.Errorf("a masked key lists %v, want the name it added", got)
		}
	}
}
