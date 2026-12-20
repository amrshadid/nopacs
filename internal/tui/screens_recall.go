// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strconv"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/fault"
)

// anyArchive is the choice of the recall form that names no storage: every
// archive-tier storage that holds the target is asked.
const anyArchive = "every archive-tier storage that holds it"

// newRecallFlow reads the tenant's storages, then opens the recall form.
func newRecallFlow(c *ctx, tenant string) tea.Cmd {
	return withChoices(c, tenant, "Recall from an archive tier in "+clean(tenant), "nopacs replica recall "+clean(tenant)+" TARGET [--storage S] [--days N]", choiceWant{storages: true},
		func(c *ctx, set choiceSet) screen { return newRecallForm(c, tenant, set) })
}

// newRecallForm asks which patient, study or series to bring back from an
// archive tier. Its answer is the preview of the recall, which says how many
// objects it would ask the store for; recalling costs what the store charges, so
// nothing is asked until it is confirmed there.
func newRecallForm(c *ctx, tenant string, set choiceSet) screen {
	archives := []pickItem{{word: anyArchive, desc: "ask each archive-tier storage that holds the target"}}
	for _, st := range set.storageList {
		if st.GetTier() == v1.StorageTier_STORAGE_TIER_ARCHIVE {
			archives = append(archives, storagePick(st))
		}
	}
	f := formScreen{
		base:    base{c.newID()},
		heading: "Recall from an archive tier in " + clean(tenant),
		intro: []string{
			"The archive-tier storages that hold the target are asked to bring its objects back, so later reads and jobs find them online. A read of an object that is not online starts no recall.",
			"The next screen shows what would be asked for. Days above a storage's own need admin on the tenant.",
		},
		fields: []formField{
			catalogField("Target", "the patient, study or series to bring back, picked from the catalog", catalogSpec{tenant: tenant, shallowest: levelPatient, deepest: levelSeries}, ""),
			pickerField("Storage", "optional: one archive-tier storage; every one that holds the target when not picked", "storage", archives, anyArchive),
			{label: "Days", hint: "optional: how long the objects stay readable, 1 to 365; each storage's own when empty"},
		},
		verb:    "preview",
		pop:     1,
		refusal: true,
		cmdOf: func(f formScreen) string {
			cmd := "nopacs replica recall " + clean(tenant) + " " + orWords(clean(f.value(0)), "TARGET")
			if st := archiveOf(f.value(1)); st != "" {
				cmd += " --storage " + clean(st)
			}
			if d := f.value(2); d != "" {
				cmd += " --days " + clean(d)
			}
			return cmd + " --dry-run"
		},
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		t, err := parseTarget(f.value(0), "")
		if err != nil {
			return nil, err
		}
		var days int32
		if f.value(2) != "" {
			if days, err = wholeIn(f.value(2), "days", 1, 365); err != nil {
				return nil, err
			}
		}
		req := &v1.RecallRequest{Tenant: tenant, PatientLabel: t.GetPatientLabel(), StudyLabel: t.GetStudyLabel(), SeriesLabel: t.GetSeriesLabel(), Storage: archiveOf(f.value(1)), Days: days}
		return previewRecall(c, f.id, req, f.value(0)), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(recallPreviewMsg)
		if !ok {
			return nil, nil, false
		}
		return newRecallPreview(c, m), nil, true
	}
	return f
}

// newRecallPreview shows what a recall would ask the store for, with the key
// that goes on to the confirmation when there is something to ask for.
func newRecallPreview(c *ctx, m recallPreviewMsg) screen {
	d := detailScreen{base: base{c.newID()}, heading: "Recall " + clean(m.target), ref: m, panels: recallPreviewPanels}
	d.actions = []action{{key: "c", help: "confirm", do: func(c *ctx, _ screen, _ any) tea.Cmd {
		if m.res.GetConfirm() == "" || recallToAsk(m.res) <= 0 {
			return say("nothing to ask for: every object is online or being recalled already")
		}
		return push(newRecallConfirm(c, m), nil)
	}}}
	return d
}

// newRecallConfirm asks for the target to be typed again, then asks the store to
// recall, with the preview's token: when the objects to ask for changed since,
// the server refuses and the person previews again.
func newRecallConfirm(c *ctx, m recallPreviewMsg) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Recall " + clean(m.target),
		intro: []string{
			"This asks the store to recall " + itoa(recallToAsk(m.res)) + " objects, at its charge.",
		},
		fields:   []formField{{label: "Type the target", hint: m.target}},
		want:     m.target,
		confirms: true,
		verb:     "recall",
		pop:      2,
		refusal:  true,
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) { return recallObjects(c, f.id, m), nil }
	return f
}

// newVerifyFlow reads the tenant's storages, then opens the sample form with
// a picker for the storage: the way in from the / bar, which names none.
func newVerifyFlow(c *ctx, tenant string) tea.Cmd {
	return withChoices(c, tenant, "Sample a storage of "+clean(tenant), "nopacs replica verify "+clean(tenant)+" STORAGE [--count N] [--seed S]", choiceWant{storages: true},
		func(c *ctx, set choiceSet) screen { return newVerifyFormOf(c, tenant, "", set.picks[pickStorage]) })
}

// newVerifyForm asks how many objects of a storage to sample, and a seed to
// draw the same sample again.
func newVerifyForm(c *ctx, tenant, storage string) screen {
	return newVerifyFormOf(c, tenant, storage, nil)
}

// newVerifyFormOf is the sample form: with a storage it samples that one;
// with none it first asks which, picked among storages.
func newVerifyFormOf(c *ctx, tenant, storage string, storages []pickItem) screen {
	fields := []formField{
		filled("Count", "how many objects, 1 to 10000", "200"),
		{label: "Seed", hint: "optional: the same seed draws the same sample again"},
	}
	heading := "Sample " + clean(storage)
	if storage == "" {
		heading = "Sample a storage of " + clean(tenant)
		fields = append([]formField{pickerField("Storage", "the storage whose objects are sampled", "storage", storages, "")}, fields...)
	}
	f := formScreen{
		base:    base{c.newID()},
		heading: heading,
		intro: []string{
			"A random sample of the objects the storage holds is listed with each one's key, size and SHA-256 as the catalog holds them, so a tool outside the server can read them, hash them and compare.",
			"The server reads no object itself. The keys hold identifiers as received: keep what you read with the care the archive needs. The next screen is the list; esc returns here.",
		},
		fields:  fields,
		verb:    "sample",
		pop:     1,
		refusal: true,
		cmdOf: func(f formScreen) string {
			cmd := "nopacs replica verify " + clean(tenant) + " " + clean(orWords(storage, orWords(f.valueOf("Storage"), "STORAGE")))
			if n := f.valueOf("Count"); n != "" {
				cmd += " --count " + clean(n)
			}
			if sd := f.valueOf("Seed"); sd != "" {
				cmd += " --seed " + clean(sd)
			}
			return cmd
		},
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		st := orWords(storage, f.valueOf("Storage"))
		if st == "" {
			return nil, fault.New(fault.Invalid, "pick the storage to sample")
		}
		n, err := wholeIn(f.valueOf("Count"), "count", 1, 10000)
		if err != nil {
			return nil, err
		}
		var seed *int64
		if sd := f.valueOf("Seed"); sd != "" {
			v, err := strconv.ParseInt(sd, 10, 64)
			if err != nil {
				return nil, fault.New(fault.Invalid, "the seed is a whole number")
			}
			seed = &v
		}
		start := startSampleMsg{storage: st, count: n, seed: seed}
		return func() tea.Msg { return deliverMsg{to: f.id, msg: start} }, nil
	}
	f.result = func(c *ctx, _ formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(startSampleMsg)
		if !ok {
			return nil, nil, false
		}
		s, cmd := newSampleList(c, tenant, m.storage, m.count, m.seed)
		return s, cmd, true
	}
	return f
}

// startSampleMsg is what a sample's form hands the root once its fields are
// good: no call has been made yet, the list it opens makes it.
type startSampleMsg struct {
	storage string
	count   int32
	seed    *int64
}

// newSampleList makes the list of a sample of a storage's objects.
func newSampleList(c *ctx, tenant, storage string, count int32, seed *int64) (screen, tea.Cmd) {
	l := newList(c, topicRecall, "Sample of "+clean(storage), []column{{"KEY", 8, 70}, {"SIZE", 4, 12}, {"SHA-256", 8, 64}, {"REV", 3, 4}, {"SERIES", 8, 60}},
		"the storage holds no object to sample")
	l.fetch = func(c *ctx, l listScreen, _ string) tea.Cmd {
		return samplePage(c, l.id, l.gen, tenant, storage, count, seed)
	}
	l.note = func(row) string {
		return "keys hold identifiers as received: keep what you read here with the care the archive needs"
	}
	l.onMsg = func(c *ctx, l listScreen, msg tea.Msg) (listScreen, tea.Cmd, bool) {
		m, ok := msg.(sampleMsg)
		if !ok {
			return l, nil, false
		}
		l.heading = "Sample of " + clean(storage) + ": " + itoa(int64(len(m.page.rows))) + " of " + itoa(m.population) + " objects"
		next, cmd := l.page(c, m.page)
		nl, _ := next.(listScreen)
		return nl, cmd, true
	}
	nl, cmd := l.start(c)
	return nl, cmd
}

// archiveOf is the storage a recall form's picker names: empty for every one.
func archiveOf(word string) string {
	if word == anyArchive {
		return ""
	}
	return word
}
