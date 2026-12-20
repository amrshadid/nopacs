// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file is the attach flow of a replica: a form that offers only the
// storages the server would accept, and says why it leaves the others out; a
// summary counted by the program from the tenant's status, read again just
// before it is shown; and only then the attach. The server's attach has no
// dry run, so the checks that can be made beforehand are made here, and the
// server still refuses what it finds wrong when the attach is made.

// The labels of the attach form's fields.
const (
	lblAttachStorage    = "Storage"
	lblAttachPrimary    = "Primary"
	lblAttachTier       = "Tier"
	lblAttachDays       = "Recall days"
	lblAttachRecallTier = "Recall tier"
)

// attachOptions are what a tenant's storages allow for an attach: the ones
// that can become a replica, the ones that can be copied, and a line for
// each storage that is left out with the reason.
type attachOptions struct {
	// replicas can become a replica now: no replica already, named by no
	// receiver, holding no archived byte.
	replicas []pickItem
	// primaries can be copied: not a replica, not of the archive tier.
	primaries []pickItem
	// left says why each storage that cannot become a replica cannot.
	left []string
	// used holds the bytes each storage holds, by name; counted is false
	// when the tenant's status could not be read.
	used    map[string]int64
	counted bool
	// reasons holds the same reasons as left, by storage name.
	reasons map[string]string
}

// attachChoices sorts the tenant's storages for an attach with primary as
// the storage copied, empty when it is not yet chosen. The program checks
// what the server's attach would refuse for the replica's side: a storage
// that is a replica already, one a receiver names, one that holds archived
// files. A storage's weight is its bytes in the tenant's status.
func attachChoices(set choiceSet, primary string) attachOptions {
	o := attachOptions{used: map[string]int64{}, reasons: map[string]string{}}
	if set.status != nil {
		o.counted = true
		for _, s := range set.status.GetStorages() {
			o.used[s.GetStorage()] = s.GetUsedBytes()
		}
	}
	named := map[string][]string{}
	for _, r := range set.receiverList {
		if r.GetStorage() != "" {
			named[r.GetStorage()] = append(named[r.GetStorage()], r.GetName())
		}
	}
	for _, st := range set.storageList {
		name := st.GetName()
		if st.GetReplicaOf() == "" && st.GetTier() != v1.StorageTier_STORAGE_TIER_ARCHIVE {
			o.primaries = append(o.primaries, storagePick(st))
		}
		switch {
		case name == primary:
			o.reasons[name] = "it is the storage to copy"
		case st.GetReplicaOf() != "":
			o.reasons[name] = "it is a replica of " + st.GetReplicaOf() + " already"
		case len(named[name]) > 0:
			o.reasons[name] = "receiver " + strings.Join(named[name], ", ") + " names it, so files are archived to it"
		case o.counted && o.used[name] > 0:
			o.reasons[name] = "it holds " + output.Human(o.used[name]) + " of archived files"
		default:
			o.replicas = append(o.replicas, storagePick(st))
			continue
		}
		o.left = append(o.left, clean(name)+": "+o.reasons[name])
	}
	return o
}

// newAttachReplicaFlow reads the tenant's storages, receivers and status,
// then opens the attach form with primary, when it is not empty, already
// picked as the storage to copy.
func newAttachReplicaFlow(c *ctx, tenant, primary string) tea.Cmd {
	return withChoices(c, tenant, "Attach a replica to "+clean(tenant), "nopacs replica attach "+clean(tenant)+" STORAGE --primary PRIMARY",
		choiceWant{storages: true, receivers: true, tenantStatus: true},
		func(c *ctx, set choiceSet) screen { return newAttachReplica(c, tenant, primary, set) })
}

// attachCommand is the command line that does what the attach form says.
func attachCommand(tenant string, f formScreen) string {
	cmd := "nopacs replica attach " + clean(tenant) + " " + orWords(clean(f.valueOf(lblAttachStorage)), "STORAGE") +
		" --primary " + orWords(clean(f.valueOf(lblAttachPrimary)), "PRIMARY")
	if t := f.valueOf(lblAttachTier); t != "" && t != "unchanged" {
		cmd += " --tier " + t
	}
	if d := f.valueOf(lblAttachDays); d != "" {
		cmd += " --recall-days " + clean(d)
	}
	if t := f.valueOf(lblAttachRecallTier); t != "" && t != "unchanged" {
		cmd += " --recall-tier " + t
	}
	return cmd
}

// newAttachReplica asks which empty storage becomes a replica of which
// primary and, as "nopacs replica attach" does, its tier and, for an
// archive-tier S3 storage, how long a recalled object stays readable and how
// fast the store brings it back. Only storages that can become a replica are
// offered for the first, and the form lists the others with why. The tier
// settings are applied by a second call after the attach, since a tier other
// than online is only for a replica; when that call is refused the attach
// stands, and the summary says so.
func newAttachReplica(c *ctx, tenant, primary string, set choiceSet) screen {
	opt := attachChoices(set, primary)
	intro := []string{
		"A replica is a second copy of one storage, kept in step behind the reception: the server copies what the primary holds, then every series archived from now on.",
		"The storage that becomes the replica must hold no archived file and be named by no receiver or route; the next screen counts what will be copied before anything is changed.",
	}
	if primary != "" && !containsPick(opt.primaries, primary) {
		intro = append(intro, clean(primary)+" cannot be copied (a replica, or of the archive tier): pick another primary.")
		primary = ""
	}
	switch {
	case len(opt.replicas) == 0:
		intro = append(intro, "No storage can become a replica now: add an empty storage first (the storages screen, a), then come back.")
	case len(opt.left) > 0:
		intro = append(intro, "Left out of the Storage list: "+strings.Join(opt.left, "; ")+".")
	}
	if !opt.counted {
		intro = append(intro, "What each storage holds could not be read: the server still refuses a storage that is not empty.")
	}
	f := formScreen{
		base:    base{c.newID()},
		heading: "Attach a replica to " + clean(tenant),
		intro:   intro,
		fields: []formField{
			pickerField(lblAttachStorage, "the empty storage that becomes the replica; only storages that can be one are listed", "storage", opt.replicas, ""),
			pickerField(lblAttachPrimary, "the storage it copies; pick one of the tenant's storages that is not a replica", "storage", opt.primaries, primary),
			{label: lblAttachTier, choices: []string{"unchanged", "online", "archive"}, hint: "archive: a store that recalls objects before they are read; only for a replica"},
			{label: lblAttachDays, hint: "s3, archive tier: how many days a recalled object stays readable, 1 to 365; empty leaves it"},
			{label: lblAttachRecallTier, choices: []string{"unchanged", "standard", "bulk", "expedited"}, hint: "s3, archive tier: how fast the store brings an object back"},
		},
		verb:    "summarize",
		refusal: true,
	}
	f.cmdOf = func(f formScreen) string { return attachCommand(tenant, f) }
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		replica, prim := f.valueOf(lblAttachStorage), f.valueOf(lblAttachPrimary)
		if replica == "" || prim == "" {
			return nil, fault.New(fault.Invalid, "name the storage and its primary")
		}
		if replica == prim {
			return nil, fault.New(fault.Invalid, "a storage cannot be a replica of itself: pick another primary")
		}
		st, paths, err := replicaTierChange(replica, f.valueOf(lblAttachTier), f.valueOf(lblAttachDays), f.valueOf(lblAttachRecallTier))
		if err != nil {
			return nil, err
		}
		return summarizeAttach(c, f.id, attachSummaryMsg{tenant: tenant, replica: replica, primary: prim, st: st, paths: paths,
			cmd: attachCommand(tenant, f), tier: attachTierWords(f)}), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(attachSummaryMsg)
		if !ok {
			return nil, nil, false
		}
		f.busy = false
		return f, push(newAttachSummary(c, m), nil), true
	}
	return f
}

// containsPick says a picker's items include the word.
func containsPick(items []pickItem, word string) bool {
	for _, it := range items {
		if it.word == word {
			return true
		}
	}
	return false
}

// attachTierWords says in a line what the form sets beyond the attach.
func attachTierWords(f formScreen) string {
	var parts []string
	if t := f.valueOf(lblAttachTier); t != "" && t != "unchanged" {
		parts = append(parts, "tier "+t)
	}
	if d := f.valueOf(lblAttachDays); d != "" {
		parts = append(parts, "recalled objects stay readable "+clean(d)+" days")
	}
	if t := f.valueOf(lblAttachRecallTier); t != "" && t != "unchanged" {
		parts = append(parts, "recall tier "+t)
	}
	if len(parts) == 0 {
		return "none: the storage keeps its tier"
	}
	return strings.Join(parts, ", ")
}

// attachSummaryMsg is what an attach would do, as the program counted it just
// now: the storage chosen and the primary's weight.
type attachSummaryMsg struct {
	tenant, replica, primary, cmd, tier string
	st                                  *v1.Storage
	paths                               []string
	// counted is false when the tenant's status could not be read.
	counted                           bool
	series, instances, bytes, onOther int64
}

// summarizeAttach reads the tenant's storages, receivers and status again,
// refuses at once when the storage can no longer become a replica, and
// counts what the copy will read: the bytes the primary holds and the
// tenant's series and instances, which the primary holds unless the tenant
// has other primaries.
func summarizeAttach(c *ctx, owner int, m attachSummaryMsg) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		set, err := readChoices(ctx, cl, m.tenant, choiceWant{storages: true, receivers: true, tenantStatus: true})
		if err != nil {
			return failMsg{err}
		}
		opt := attachChoices(set, m.primary)
		if why, bad := opt.reasons[m.replica]; bad {
			return failMsg{fault.New(fault.Precondition, "storage "+m.replica+" cannot become a replica now: "+why)}
		}
		if !containsPick(opt.primaries, m.primary) {
			return failMsg{fault.New(fault.Precondition, "storage "+m.primary+" cannot be copied: it is a replica, of the archive tier, or not the tenant's")}
		}
		if !containsPick(opt.replicas, m.replica) {
			return failMsg{fault.New(fault.NotFound, "the tenant has no storage "+m.replica)}
		}
		if opt.counted {
			m.counted = true
			m.bytes = opt.used[m.primary]
			m.series, m.instances = set.status.GetCounts().GetSeries(), set.status.GetCounts().GetInstances()
			for _, st := range set.storageList {
				if st.GetReplicaOf() == "" && st.GetName() != m.primary {
					m.onOther += opt.used[st.GetName()]
				}
			}
		}
		return m
	})
}

// attachStartMsg tells the summary to make the attach.
type attachStartMsg struct{}

// attachSummaryScreen is the summary of an attach before it is made. Its three
// choices are reached by the arrows and enter: change the values goes back to
// the form, attach the replica makes it, cancel leaves; the cursor starts on
// the first, which changes nothing.
type attachSummaryScreen struct {
	detailScreen
	m    attachSummaryMsg
	msg  string
	busy bool
}

// newAttachSummary builds the summary screen of an attach.
func newAttachSummary(c *ctx, m attachSummaryMsg) screen {
	d := detailScreen{base: base{c.newID()}, heading: "Attach " + clean(m.replica) + " as a replica of " + clean(m.primary), ref: m, topic: topicReplicas, crumbText: "summary", cmd: m.cmd,
		panels: func(c *ctx, ref any) []panelSpec {
			m, _ := ref.(attachSummaryMsg)
			plan := planView{notes: []string{
				"counted by this program from the tenant's status just now; the copy itself runs on the server and counts what it finds",
				"the replica is checked empty and named by no receiver just now; the server checks again when it attaches",
				"nothing on the primary changes: the copy only reads it, and a detach later stops the copying and deletes no file",
				"the copy runs behind the reception as a job; the replicas screen shows how far it is in step",
			}}
			if m.counted {
				plan.counts = []planCount{{"Series in the tenant", m.series, ""}, {"Instances in the tenant", m.instances, ""}}
				plan.bytes, plan.hasBytes = m.bytes, true
				if m.onOther > 0 {
					plan.notes = append(plan.notes, "the tenant's other primaries hold "+output.Human(m.onOther)+" more, which this replica does not copy")
				}
			} else {
				plan.notes = append(plan.notes, "not counted: the tenant's status could not be read")
			}
			plan.heading = "What the copy reads from " + clean(m.primary)
			return []panelSpec{
				rowsPanel(c, "The attach", []pair{{"Replica", m.replica}, {"Primary", m.primary}, {"Settings", m.tier}}),
				{title: "What will be copied", wide: true, lines: func(inner int) []string { return planLines(c.st, plan, inner) }},
			}
		}}
	s := attachSummaryScreen{detailScreen: d, m: m}
	// The way back stands first, so the cursor starts on a key that changes
	// nothing: an enter pressed twice must not attach.
	s.actions = []action{
		{key: "e", help: "change the values", group: "Attach", do: func(c *ctx, _ screen, _ any) tea.Cmd { return back(false, "") }},
		{key: "s", help: "attach the replica", group: "Attach", do: func(c *ctx, _ screen, _ any) tea.Cmd {
			return func() tea.Msg { return deliverMsg{to: s.id, msg: attachStartMsg{}} }
		}},
		{key: "x", help: "cancel, attaching nothing", group: "Attach", do: func(c *ctx, _ screen, _ any) tea.Cmd {
			return func() tea.Msg { return backMsg{n: 2} }
		}},
	}
	return s
}

// update makes the attach on its own message and takes the answer.
func (s attachSummaryScreen) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case attachStartMsg:
		if s.busy {
			return s, nil
		}
		s.busy, s.msg = true, ""
		return s, attachReplica(c, s.id, s.m.tenant, s.m.replica, s.m.primary, s.m.st, s.m.paths)
	case actionDoneMsg:
		s.busy = false
		return s, backThen(2, msg.note, nil)
	case failMsg:
		s.busy = false
		s.msg = refusalLine(msg.err)
		return s, nil
	case canceledMsg:
		s.busy = false
		return s, nil
	}
	next, cmd := s.detailScreen.update(c, msg)
	if d, ok := next.(detailScreen); ok {
		s.detailScreen = d
		return s, cmd
	}
	return next, cmd
}

// view is the detail screen's, with why the last attempt was refused, or that
// it is under way, at the foot.
func (s attachSummaryScreen) view(c *ctx) []string {
	lines := s.detailScreen.view(c)
	switch {
	case s.busy:
		lines = append(lines, c.st.faint("attaching; esc cancels"))
	case s.msg != "":
		for _, l := range wrap(clean(s.msg), c.w) {
			lines = append(lines, c.st.bad(l))
		}
	}
	return lines
}
