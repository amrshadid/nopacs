// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/fault"
)

// markAction is the key of a catalog list or of a search's results that marks
// the row under the cursor, or unmarks it: space. The marked rows go along
// when a send, a download, a transfer, a hold or a batch delete is started
// from another row, each of which asks the caller for its own role. A row
// inside a branch that is marked is left out of it instead, and marked again
// it is taken back. ref says the patient, then the study, series and instance
// when they apply.
func markAction(tenant string, ref func(any) []string) action {
	return action{key: "space", help: "mark", needsRow: true, do: func(c *ctx, _ screen, r any) tea.Cmd {
		parts := ref(r)
		if len(parts) == 0 {
			return nil
		}
		path := strings.Join(parts, "/")
		res, other := c.marked.mark(tenant, path, infoOf(r))
		included, excluded := c.marked.count(tenant)
		switch res {
		case markedNow:
			return say(path + " marked (" + itoa(int64(included)) + " marked): send, download, transfer, hold and batch delete take the marked rows too")
		case excludedNow:
			return say(path + " is left out of " + other + " (" + plural(excluded, "part") + " left out): space on it again takes it back")
		case includedAgain:
			return say(path + " is taken again (" + itoa(int64(included)) + " marked)")
		case blocked:
			return say(path + " is inside " + other + ", which is left out: take " + other + " again first")
		}
		return say(path + " unmarked (" + itoa(int64(included)) + " marked)")
	}}
}

// batchAction is the key that opens the batch delete form over the rows
// marked in the catalog.
func batchAction(tenant string) action {
	return action{key: "b", help: "batch delete", plain: true, do: func(c *ctx, _ screen, _ any) tea.Cmd {
		return newBatchFlow(c, tenant)
	}}
}

// newBatchFlow opens the batch delete form, after a selection that leaves
// parts out is written as the references that remain.
func newBatchFlow(c *ctx, tenant string) tea.Cmd {
	return settledFlow(c, tenant, "Delete a batch in "+clean(tenant), "nopacs correction delete-batch "+clean(tenant)+" --reason TEXT TARGET...",
		func(c *ctx) screen { return newBatchForm(c, tenant) })
}

// newBatchForm asks why the rows marked in the catalog are deleted, or which
// series a catalog filter selects instead. Its answer
// is the preview, which says what each target holds back; nothing is deleted
// until it is confirmed there.
func newBatchForm(c *ctx, tenant string) screen {
	marked := c.marked.marked(tenant)
	f := formScreen{
		base:    base{c.newID()},
		heading: "Delete a batch in " + clean(tenant),
		intro: []string{
			"The targets are the " + itoa(int64(len(marked))) + " marked in the catalog (space on a row, or the selection screen); or give a filter instead.",
			"The next screen shows each target with its holds, the time a retention rule keeps it until, its replicas and where it was sent. Nothing is deleted until you confirm it there.",
			"A target a hold covers, a rule keeps, or that changed since the preview is skipped with its reason, never forced.",
		},
		fields: []formField{
			{label: "Filter", hint: "instead of targets: modality=MR description-prefix=T1 receiver=R archived-since=2024-01-01 archived-until=2025-01-01", kind: kindFilter},
			{label: "Reason", hint: "why, kept with each delete"},
		},
		verb:    "preview",
		pop:     1,
		refusal: true,
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		if f.value(1) == "" {
			return nil, fault.New(fault.Invalid, "say why the data is deleted")
		}
		filter, err := parseSeriesFilter(f.value(0), c.loc)
		if err != nil {
			return nil, err
		}
		refs := c.marked.marked(tenant)
		switch {
		case filter != nil && len(refs) > 0:
			return nil, fault.New(fault.Invalid, "the selection is not empty: clear it (tab, then clear the selection, on the selection screen) or give no filter, one of the two")
		case filter == nil && len(refs) == 0:
			return nil, fault.New(fault.Invalid, "mark rows in the catalog with space, or give a filter")
		case len(c.marked.excludedRefs(tenant)) > 0:
			return nil, fault.New(fault.Invalid, "the selection leaves parts out, which a delete cannot say: take them again, or mark the parts to delete")
		}
		var targets []*v1.CorrectionTarget
		for _, r := range refs {
			parts := strings.Split(r, "/")
			instance := ""
			if len(parts) == 4 {
				parts, instance = parts[:3], parts[3]
			}
			t, err := parseTarget(strings.Join(parts, "/"), instance)
			if err != nil {
				return nil, err
			}
			targets = append(targets, t)
		}
		return previewBatch(c, f.id, tenant, f.value(1), targets, filter), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(batchPreviewMsg)
		if !ok {
			return nil, nil, false
		}
		return newBatchPreview(c, m), nil, true
	}
	return f
}

// newBatchPreview shows what a batch delete would remove, with the key that
// goes on to the confirmation.
func newBatchPreview(c *ctx, m batchPreviewMsg) screen {
	d := detailScreen{base: base{c.newID()}, heading: "Delete " + itoa(int64(len(m.prev.GetItems()))) + " targets of " + clean(m.req.GetTenant()), ref: m, panels: batchPreviewPanels}
	d.actions = []action{{key: "c", help: "confirm", do: func(c *ctx, _ screen, _ any) tea.Cmd {
		if m.prev.GetConfirm() == "" {
			return nil
		}
		return push(newBatchConfirm(c, m), nil)
	}}}
	return d
}

// newBatchConfirm asks for the tenant's name to be typed, then starts the
// batch with the preview's token and follows its job.
func newBatchConfirm(c *ctx, m batchPreviewMsg) screen {
	tenant := m.req.GetTenant()
	f := formScreen{
		base:    base{c.newID()},
		heading: "Delete " + itoa(int64(len(m.prev.GetItems()))) + " targets of " + clean(tenant),
		intro: []string{
			"This starts a job that deletes each target in turn: " + itoa(m.prev.GetCounts().GetInstances()) + " instances hidden from every read, their bytes purged after the grace period.",
			"Each delete is undone and purged as any delete. The job can be paused, resumed and canceled; one batch runs per tenant at a time.",
		},
		fields:   []formField{{label: "Type the tenant", hint: tenant}},
		want:     tenant,
		confirms: true,
		verb:     "delete",
		pop:      2,
		refusal:  true,
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		return startBatch(c, f.id, m.req, m.prev.GetConfirm()), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		started, ok := msg.(batchStartedMsg)
		if !ok {
			return nil, nil, false
		}
		c.marked.clear()
		job, cmd := newJobDetail(c, tenant, started.job.GetId())
		return f, backThen(f.pop, "batch job "+started.job.GetId()+" started: "+itoa(started.job.GetDeleteBatch().GetTargets())+" targets, deleted one at a time",
			push(job, cmd)), true
	}
	return f
}

// newBatchTargets makes the list of what became of each target of a batch
// delete job: pending, deleted, or skipped and why, with the delete made for it.
// It refreshes itself on a timer, so a target's outcome shows as it is reached.
func newBatchTargets(c *ctx, tenant, job string) (screen, tea.Cmd) {
	l := newList(c, topicBatch, "Targets of job "+clean(job), []column{{"#", 1, 6}, {"TARGET", 8, 60}, {"OUTCOME", 7, 18}, {"CORRECTION", 10, 30}, {"INSTANCES", 9, 10}},
		"the job has no target")
	l.live = true
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd {
		return batchTargetsPage(c, l.id, l.gen, token, tenant, job)
	}
	nl, cmd := l.start(c)
	return nl, cmd
}
