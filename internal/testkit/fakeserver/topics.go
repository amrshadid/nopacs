// SPDX-License-Identifier: Apache-2.0

package fakeserver

import (
	"context"
	"slices"
	"strings"

	connect "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// topicData is what the fake keeps for the TopicService: each row's topics by
// tenant and path, and the rows a masked caller may not see.
type topicData struct {
	rows   map[string][]*v1.TopicEntry
	hidden map[string]bool
}

// topicHandler is the fake's TopicService: the names and counts the contract
// says, over rows it accepts by their labels, since the flow of a command is
// what is exercised, not the catalog. A row a test hides with HideTopicRow is
// answered not found, as a masked key is answered a row archived as received.
type topicHandler struct {
	nopacsv1connect.UnimplementedTopicServiceHandler
	s *Server
}

// registerTopics adds the TopicService.
func (s *Server) registerTopics(srv *connect.Server) {
	nopacsv1connect.RegisterTopicServiceHandler(srv, topicHandler{s: s})
}

// HideTopicRow makes the row at path (patient, patient/study or
// patient/study/series) answered not found by every topic call, as a masked
// key is answered a row it may not see.
func (s *Server) HideTopicRow(tenantName, path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tpc.hidden == nil {
		s.tpc.hidden = map[string]bool{}
	}
	s.tpc.hidden[key(tenantName, path)] = true
}

// SeedTopics puts names on the row at path as another key added them, so a
// test starts with topics in use.
func (s *Server) SeedTopics(tenantName, path string, names ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tpc.rows == nil {
		s.tpc.rows = map[string][]*v1.TopicEntry{}
	}
	k := key(tenantName, path)
	for _, n := range names {
		s.tpc.rows[k] = append(s.tpc.rows[k], &v1.TopicEntry{Topic: n, Added: timestamppb.New(s.now()), AddedByKeyId: "k00000000009"})
	}
	slices.SortFunc(s.tpc.rows[k], func(a, b *v1.TopicEntry) int { return strings.Compare(a.GetTopic(), b.GetTopic()) })
}

// TopicsOf returns the names the row at path holds, in order.
func (s *Server) TopicsOf(tenantName, path string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, e := range s.tpc.rows[key(tenantName, path)] {
		out = append(out, e.GetTopic())
	}
	return out
}

// topicPath checks a target's labels as the server does and returns its path
// and level.
func topicPath(t *v1.TopicTarget) (string, v1.TopicLevel, error) {
	p, st, se := t.GetPatientLabel(), t.GetStudyLabel(), t.GetSeriesLabel()
	switch {
	case p == "":
		return "", 0, fault.New(fault.Invalid, "target: names a patient")
	case se != "" && st == "":
		return "", 0, fault.New(fault.Invalid, "target: a series needs its study")
	case strings.Contains(p+st+se, "/"):
		return "", 0, fault.New(fault.Invalid, "target: a label holds no slash")
	case se != "":
		return p + "/" + st + "/" + se, v1.TopicLevel_TOPIC_LEVEL_SERIES, nil
	case st != "":
		return p + "/" + st, v1.TopicLevel_TOPIC_LEVEL_STUDY, nil
	}
	return p, v1.TopicLevel_TOPIC_LEVEL_PATIENT, nil
}

// topicNames checks a change's names: 1 to 32, each valid, none twice.
func topicNames(names []string) error {
	if len(names) == 0 || len(names) > tenant.MaxTopicsPerChange {
		return fault.New(fault.Invalid, "topics: give 1 to 32")
	}
	for i, n := range names {
		if err := tenant.ValidateTopicName(n); err != nil {
			return err
		}
		if slices.Contains(names[:i], n) {
			return fault.New(fault.Invalid, "topics: a topic is named once")
		}
	}
	return nil
}

// row answers the row at a path, its topics and level, or not found. The
// caller holds the lock.
func (h topicHandler) row(tenantName string, t *v1.TopicTarget) (*v1.RowTopics, string, error) {
	path, level, err := topicPath(t)
	if err != nil {
		return nil, "", err
	}
	if h.s.tpc.hidden[key(tenantName, path)] {
		return nil, "", tenant.TopicRowNotFound(strings.ToLower(strings.TrimPrefix(level.String(), "TOPIC_LEVEL_")))
	}
	out := &v1.RowTopics{Target: t, Level: level}
	for _, e := range h.s.tpc.rows[key(tenantName, path)] {
		out.Topics = append(out.Topics, &v1.TopicEntry{Topic: e.GetTopic(), Added: e.GetAdded(), AddedByKeyId: e.GetAddedByKeyId()})
	}
	return out, path, nil
}

// AddTopics adds the names the row does not hold.
func (h topicHandler) AddTopics(_ context.Context, req *v1.AddTopicsRequest) (*v1.AddTopicsResponse, error) {
	s := h.s
	err := s.begin(req.GetTenant())
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if err := topicNames(req.GetTopics()); err != nil {
		return nil, err
	}
	cur, path, err := h.row(req.GetTenant(), req.GetTarget())
	if err != nil {
		return nil, err
	}
	var added []string
	for _, n := range req.GetTopics() {
		if !slices.ContainsFunc(cur.GetTopics(), func(e *v1.TopicEntry) bool { return e.GetTopic() == n }) {
			added = append(added, n)
		}
	}
	slices.Sort(added)
	if len(cur.GetTopics())+len(added) > tenant.MaxTopicsPerRow {
		return nil, fault.New(fault.Precondition, "a row holds at most 32 topics: remove some first")
	}
	if s.tpc.rows == nil {
		s.tpc.rows = map[string][]*v1.TopicEntry{}
	}
	k := key(req.GetTenant(), path)
	for _, n := range added {
		s.tpc.rows[k] = append(s.tpc.rows[k], &v1.TopicEntry{Topic: n, Added: timestamppb.New(s.now()), AddedByKeyId: "key_fake"})
	}
	slices.SortFunc(s.tpc.rows[k], func(a, b *v1.TopicEntry) int { return strings.Compare(a.GetTopic(), b.GetTopic()) })
	row, _, err := h.row(req.GetTenant(), req.GetTarget())
	return &v1.AddTopicsResponse{Row: row, Added: added}, err
}

// RemoveTopics removes the names the row holds.
func (h topicHandler) RemoveTopics(_ context.Context, req *v1.RemoveTopicsRequest) (*v1.RemoveTopicsResponse, error) {
	s := h.s
	err := s.begin(req.GetTenant())
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if err := topicNames(req.GetTopics()); err != nil {
		return nil, err
	}
	cur, path, err := h.row(req.GetTenant(), req.GetTarget())
	if err != nil {
		return nil, err
	}
	var removed []string
	for _, e := range cur.GetTopics() {
		if slices.Contains(req.GetTopics(), e.GetTopic()) {
			removed = append(removed, e.GetTopic())
		}
	}
	k := key(req.GetTenant(), path)
	s.tpc.rows[k] = slices.DeleteFunc(s.tpc.rows[k], func(e *v1.TopicEntry) bool { return slices.Contains(removed, e.GetTopic()) })
	row, _, err := h.row(req.GetTenant(), req.GetTarget())
	return &v1.RemoveTopicsResponse{Row: row, Removed: removed}, err
}

// GetTopics answers a row's topics.
func (h topicHandler) GetTopics(_ context.Context, req *v1.GetTopicsRequest) (*v1.GetTopicsResponse, error) {
	s := h.s
	err := s.begin(req.GetTenant())
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	row, _, err := h.row(req.GetTenant(), req.GetTarget())
	if err != nil {
		return nil, err
	}
	return &v1.GetTopicsResponse{Row: row}, nil
}

// ListTopicNames counts the names in use by level and then name, leaving out
// the rows a test hid, a page at a time.
func (h topicHandler) ListTopicNames(_ context.Context, req *v1.ListTopicNamesRequest) (*v1.ListTopicNamesResponse, error) {
	s := h.s
	err := s.begin(req.GetTenant())
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	type id struct {
		level v1.TopicLevel
		name  string
	}
	counts := map[id]int64{}
	for _, k := range forTenant(s.tpc.rows, req.GetTenant()) {
		path := strings.TrimPrefix(k, req.GetTenant()+"/")
		if s.tpc.hidden[k] {
			continue
		}
		level := []v1.TopicLevel{v1.TopicLevel_TOPIC_LEVEL_PATIENT, v1.TopicLevel_TOPIC_LEVEL_STUDY, v1.TopicLevel_TOPIC_LEVEL_SERIES}[min(strings.Count(path, "/"), 2)]
		if req.GetLevel() != v1.TopicLevel_TOPIC_LEVEL_UNSPECIFIED && req.GetLevel() != level {
			continue
		}
		for _, e := range s.tpc.rows[k] {
			counts[id{level, e.GetTopic()}]++
		}
	}
	var all []*v1.TopicName
	for i, n := range counts {
		all = append(all, &v1.TopicName{Topic: i.name, Level: i.level, Rows: n})
	}
	slices.SortFunc(all, func(a, b *v1.TopicName) int {
		if a.GetLevel() != b.GetLevel() {
			return int(a.GetLevel()) - int(b.GetLevel())
		}
		return strings.Compare(a.GetTopic(), b.GetTopic())
	})
	from, to, next, err := pageOf(len(all), req.GetPageSize(), req.GetPageToken())
	if err != nil {
		return nil, err
	}
	return &v1.ListTopicNamesResponse{Names: all[from:to], NextPageToken: next}, nil
}
