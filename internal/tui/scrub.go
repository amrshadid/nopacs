// SPDX-License-Identifier: Apache-2.0

package tui

import (
	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file builds the screens of reading a tenant's storages back: what the
// scrubs found, one of those, and the forms that start a scrub and a rebuild
// of the catalog from the storages.

// jobQueuedMsg is the answer of a job made from a form: the job to open and
// the sentence that says what it does and where its result will be.
type jobQueuedMsg struct{ job, note string }

// landOnJob is a form's result for a job it queued: the form is replaced by
// the job's own screen, which shows its progress, counts and what to do next,
// so the person is never left on a bare "queued".
func landOnJob(tenant string) func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
	return func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(jobQueuedMsg)
		if !ok {
			return f, nil, false
		}
		js, cmd := newJobDetail(c, tenant, m.job)
		return f, tea.Batch(func() tea.Msg { return replaceMsg{s: js, cmd: cmd} }, say(m.note)), true
	}
}

// landOnJobPop is landOnJob for a form that was reached through other screens
// (a preview, a summary): they are left, back to the form's own list, and the
// job's screen opens on top of it, so esc from the job returns to where the
// flow began and never to a preview whose confirmation is used.
func landOnJobPop(tenant string) func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
	return func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(jobQueuedMsg)
		if !ok {
			return f, nil, false
		}
		js, cmd := newJobDetail(c, tenant, m.job)
		return f, backThen(max(f.pop, 1), m.note, push(js, cmd)), true
	}
}

// newFindingList makes the list of what scrubs found on a tenant's storages,
// every kind, held now. s starts a scrub of one storage or all of them, b a
// rebuild of the catalog from the storages; both ask first.
func newFindingList(c *ctx, tenant string) (screen, tea.Cmd) {
	l := newList(c, topicFindings, "Scrub findings of "+clean(tenant), []column{{"ID", 8, 26}, {"KIND", 6, 18}, {"STORAGE", 7, 40}, {"SERIES", 8, 60}, {"INSTANCE", 8, 26}, {"FOUND", 8, 19}},
		"no finding holds: every object read so far matched the catalog")
	l.crumbText = "findings"
	l.cmd = "nopacs job findings " + clean(tenant) + "     (what a scrub found: objects that do not match the catalog)"
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd {
		return findingsPage(c, l.id, l.gen, token, tenant, "", false)
	}
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		f, _ := r.ref.(*v1.ScrubFinding)
		d := detailScreen{base: base{c.newID()}, heading: "Finding " + clean(f.GetId()), ref: f, topic: topicFindings, panels: func(c *ctx, ref any) []panelSpec {
			f, _ := ref.(*v1.ScrubFinding)
			return findingPanels(c, f)
		}}
		return push(d, nil)
	}
	if c.acc.onTenant(tenant, v1.Role_ROLE_OPERATOR) {
		l.actions = []action{
			{key: "s", help: "scrub", do: func(c *ctx, _ screen, _ any) tea.Cmd { return newScrubFlow(c, tenant) }},
			{key: "b", help: "rebuild", do: func(c *ctx, _ screen, _ any) tea.Cmd { return newRebuildFlow(c, tenant) }},
		}
	}
	nl, cmd := l.start(c)
	return nl, cmd
}

// everyStorage is the choice of a storage picker that names no storage: the
// command leaves the storage out and the job takes every storage of the tenant.
const everyStorage = "every storage"

// storageOrEvery are the tenant's storages as a picker offers them, with the
// choice of every storage first.
func storageOrEvery(set choiceSet, every string) []pickItem {
	return append([]pickItem{{word: everyStorage, desc: every}}, set.picks[pickStorage]...)
}

// storageOf is the storage a form's picker names: empty for every storage.
func storageOf(word string) string {
	if word == everyStorage {
		return ""
	}
	return word
}

// newScrubFlow reads the tenant's storages, then opens the scrub form.
func newScrubFlow(c *ctx, tenant string) tea.Cmd {
	return withChoices(c, tenant, "Scrub "+clean(tenant), "nopacs job scrub "+clean(tenant)+" [--storage S]", choiceWant{storages: true},
		func(c *ctx, set choiceSet) screen { return newScrubForm(c, tenant, set) })
}

// newRebuildFlow reads the tenant's storages, then opens the rebuild form.
func newRebuildFlow(c *ctx, tenant string) tea.Cmd {
	return withChoices(c, tenant, "Rebuild the catalog of "+clean(tenant), "nopacs job rebuild "+clean(tenant)+" --mode compare|replace [--from-storage S]", choiceWant{storages: true},
		func(c *ctx, set choiceSet) screen { return newRebuildForm(c, tenant, set) })
}

// newScrubForm asks which storage to scrub, picked among the tenant's
// storages or every one; a scrub only reads.
func newScrubForm(c *ctx, tenant string, set choiceSet) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Scrub " + clean(tenant),
		intro: []string{
			"Every stored object is read again and compared with the catalog's length and SHA-256. A scrub only reads; what it finds is listed here.",
			"On an archive-tier storage objects are checked by presence, and none is recalled.",
		},
		fields: []formField{pickerField("Storage", "the storage to read back; every storage reads all of the tenant's", "storage",
			storageOrEvery(set, "scrub all of the tenant's storages"), everyStorage)},
		verb:   "scrub",
		pop:    1,
		result: landOnJob(tenant),
		cmdOf: func(f formScreen) string {
			cmd := "nopacs job scrub " + clean(tenant)
			if st := storageOf(f.value(0)); st != "" {
				cmd += " --storage " + clean(st)
			}
			return cmd
		},
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		return createScrubJob(c, f.id, tenant, storageOf(f.value(0))), nil
	}
	return f
}

// newRebuildForm asks how to rebuild the catalog. Comparing changes nothing;
// replacing swaps the catalog in use, so it asks for the tenant's name.
func newRebuildForm(c *ctx, tenant string, set choiceSet) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Rebuild the catalog of " + clean(tenant),
		intro: []string{
			"The catalog is made again from the storages. compare builds a shadow catalog and lists the differences, and changes nothing;",
			"replace swaps the catalog in use for the rebuilt one, and needs the tenant's name typed.",
		},
		fields: []formField{
			{label: "Mode", choices: []string{"compare", "replace"}},
			pickerField("From storage", "compare only: build from this one storage alone; every storage builds from all", "storage",
				storageOrEvery(set, "build from all of the tenant's storages"), everyStorage),
			{label: "Type the name", hint: tenant + " (only for replace)"},
		},
		verb:   "rebuild",
		pop:    1,
		result: landOnJob(tenant),
		cmdOf: func(f formScreen) string {
			cmd := "nopacs job rebuild " + clean(tenant) + " --mode " + orWords(f.value(0), "compare|replace")
			if st := storageOf(f.value(1)); st != "" {
				cmd += " --from-storage " + clean(st)
			}
			if f.value(0) == "replace" {
				cmd += " --yes"
			}
			return cmd
		},
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		mode := v1.RebuildJobMode_REBUILD_JOB_MODE_COMPARE
		if f.value(0) == "replace" {
			mode = v1.RebuildJobMode_REBUILD_JOB_MODE_REPLACE
			if f.value(2) != tenant {
				return nil, fault.New(fault.Invalid, "not done: type "+tenant+" exactly, as shown, to replace the catalog")
			}
			if storageOf(f.value(1)) != "" {
				return nil, fault.New(fault.Invalid, "a replace builds from every storage: leave the storage as every storage")
			}
		}
		return createRebuildJob(c, f.id, tenant, mode, storageOf(f.value(1))), nil
	}
	return f
}

// findingPanels are the panels of a scrub finding: what was found and where,
// when and by which job, and what the catalog expected beside what was read.
func findingPanels(c *ctx, f *v1.ScrubFinding) []panelSpec {
	size := func(n *int64) string {
		if n == nil {
			return ""
		}
		return output.Human(*n)
	}
	revision := ""
	if r := f.GetRevision(); r > 0 {
		revision = itoa(int64(r))
	}
	sums := rowsPanel(c, "Checksums", []pair{{"Expected", f.GetExpectedSha256()}, {"Found", f.GetFoundSha256()}, {"Object", f.GetKey()}})
	sums.wide = true
	return []panelSpec{
		rowsPanel(c, "Finding", []pair{{"Kind", output.FindingKind(f.GetKind())}, {"Storage", f.GetStorage()}, {"Replica of", f.GetReplicaOf()},
			{"Series", f.GetPatientLabel() + "/" + f.GetStudyLabel() + "/" + f.GetSeriesLabel()}, {"Instance", f.GetInstanceId()}, {"Revision", revision}}),
		rowsPanel(c, "When", []pair{{"Found", whenText(c, f.GetFindTime())}, {"By job", f.GetJob()}, {"Cleared", orWords(whenText(c, f.GetClearTime()), "not yet: it still holds")},
			{"Cleared by", f.GetClearJob()}, {"Repair job", f.GetRepairJob()}}),
		rowsPanel(c, "Size", []pair{{"Expected", size(f.ExpectedSize)}, {"Found", size(f.FoundSize)}}),
		sums,
	}
}
