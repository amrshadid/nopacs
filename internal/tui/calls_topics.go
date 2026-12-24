// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/fault"
)

// topicTarget reads a row's path, patient, patient/study or
// patient/study/series, as the labels that name it.
func topicTarget(path string) (*v1.TopicTarget, error) {
	parts := strings.Split(path, "/")
	for _, p := range parts {
		if p == "" || len(parts) > 3 {
			return nil, fault.New(fault.Invalid, "name the row as patient, patient/study or patient/study/series")
		}
	}
	t := &v1.TopicTarget{PatientLabel: parts[0]}
	if len(parts) > 1 {
		t.StudyLabel = parts[1]
	}
	if len(parts) > 2 {
		t.SeriesLabel = parts[2]
	}
	return t, nil
}

// topicLevelOf is the level of the row a path names.
func topicLevelOf(path string) v1.TopicLevel {
	switch strings.Count(path, "/") {
	case 0:
		return v1.TopicLevel_TOPIC_LEVEL_PATIENT
	case 1:
		return v1.TopicLevel_TOPIC_LEVEL_STUDY
	}
	return v1.TopicLevel_TOPIC_LEVEL_SERIES
}

// topicLevelName is a topic level as the screens name it.
func topicLevelName(l v1.TopicLevel) string {
	switch l {
	case v1.TopicLevel_TOPIC_LEVEL_PATIENT:
		return "patient"
	case v1.TopicLevel_TOPIC_LEVEL_STUDY:
		return "study"
	case v1.TopicLevel_TOPIC_LEVEL_SERIES:
		return "series"
	}
	return "-"
}

// topicsAddedBy is who added a topic, in the words of the other screens.
func topicsAddedBy(e *v1.TopicEntry) string {
	if e.GetAddedByKeyId() == "" || e.GetAddedByKeyId() == "local-operator" {
		return "local operator"
	}
	return e.GetAddedByKeyId()
}

// topicRowPage asks for a row's topics: one page, since a row holds at most 32.
func topicRowPage(c *ctx, owner, gen int, tenant, path string) tea.Cmd {
	cl, loc := c.client, c.loc
	target, terr := topicTarget(path)
	return c.call(owner, func(ctx context.Context) tea.Msg {
		if terr != nil {
			return failMsg{terr}
		}
		res, err := client.Call(ctx, cl, "topic show", func(ctx context.Context) (*v1.GetTopicsResponse, error) {
			return cl.Topics.GetTopics(ctx, &v1.GetTopicsRequest{Tenant: tenant, Target: target})
		})
		return answer(res, err, func(r *v1.GetTopicsResponse) tea.Msg {
			rows := make([]row, 0, len(r.GetRow().GetTopics()))
			for _, e := range r.GetRow().GetTopics() {
				rows = append(rows, row{cells: []string{e.GetTopic(), listTime(e.GetAdded(), loc), topicsAddedBy(e)}, ref: e})
			}
			return pageMsg{gen: gen, rows: rows}
		})
	})
}

// topicNamesPage asks for a page of the topic names in use in the tenant.
func topicNamesPage(c *ctx, owner, gen int, token, tenant string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "topic list", func(ctx context.Context) (*v1.ListTopicNamesResponse, error) {
			return cl.Topics.ListTopicNames(ctx, &v1.ListTopicNamesRequest{Tenant: tenant, PageSize: pageSize, PageToken: token})
		})
		return answer(res, err, func(r *v1.ListTopicNamesResponse) tea.Msg {
			rows := make([]row, 0, len(r.GetNames()))
			for _, n := range r.GetNames() {
				rows = append(rows, row{cells: []string{n.GetTopic(), topicLevelName(n.GetLevel()), strconv.FormatInt(n.GetRows(), 10)}, ref: n})
			}
			return pageMsg{gen: gen, rows: rows, next: r.GetNextPageToken()}
		})
	})
}

// maxTopicChoices is the most names in use a topic form reads to offer, in
// pages: enough for a tenant's whole vocabulary at a level, and a bound on
// what a form holds when a tenant has many more. maxTopicChoicePages bounds
// the pages as well, so a server that answered pages short of names, each
// with a next token, cannot keep the form reading.
const (
	maxTopicChoices     = 10 * pageSize
	maxTopicChoicePages = 10
)

// topicNamesUpTo reads the names in use at level, page after page, until the
// server has no more or the bounds are reached; cut says names were left.
// One page alone offered only the first hundred names, so a person typed a
// second spelling of a name the form never showed.
func topicNamesUpTo(ctx context.Context, cl *client.Client, tenant string, level v1.TopicLevel) (names []*v1.TopicName, cut bool, err error) {
	return topicNamesPaged(func(token string) (*v1.ListTopicNamesResponse, error) {
		return client.Call(ctx, cl, "topic list", func(ctx context.Context) (*v1.ListTopicNamesResponse, error) {
			return cl.Topics.ListTopicNames(ctx, &v1.ListTopicNamesRequest{Tenant: tenant, Level: level, PageSize: pageSize, PageToken: token})
		})
	})
}

// topicNamesPaged is topicNamesUpTo over list, which answers the page after
// a token ("" for the first).
func topicNamesPaged(list func(token string) (*v1.ListTopicNamesResponse, error)) (names []*v1.TopicName, cut bool, err error) {
	token := ""
	for pages := 1; ; pages++ {
		res, err := list(token)
		if err != nil {
			return nil, false, err
		}
		names = append(names, res.GetNames()...)
		token = res.GetNextPageToken()
		switch {
		case token == "" && len(names) <= maxTopicChoices:
			return names, false, nil
		case len(names) >= maxTopicChoices:
			return names[:maxTopicChoices], true, nil
		case token == "" || pages >= maxTopicChoicePages:
			return names, token != "", nil
		}
	}
}

// topicChoicesCall reads what a topic form offers: the row's topics now and,
// when names is set, the names in use at the row's level (topicNamesUpTo).
func topicChoicesCall(c *ctx, owner int, tenant, path string, names bool) tea.Cmd {
	cl := c.client
	target, terr := topicTarget(path)
	return c.call(owner, func(ctx context.Context) tea.Msg {
		if terr != nil {
			return failMsg{terr}
		}
		var set choiceSet
		held, err := client.Call(ctx, cl, "topic show", func(ctx context.Context) (*v1.GetTopicsResponse, error) {
			return cl.Topics.GetTopics(ctx, &v1.GetTopicsRequest{Tenant: tenant, Target: target})
		})
		if err != nil {
			return failMsg{err}
		}
		for _, e := range held.GetRow().GetTopics() {
			set.rowTopics = append(set.rowTopics, e.GetTopic())
		}
		if names {
			if set.topicNames, set.topicsCut, err = topicNamesUpTo(ctx, cl, tenant, topicLevelOf(path)); err != nil {
				return failMsg{err}
			}
		}
		return choicesMsg{set: set}
	})
}

// topicFlow opens a loader that reads the row's topics (and the names in use
// when names is set), then replaces itself with the form build makes.
func topicFlow(c *ctx, tenant, path, command string, names bool, build func(c *ctx, set choiceSet) screen) tea.Cmd {
	l := loadScreen{base: base{c.newID()}, heading: "Topics of " + clean(path), cmd: command, build: build}
	return push(l, topicChoicesCall(c, l.id, tenant, path, names))
}

// addTopicsCall adds topics to a row.
func addTopicsCall(c *ctx, owner int, tenant, path string, names []string) tea.Cmd {
	cl := c.client
	target, terr := topicTarget(path)
	return c.call(owner, func(ctx context.Context) tea.Msg {
		if terr != nil {
			return failMsg{terr}
		}
		res, err := client.Call(ctx, cl, "topic add", func(ctx context.Context) (*v1.AddTopicsResponse, error) {
			return cl.Topics.AddTopics(ctx, &v1.AddTopicsRequest{Tenant: tenant, Target: target, Topics: names})
		})
		return answer(res, err, func(r *v1.AddTopicsResponse) tea.Msg {
			if len(r.GetAdded()) == 0 {
				return actionDoneMsg{note: clean(path) + " held " + strings.Join(names, ", ") + " already; nothing changed"}
			}
			return actionDoneMsg{note: "added " + strings.Join(r.GetAdded(), ", ") + " to " + clean(path) + "; undo: nopacs topic remove " + clean(tenant) + " " + clean(path) + " " + strings.Join(r.GetAdded(), " ")}
		})
	})
}

// removeTopicsCall removes topics from a row.
func removeTopicsCall(c *ctx, owner int, tenant, path string, names []string) tea.Cmd {
	cl := c.client
	target, terr := topicTarget(path)
	return c.call(owner, func(ctx context.Context) tea.Msg {
		if terr != nil {
			return failMsg{terr}
		}
		res, err := client.Call(ctx, cl, "topic remove", func(ctx context.Context) (*v1.RemoveTopicsResponse, error) {
			return cl.Topics.RemoveTopics(ctx, &v1.RemoveTopicsRequest{Tenant: tenant, Target: target, Topics: names})
		})
		return answer(res, err, func(r *v1.RemoveTopicsResponse) tea.Msg {
			if len(r.GetRemoved()) == 0 {
				return actionDoneMsg{note: clean(path) + " held none of " + strings.Join(names, ", ") + "; nothing changed"}
			}
			return actionDoneMsg{note: "removed " + strings.Join(r.GetRemoved(), ", ") + " from " + clean(path) + "; undo: nopacs topic add " + clean(tenant) + " " + clean(path) + " " + strings.Join(r.GetRemoved(), " ")}
		})
	})
}

// topicWords splits what a person typed into topic names: separated by commas
// or spaces, each kept once, in the order typed.
func topicWords(texts ...string) []string {
	var out []string
	for _, t := range texts {
		for _, w := range strings.FieldsFunc(t, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' }) {
			if !slices.Contains(out, w) {
				out = append(out, w)
			}
		}
	}
	return out
}

// topicsBatchPreviewMsg is the answer of a change of topics by search's
// preview: how many rows the search finds and the first of them, with the
// request that makes the job.
type topicsBatchPreviewMsg struct {
	prev *v1.ChangeTopicsBySearchResponse
	req  *v1.ChangeTopicsBySearchRequest
}

// topicsBatchStartedMsg is the answer of a change of topics by search that
// made its job.
type topicsBatchStartedMsg struct {
	res *v1.ChangeTopicsBySearchResponse
}

// topicsBatchLevel is the topic level of a search's level, and false for the
// instance level, whose rows hold no topics.
func topicsBatchLevel(l v1.SearchLevel) (v1.TopicLevel, bool) {
	switch l {
	case v1.SearchLevel_SEARCH_LEVEL_PATIENT:
		return v1.TopicLevel_TOPIC_LEVEL_PATIENT, true
	case v1.SearchLevel_SEARCH_LEVEL_STUDY:
		return v1.TopicLevel_TOPIC_LEVEL_STUDY, true
	case v1.SearchLevel_SEARCH_LEVEL_SERIES, v1.SearchLevel_SEARCH_LEVEL_UNSPECIFIED:
		return v1.TopicLevel_TOPIC_LEVEL_SERIES, true
	}
	return v1.TopicLevel_TOPIC_LEVEL_UNSPECIFIED, false
}

// topicsBatchChoicesCall reads the topic names in use at a level
// (topicNamesUpTo), which the form offers to pick.
func topicsBatchChoicesCall(c *ctx, owner int, tenant string, level v1.TopicLevel) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		names, cut, err := topicNamesUpTo(ctx, cl, tenant, level)
		if err != nil {
			return failMsg{err}
		}
		return choicesMsg{set: choiceSet{topicNames: names, topicsCut: cut}}
	})
}

// previewTopicsBatch asks how many rows a change of topics by search would
// reach and which are the first; nothing is changed.
func previewTopicsBatch(c *ctx, owner int, req *v1.ChangeTopicsBySearchRequest) tea.Cmd {
	cl := c.client
	preview := &v1.ChangeTopicsBySearchRequest{Tenant: req.GetTenant(), Level: req.GetLevel(), Query: req.GetQuery(),
		Add: req.GetAdd(), Remove: req.GetRemove(), ValidateOnly: true}
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "topic change", func(ctx context.Context) (*v1.ChangeTopicsBySearchResponse, error) {
			return cl.Topics.ChangeTopicsBySearch(ctx, preview)
		})
		return answer(res, err, func(r *v1.ChangeTopicsBySearchResponse) tea.Msg { return topicsBatchPreviewMsg{prev: r, req: req} })
	})
}

// startTopicsBatch makes the job of a change of topics by search.
func startTopicsBatch(c *ctx, owner int, req *v1.ChangeTopicsBySearchRequest) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "topic change", func(ctx context.Context) (*v1.ChangeTopicsBySearchResponse, error) {
			return cl.Topics.ChangeTopicsBySearch(ctx, req)
		})
		return answer(res, err, func(r *v1.ChangeTopicsBySearchResponse) tea.Msg { return topicsBatchStartedMsg{res: r} })
	})
}
