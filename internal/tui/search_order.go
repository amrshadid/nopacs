// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
)

// This file is the order of a search: the fields the server says can sort the
// rows of the level searched, picked with left and right, and the direction
// picked the same way. Nothing is typed, so no field the server would refuse
// can be written.

// orderChoice is a field a search of a level may be sorted by, with what it
// holds.
type orderChoice struct {
	field   string
	meaning string
}

// orderFieldsMsg is the fields that can sort the rows of a level.
type orderFieldsMsg struct{ fields []orderChoice }

// orderAddedMsg tells the search screen a field and a direction were picked.
type orderAddedMsg struct{ order *v1.SearchOrder }

// readOrderFields asks the server which fields sort the rows of a level: the
// attributes of the series, and the catalog fields held at that level, each
// as ListSearchAttributes marks it sortable.
func readOrderFields(ctx context.Context, cl *client.Client, tenant string, level v1.SearchLevel) ([]orderChoice, error) {
	res, err := client.Call(ctx, cl, "search", func(ctx context.Context) (*v1.ListSearchAttributesResponse, error) {
		return cl.Search.ListSearchAttributes(ctx, &v1.ListSearchAttributesRequest{Tenant: tenant})
	})
	if err != nil {
		return nil, err
	}
	var out []orderChoice
	for _, f := range res.GetCatalogFields() {
		if f.GetSortable() && f.GetLevel() == levelName(level) {
			out = append(out, orderChoice{f.GetField(), orWords(f.GetDescription(), guideOf(f.GetField()).meaning)})
		}
	}
	attrs := res.GetAttributes()
	if level == v1.SearchLevel_SEARCH_LEVEL_INSTANCE {
		attrs = res.GetInstanceAttributes()
	}
	if levelName(level) == "series" || level == v1.SearchLevel_SEARCH_LEVEL_INSTANCE {
		for _, a := range attrs {
			if a.GetSortable() {
				out = append(out, orderChoice{a.GetField(), orWords(a.GetDescription(), guideOf(a.GetField()).meaning)})
			}
		}
	}
	return out, nil
}

// orderFieldsCall asks the server which fields sort the rows of a level
// (readOrderFields); a refusal is the screen's failure.
func orderFieldsCall(c *ctx, owner int, tenant string, level v1.SearchLevel) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		fields, err := readOrderFields(ctx, cl, tenant, level)
		if err != nil {
			return failMsg{err}
		}
		return orderFieldsMsg{fields: fields}
	})
}

// orderLabel is a field as the order form and the pane word it: the field the
// search names, then what it holds, as the hint under the form's Field says.
func orderLabel(field, meaning string) string {
	if meaning == "" {
		return clean(field)
	}
	return clean(field) + " (" + clean(meaning) + ")"
}

// orderDirections are the two ways a field sorts, as the form words them.
var orderDirections = []string{"smallest first", "largest first"}

// newOrderForm asks which of the fields to sort by and which way. Left and
// right choose in both rows; the hint under the field says what the field
// holds. On enter it tells the search screen what was chosen.
func newOrderForm(c *ctx, owner int, choices []orderChoice) screen {
	names := make([]string, len(choices))
	labels := make([]string, len(choices))
	for i, ch := range choices {
		names[i] = ch.field
		labels[i] = orderLabel(ch.field, ch.meaning)
	}
	f := formScreen{
		base:    base{c.newID()},
		heading: "Add a field to sort by",
		intro: []string{
			"Rows are sorted by the fields in the order they are added, up to three; rows that tie keep the order they were archived in, and a row with no value comes last.",
			"Left and right choose the field, then the direction; enter adds it.",
		},
		fields: []formField{
			{label: "Field", choices: names, labels: labels, hint: choices[0].meaning},
			{label: "Direction", choices: orderDirections, hint: "text sorts without regard to case, numbers by value, dates by time"},
		},
		verb:  "add",
		topic: topicSearchAttrs,
	}
	f.changed = func(_ *ctx, f formScreen, i int) (formScreen, tea.Cmd) {
		if i == 0 {
			f.fields[0].hint = choices[f.fields[0].sel].meaning
		}
		return f, nil
	}
	f.submit = func(_ *ctx, f formScreen) (tea.Cmd, error) {
		o := &v1.SearchOrder{Field: f.value(0), Descending: f.value(1) == orderDirections[1]}
		return backThen(1, "sorted by "+orderWords([]*v1.SearchOrder{o}), toSelf(owner, orderAddedMsg{o})), nil
	}
	return f
}
