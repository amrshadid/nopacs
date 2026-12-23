// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/mcp"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// mcpArgsBound is how many arguments a call of tool may give. The tools
// that add and remove topics take the tenant, the row and then each name, so
// they take as many names as one change may carry and a row may hold
// (tenant.MaxTopicsPerChange): a lower bound made an assistant split one
// person's change into several calls, each its own event and audit entry.
func mcpArgsBound(tool string) int {
	if tool == toolAddTopics || tool == toolRemoveTopics {
		return 2 + tenant.MaxTopicsPerChange
	}
	return mcpMaxArgs
}

// The views of the tool that reads topics: the topics on one row, and the
// names in use.
const (
	toolReadTopics = "read_topics"
	topicViewRow   = "row"
	topicViewNames = "names"
)

// topicTools is the one tool that reads topics, with a view for each way;
// adding and removing them are the commands of add_topics and remove_topics.
func (t *mcpTools) topicTools() []mcp.Tool {
	return []mcp.Tool{{
		Name: toolReadTopics, Title: "Read topics",
		Description: "Read topics, in the view asked. View row: the topics of a patient, a study or a series by its labels: short names a person or a platform put on it to mark it, each with when it was added and by which key; a topic grants nothing, and every key that may read the row sees them; a row this key may not see (archived as received, for a masked key) is answered NOT_FOUND. " +
			"View names: the topic names in use in a tenant, each with its level and how many rows of that level hold it, by level and then name; call it before add_topics to reuse a name rather than invent a second spelling; a masked key is counted only the rows it may see.",
		InputSchema: schema([]string{"tenant", "view"}, schemaTenant,
			`"view": {"type": "string", "enum": ["`+topicViewRow+`", "`+topicViewNames+`"], "description": "row (the topics on one row) or names (the names in use)."}`,
			`"patient": {"type": "string", "description": "View row: the patient's label. Example: \"pat-01\"."}`,
			`"study": {"type": "string", "description": "View row: the study's label, for a study's or a series' topics. Leave it out for the patient's own."}`,
			`"series": {"type": "string", "description": "View row: the series' label, for a series' topics; needs study."}`,
			`"level": {"type": "string", "enum": ["patient", "study", "series"], "description": "View names: only this level's names. Leave it out for every level."}`,
			schemaLimit, schemaPage),
		Call: t.readTopics,
	}}
}

// readTopics answers read_topics: the view picks which read it is.
func (t *mcpTools) readTopics(ctx context.Context, args mcp.Args) (string, error) {
	view, err := mcpText(args, "view")
	if err != nil {
		return "", err
	}
	switch view {
	case topicViewRow:
		return t.getTopics(ctx, args)
	case topicViewNames:
		return t.listTopicNames(ctx, args)
	}
	return "", mcpInvalid(`"view" is row or names`)
}

// getTopics answers get_topics.
func (t *mcpTools) getTopics(ctx context.Context, args mcp.Args) (string, error) {
	tenant, patient, err := tenantAnd(args, "patient")
	if err != nil {
		return "", err
	}
	target := &v1.TopicTarget{PatientLabel: patient}
	if target.StudyLabel, err = mcpLabel(args, "study"); err != nil {
		return "", err
	}
	if target.SeriesLabel, err = mcpLabel(args, "series"); err != nil {
		return "", err
	}
	if _, err := mcpLabel(args, "patient"); err != nil {
		return "", err
	}
	switch {
	case patient == "":
		return "", mcpInvalid(`"patient" must name a patient`)
	case target.SeriesLabel != "" && target.StudyLabel == "":
		return "", mcpInvalid(`"series" needs "study": a series' label is unique only within its study`)
	}
	res, err := mcpCall(ctx, t, "get topics", func(ctx context.Context) (*v1.GetTopicsResponse, error) {
		return t.c.Topics.GetTopics(ctx, &v1.GetTopicsRequest{Tenant: tenant, Target: target})
	})
	if err != nil {
		return "", err
	}
	return messageAnswer(res)
}

// listTopicNames answers list_topic_names.
func (t *mcpTools) listTopicNames(ctx context.Context, args mcp.Args) (string, error) {
	tenant, level, err := tenantAnd(args, "level")
	if err != nil {
		return "", err
	}
	lv := v1.TopicLevel_TOPIC_LEVEL_UNSPECIFIED
	if level != "" {
		var ok bool
		if lv, ok = topicLevels[level]; !ok {
			return "", mcpInvalid(`"level" is patient, study or series`)
		}
	}
	size, token, err := mcpPage(args, mcpDefaultRows, mcpMaxRows)
	if err != nil {
		return "", err
	}
	res, err := mcpCall(ctx, t, "list topic names", func(ctx context.Context) (*v1.ListTopicNamesResponse, error) {
		return t.c.Topics.ListTopicNames(ctx, &v1.ListTopicNamesRequest{Tenant: tenant, Level: lv, PageSize: size, PageToken: token})
	})
	if err != nil {
		return "", err
	}
	rows, err := rowsOf(res.GetNames())
	if err != nil {
		return "", err
	}
	return rowsAnswer("names", rows, res.GetNextPageToken(), nil)
}
