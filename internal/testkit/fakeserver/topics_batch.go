// SPDX-License-Identifier: Apache-2.0

package fakeserver

import (
	"context"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// maxTopicsBatchRows is how many rows a change of topics by search reaches
// at most.
const maxTopicsBatchRows = 100000

// topicsAt returns the names the row at path holds, in order. The caller
// holds the lock.
func (s *Server) topicsAt(tenantName, path string) []string {
	var out []string
	for _, e := range s.tpc.rows[key(tenantName, path)] {
		out = append(out, e.GetTopic())
	}
	return out
}

// batchRows lists the rows of a level the fake's search answers, as the
// targets of their labels, in the order a test set them. The fake does not
// evaluate a condition: every row set at the level matches, but a condition
// that reads who a patient is is refused as Search refuses it. The caller
// holds the lock.
func (s *Server) batchRows(level v1.TopicLevel, query string) ([]*v1.TopicTarget, error) {
	if strings.Contains(query, "PatientName") {
		return nil, fault.New(fault.Invalid, "query: a condition may not read who the patient is")
	}
	var out []*v1.TopicTarget
	switch level {
	case v1.TopicLevel_TOPIC_LEVEL_PATIENT:
		for _, p := range s.srch.patients {
			out = append(out, &v1.TopicTarget{PatientLabel: p.GetLabel()})
		}
	case v1.TopicLevel_TOPIC_LEVEL_STUDY:
		for _, st := range s.srch.studies {
			out = append(out, &v1.TopicTarget{PatientLabel: st.GetPatientLabel(), StudyLabel: st.GetLabel()})
		}
	case v1.TopicLevel_TOPIC_LEVEL_SERIES:
		for _, se := range s.srch.seriesList {
			out = append(out, &v1.TopicTarget{PatientLabel: se.GetPatientLabel(), StudyLabel: se.GetStudyLabel(), SeriesLabel: se.GetLabel()})
		}
	default:
		return nil, fault.New(fault.Invalid, "level: is patient, study or series")
	}
	return out, nil
}

// batchNames checks a change's names as the server does: at least one, at
// most 32 on each side, each a topic, none twice or on both sides.
func batchNames(add, remove []string) error {
	if len(add)+len(remove) == 0 {
		return fault.New(fault.Invalid, "add: give at least one topic to add or to remove")
	}
	if len(add) > tenant.MaxTopicsPerChange || len(remove) > tenant.MaxTopicsPerChange {
		return fault.New(fault.Invalid, "topics: give 1 to 32")
	}
	all := append(slices.Clone(add), remove...)
	for i, n := range all {
		if err := tenant.ValidateTopicName(n); err != nil {
			return err
		}
		if slices.Contains(all[:i], n) {
			return fault.New(fault.Invalid, "topics: a topic is named once, added or removed")
		}
	}
	return nil
}

// topicsBatchRunning says a change of topics by search of the tenant has not
// ended.
func (s *Server) topicsBatchRunning(tenantName string) bool {
	for _, k := range forTenant(s.arch.jobs, tenantName) {
		if j := s.arch.jobs[k]; j.GetTopicsBatch() != nil && !jobEnded(j.GetState()) {
			return true
		}
	}
	return false
}

// ChangeTopicsBySearch answers the preview, or makes the job of kind
// topics_batch and applies the names to the rows at once, as the worker
// would in its pages: a name a row holds already, or that it does not hold,
// leaves it unchanged, and a row that would hold more than 32 is left full.
// One runs at a time in a tenant.
func (h topicHandler) ChangeTopicsBySearch(_ context.Context, req *v1.ChangeTopicsBySearchRequest) (*v1.ChangeTopicsBySearchResponse, error) {
	s := h.s
	err := s.begin(req.GetTenant())
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if err := batchNames(req.GetAdd(), req.GetRemove()); err != nil {
		return nil, err
	}
	rows, err := s.batchRows(req.GetLevel(), req.GetQuery())
	if err != nil {
		return nil, err
	}
	if len(rows) > maxTopicsBatchRows {
		return nil, fault.New(fault.Precondition, "the search finds more than 100000 rows")
	}
	out := &v1.ChangeTopicsBySearchResponse{Rows: int64(len(rows)), First: rows[:min(len(rows), 20)]}
	if req.GetValidateOnly() {
		return out, nil
	}
	if s.topicsBatchRunning(req.GetTenant()) {
		return nil, fault.New(fault.Precondition, "the tenant has a change of topics by search not ended; one runs at a time")
	}
	counts := &v1.JobCounts{Series: int64(len(rows)), SeriesDone: int64(len(rows)), Listed: true}
	if s.tpc.rows == nil {
		s.tpc.rows = map[string][]*v1.TopicEntry{}
	}
	for _, t := range rows {
		path, _, _ := topicPath(t)
		k := key(req.GetTenant(), path)
		held := s.topicsAt(req.GetTenant(), path)
		var added, removed []string
		for _, n := range req.GetAdd() {
			if !slices.Contains(held, n) {
				added = append(added, n)
			}
		}
		for _, n := range req.GetRemove() {
			if slices.Contains(held, n) {
				removed = append(removed, n)
			}
		}
		switch {
		case len(held)-len(removed)+len(added) > tenant.MaxTopicsPerRow:
			counts.InstancesRefused++
			continue
		case len(added)+len(removed) == 0:
			counts.InstancesWarned++
			continue
		}
		counts.InstancesSent++
		s.tpc.rows[k] = slices.DeleteFunc(s.tpc.rows[k], func(e *v1.TopicEntry) bool { return slices.Contains(removed, e.GetTopic()) })
		for _, n := range added {
			s.tpc.rows[k] = append(s.tpc.rows[k], &v1.TopicEntry{Topic: n, Added: timestamppb.New(s.now()), AddedByKeyId: "key_fake"})
		}
		slices.SortFunc(s.tpc.rows[k], func(a, b *v1.TopicEntry) int { return strings.Compare(a.GetTopic(), b.GetTopic()) })
	}
	level := strings.ToLower(strings.TrimPrefix(req.GetLevel().String(), "TOPIC_LEVEL_"))
	j := &v1.Job{Id: s.newJobID(req.GetTenant()),
		Kind:  &v1.Job_TopicsBatch{TopicsBatch: &v1.TopicsBatchJob{Level: level, Query: req.GetQuery(), Add: req.GetAdd(), Remove: req.GetRemove()}},
		State: v1.JobState_JOB_STATE_QUEUED, Counts: counts,
		CreateTime: timestamppb.New(s.now()), StateTime: timestamppb.New(s.now())}
	s.arch.jobs[key(req.GetTenant(), j.GetId())] = j
	out.Job = proto.Clone(j).(*v1.Job)
	return out, nil
}
