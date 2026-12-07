// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/mcp"
)

// topicTools are the tools that read topics; adding and removing them are
// the commands of add_topics and remove_topics.
func (t *mcpTools) topicTools() []mcp.Tool {
	return []mcp.Tool{
		{
			Name: "get_topics", Title: "A row's topics",
			Description: "Read the topics of a patient, a study or a series by its labels: short names a person or a platform put on it to mark it, each with when it was added and by which key. A topic grants nothing; every key that may read the row sees them. A row this key may not see (archived as received, for a masked key) is answered NOT_FOUND.",
			InputSchema: schema([]string{"tenant", "patient"}, schemaTenant,
				`"patient": {"type": "string", "description": "The patient's label. Example: \"pat-01\"."}`,
				`"study": {"type": "string", "description": "The study's label, for a study's or a series' topics. Leave it out for the patient's own."}`,
				`"series": {"type": "string", "description": "The series' label, for a series' topics; needs study."}`),
			Call: t.getTopics,
		},
		{
			Name: "list_topic_names", Title: "Topic names in use",
			Description: "List the topic names in use in a tenant, each with its level and how many rows of that level hold it, by level and then name. Call it before add_topics to reuse a name rather than invent a second spelling. A masked key is counted only the rows it may see.",
			InputSchema: schema([]string{"tenant"}, schemaTenant,
				`"level": {"type": "string", "enum": ["patient", "study", "series"], "description": "Only this level's names. Leave it out for every level."}`,
				schemaLimit, schemaPage),
			Call: t.listTopicNames,
		},
	}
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
