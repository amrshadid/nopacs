// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
)

// backfillStartedMsg is the answer of a backfill made: the job to follow.
type backfillStartedMsg struct{ job string }

// backfillAction is the key of the search attributes list that fills an
// attribute added after series were archived. It is the admin's: the job writes
// the tenant's search tables.
func backfillAction(tenant string) action {
	return action{key: "b", help: "backfill", needsRow: true, need: v1.Role_ROLE_ADMIN, do: func(c *ctx, _ screen, ref any) tea.Cmd {
		a, _ := ref.(*v1.SearchAttribute)
		if a.GetReady() {
			return say(a.GetField() + " is filled for every series: there is nothing to backfill")
		}
		return push(newBackfillForm(c, tenant, a), nil)
	}}
}

// newBackfillForm asks for the attribute's name to be typed, then starts the
// job that fills it for the series archived before it was added, and opens the
// job live. The server refuses one while another backfill of the tenant has
// not ended, or a rebuild runs.
func newBackfillForm(c *ctx, tenant string, a *v1.SearchAttribute) screen {
	name := a.GetField()
	f := formScreen{
		base:    base{c.newID()},
		heading: "Backfill " + clean(name),
		intro: []string{
			"The job reads each archived series' metadata file and writes the series' search row as the archive writes it, then makes every attribute still being filled ready to search. Until then a search that names the attribute is refused.",
			"One backfill runs at a time for the tenant; it resumes after a restart, and cancel stops it with the attributes left unready. A series whose metadata cannot be read keeps no value and is counted: the job then ends partial.",
		},
		fields:   []formField{{label: "Type the name", hint: name}},
		want:     name,
		confirms: true,
		verb:     "start",
		refusal:  true,
		cmd:      "nopacs search backfill " + clean(tenant) + " " + clean(name),
		topic:    topicSearchAttrs,
	}
	cl := c.client
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "search backfill", func(ctx context.Context) (*v1.BackfillAttributeResponse, error) {
				return cl.Search.BackfillAttribute(ctx, &v1.BackfillAttributeRequest{Tenant: tenant, Attribute: name})
			})
			return answer(res, err, func(r *v1.BackfillAttributeResponse) tea.Msg { return backfillStartedMsg{job: r.GetJob().GetId()} })
		}), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(backfillStartedMsg)
		if !ok {
			return f, nil, false
		}
		js, cmd := newJobDetail(c, tenant, m.job)
		return f, tea.Batch(func() tea.Msg { return replaceMsg{s: js, cmd: cmd} }, say("job "+m.job+" fills "+clean(name)+" for the series archived before it")), true
	}
	return f
}
