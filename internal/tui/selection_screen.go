// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// This file is the screen of a tenant's selection: the references marked in
// the catalog and in search results, as a tree (each exclusion under the
// reference it leaves a part out of) with what each held when it was marked,
// and the actions that take the selection: download, send, transfer and batch
// delete.

// levelNames name the depth of a reference: patient, study, series, instance.
var levelNames = []string{"patient", "study", "series", "instance"}

// refLevel names what a reference stands for.
func refLevel(ref string) string {
	return levelNames[min(strings.Count(ref, "/"), len(levelNames)-1)]
}

// selectionRows are the rows of the selection screen: each included reference
// in the order it was marked, and under it the exclusions inside it.
func selectionRows(c *ctx, tenant string) []row {
	var rows []row
	var excluded []selEntry
	if c.marked.tenant == tenant {
		for _, e := range c.marked.entries {
			if e.excluded {
				excluded = append(excluded, e)
			}
		}
	}
	size := func(e selEntry) (string, string) {
		if !e.known {
			return "-", "-"
		}
		return num(e.instances), output.Human(e.bytes)
	}
	if c.marked.tenant != tenant {
		return nil
	}
	for _, e := range c.marked.entries {
		if e.excluded {
			continue
		}
		n, b := size(e)
		rows = append(rows, row{cells: []string{"[x] " + e.ref, refLevel(e.ref), n, b, "selected"}, ref: e})
		for _, x := range excluded {
			if within(x.ref, e.ref) {
				n, b := size(x)
				rows = append(rows, row{cells: []string{"    [-] " + x.ref, refLevel(x.ref), n, b, "left out of " + e.ref}, ref: x})
			}
		}
	}
	return rows
}

// selectionNote words what the selection holds as a whole, from the rows it
// was marked on: counts that may overlap where one reference lies under
// another, which is why the plan, which lists the archive, is the count that
// matters.
func selectionNote(c *ctx, tenant string) []string {
	included, excluded := c.marked.count(tenant)
	if included == 0 {
		return nil
	}
	var instances, bytes int64
	unknown := 0
	for _, e := range c.marked.entries {
		switch {
		case e.excluded:
		case !e.known:
			unknown++
		default:
			instances += e.instances
			bytes += e.bytes
		}
	}
	line := plural(included, "reference") + " selected"
	if excluded > 0 {
		line += ", " + plural(excluded, "part") + " left out"
	}
	line += "; the rows marked held " + sizeSummary(instances, bytes) + " before the exclusions"
	if unknown > 0 {
		line += " (" + plural(unknown, "reference") + " opened by name not counted)"
	}
	return []string{line, "A plan lists the archive and counts the files exactly: choose download to see it before anything is fetched.", selectionNext(c, tenant)}
}

// selectionNext says what the selection can be used for, by the keys this
// caller has: each takes the whole selection and shows what it would do before
// it does it.
func selectionNext(c *ctx, tenant string) string {
	parts := []string{"download it to a folder"}
	if c.acc.onTenantPlain(tenant, v1.Role_ROLE_OPERATOR) {
		parts = append(parts, "send it to a sender")
	}
	if c.acc.onTenantPlain(tenant, v1.Role_ROLE_ADMIN) {
		parts = append(parts, "copy or move it to another tenant", "delete it as a batch")
	}
	parts = append(parts, "write the references to a file")
	return "Next, tab opens the actions: " + strings.Join(parts, "; ") + ". Download, send, transfer and delete show what they will do before you confirm; d drops the mark under the cursor."
}

// selectionSet is the selection as a download's set.
func selectionSet(c *ctx, tenant string) downloadSet {
	refs, excludes := c.marked.refsOf(tenant)
	return downloadSet{tenant: tenant, refs: refs, excludes: excludes}
}

// newSelectionScreen makes the list of the tenant's selection, with the keys
// that take it.
func newSelectionScreen(c *ctx, tenant string) (screen, tea.Cmd) {
	l := newList(c, topicCatalog, "Selection of "+clean(tenant), []column{{"REFERENCE", 9, 70}, {"LEVEL", 5, 9}, {"INSTANCES", 9, 10}, {"SIZE", 6, 10}, {"HOW", 3, 40}},
		"nothing is selected: space marks a row of the catalog or of a search; space inside a selected branch leaves that part out of it")
	l.crumbText = "selection"
	l.cmdOf = func(listScreen) string { return downloadCommand(selectionSet(c, tenant), "", true, false) }
	l.openWhat = ""
	l.fetch = func(c *ctx, l listScreen, _ string) tea.Cmd {
		rows := selectionRows(c, tenant)
		id, gen := l.id, l.gen
		return func() tea.Msg { return deliverMsg{to: id, msg: pageMsg{gen: gen, rows: rows, whole: true}} }
	}
	l.paneRows, l.pane = 8, func(c *ctx, _ listScreen, _ *row) []string {
		// Each line of the note is worded over the width: what the selection
		// can be used for is read whole, not cut at the edge.
		var lines []string
		for _, n := range selectionNote(c, tenant) {
			lines = append(lines, wrap(clean(n), c.w)...)
		}
		return paneOf(c, lines...)
	}
	refresh := func(self screen) tea.Cmd {
		id := self.sid()
		return func() tea.Msg { return deliverMsg{to: id, msg: reloadMsg{}} }
	}
	acts := []action{
		{key: "d", help: "remove the mark (a part left out is taken again)", needsRow: true, do: func(c *ctx, self screen, r any) tea.Cmd {
			e, ok := r.(selEntry)
			if !ok {
				return nil
			}
			c.marked.drop(tenant, e.ref)
			return tea.Batch(refresh(self), say(e.ref+" is out of the selection"))
		}},
		{key: "c", help: "clear the selection", do: func(c *ctx, self screen, _ any) tea.Cmd {
			c.marked.clear()
			return tea.Batch(refresh(self), say("the selection is empty"))
		}},
		{key: "D", help: "download the selection: a plan first", do: func(c *ctx, _ screen, _ any) tea.Cmd {
			if c.marked.tenant != tenant || len(c.marked.marked(tenant)) == 0 {
				return say("nothing is selected: space marks a row of the catalog")
			}
			return push(newSelectionDownloadForm(c, tenant), nil)
		}},
		{key: "w", help: "write the references to a file", plain: true, do: func(c *ctx, _ screen, _ any) tea.Cmd {
			set := selectionSet(c, tenant)
			if len(set.refs) == 0 {
				return say("nothing is selected: space marks a row of the catalog")
			}
			return push(newRefsFileForm(c, set), nil)
		}},
	}
	if c.acc.onTenantPlain(tenant, v1.Role_ROLE_OPERATOR) {
		acts = append(acts, action{key: "S", help: "send the selection", plain: true, do: func(c *ctx, _ screen, _ any) tea.Cmd {
			return newSelectionSend(c, tenant)
		}})
	}
	if c.acc.onTenantPlain(tenant, v1.Role_ROLE_ADMIN) {
		acts = append(acts,
			action{key: "T", help: "transfer the selection to another tenant", plain: true, do: func(c *ctx, _ screen, _ any) tea.Cmd {
				return newSelectionTransfer(c, tenant)
			}},
			batchAction(tenant))
	}
	l.actions = acts
	nl, cmd := l.start(c)
	return nl, cmd
}

// selectionAction is the key of a catalog list that opens the selection
// screen: V.
func selectionAction(tenant string) action {
	return action{key: "V", help: "view the selection", do: func(c *ctx, _ screen, _ any) tea.Cmd {
		ns, cmd := newSelectionScreen(c, tenant)
		return push(ns, cmd)
	}}
}
