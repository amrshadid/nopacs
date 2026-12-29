// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// transferAction is the key of a catalog list that opens the transfer form for
// the row under the cursor; ref says the patient, then the study when it
// applies.
func transferAction(tenant string, ref func(any) []string) action {
	return action{key: "T", help: "transfer", needsRow: true, plain: true, do: func(c *ctx, _ screen, r any) tea.Cmd {
		return newTransferFlow(c, tenant, strings.Join(ref(r), "/"))
	}}
}

// newTransferList makes the list of a tenant's transfers, newest first; a
// transfer opens on its steps and outcomes, and n starts one.
func newTransferList(c *ctx, tenant string) (screen, tea.Cmd) {
	l := newList(c, topicTransfers, "Transfers of "+clean(tenant), []column{{"ID", 8, 26}, {"TRANSFERS", 8, 40}, {"MODE", 4, 4}, {"TO", 6, 40}, {"STATE", 5, 8},
		{"STEP", 4, 10}, {"CONFIRMED", 9, 14}, {"MADE", 8, 19}},
		"no transfer yet; tab, then new, copies or moves a patient or a study into another tenant")
	l.live = true
	l.crumbText = "transfers"
	l.cmd = "nopacs transfer list " + clean(tenant)
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd { return transfersPage(c, l.id, l.gen, token, tenant) }
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		t, _ := r.ref.(*v1.Transfer)
		return push(newTransferDetail(c, tenant, t), nil)
	}
	if c.acc.onTenantPlain(tenant, v1.Role_ROLE_ADMIN) {
		l.actions = []action{{key: "n", help: "new", do: func(c *ctx, _ screen, _ any) tea.Cmd { return newTransferFlow(c, tenant, "") }}}
	}
	nl, cmd := l.start(c)
	return nl, cmd
}

// newTransferDetail makes the screen of one transfer: where it goes, the step
// it has reached and how many instances are confirmed, copied, not yet copied
// and failed; r reads it again.
func newTransferDetail(c *ctx, tenant string, t *v1.Transfer) screen {
	d := detailScreen{base: base{c.newID()}, heading: "Transfer " + clean(t.GetJob().GetId()), ref: t, topic: topicTransfers, panels: func(c *ctx, ref any) []panelSpec {
		t, _ := ref.(*v1.Transfer)
		return transferPanels(c, t)
	}}
	d.refetch = func(c *ctx, id int, ref any) tea.Cmd {
		t, _ := ref.(*v1.Transfer)
		return getTransfer(c, id, tenant, t.GetJob().GetId())
	}
	d.actions = []action{
		{key: "r", help: "refresh", group: "Keys", do: func(c *ctx, self screen, ref any) tea.Cmd {
			t, _ := ref.(*v1.Transfer)
			return getTransfer(c, self.sid(), tenant, t.GetJob().GetId())
		}},
		{key: "w", help: "job", group: "Open", need: v1.Role_ROLE_OPERATOR, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			t, _ := ref.(*v1.Transfer)
			s, cmd := newJobDetail(c, tenant, t.GetJob().GetId())
			return push(s, cmd)
		}},
	}
	d.actions = allowed(c, tenant, d.actions)
	return d
}

// The labels of the transfer form's fields.
const (
	lblTransferSource = "Source"
	lblTransferTo     = "To tenant"
	lblTransferVia    = "Via receiver"
)

// newTransferFlow reads the tenants the caller may transfer into, then opens
// the form for the patient or study in source.
func newTransferFlow(c *ctx, tenant, source string) tea.Cmd {
	want := choiceWant{tenantsFor: v1.Role_ROLE_WRITER, resolveMarks: true}
	return withChoices(c, tenant, "Transfer data out of "+clean(tenant), "nopacs transfer create "+clean(tenant)+" SOURCE --to TENANT --reason TEXT [--move]", want, func(c *ctx, set choiceSet) screen {
		return newTransferForm(c, tenant, source, set, false)
	})
}

// newSelectionTransfer opens the transfer of the tenant's selection, one
// transfer for each reference. A transfer names a patient or a study, so a
// selection that names a series or an instance, or leaves a part out, is
// refused here with what to do, rather than moved as something it is not. A
// selection that leaves a study out of a patient is written as the studies
// that remain.
func newSelectionTransfer(c *ctx, tenant string) tea.Cmd {
	refs := c.marked.marked(tenant)
	switch {
	case len(refs) == 0:
		return say("nothing is selected: space marks a row of the catalog")
	case slices.ContainsFunc(c.marked.excludedRefs(tenant), func(r string) bool { return strings.Count(r, "/") > 1 }):
		return say("the selection leaves a series or an instance out, which a transfer cannot say: take it again (d on the selection), or leave out a whole study")
	}
	for _, r := range refs {
		if strings.Count(r, "/") > 1 {
			return say(clean(r) + " is a series or an instance: a transfer takes a patient or patient/study (d takes it out of the selection)")
		}
	}
	want := choiceWant{tenantsFor: v1.Role_ROLE_WRITER, resolveMarks: true}
	return withChoices(c, tenant, "Transfer the selection of "+clean(tenant), "nopacs transfer create "+clean(tenant)+" SOURCE --to TENANT --reason TEXT [--move]", want, func(c *ctx, set choiceSet) screen {
		return newTransferForm(c, tenant, "", set, true)
	})
}

// transferTenants are the tenants the form offers to transfer into: those the
// caller may write, never the source itself.
func transferTenants(tenant string, set choiceSet) []pickItem {
	var out []pickItem
	for _, t := range set.picks[pickTenant] {
		if t.word != tenant {
			out = append(out, t)
		}
	}
	return out
}

// newTransferForm asks which patient or study goes to which tenant, and
// whether it is copied or moved; the tenant is picked from those the caller
// may write, and the receiver from the target's receivers of type job, read
// again when the tenant changes. With fromSelection the sources are the
// selection's. Its answer is the preview of the transfer.
func newTransferForm(c *ctx, tenant, source string, set choiceSet, fromSelection bool) screen {
	to := pickerField(lblTransferTo, "the tenant to transfer into: those you may write", "tenant", transferTenants(tenant, set), "")
	to.pick.cut = set.cut[pickTenant]
	via := pickerField(lblTransferVia, "optional: the target's receiver of type job; its only enabled one when none is picked", "receiver", nil, "")
	via.pick.parent, via.pick.read = lblTransferTo, jobReceiversOf
	fields := []formField{to, via,
		{label: "Reason", hint: "why, kept with the job and with a move's delete"},
		{label: "Move", choices: []string{"no", "yes"}, hint: "yes: delete the source once every instance is confirmed in the target"},
	}
	if !fromSelection {
		fields = append([]formField{filled(lblTransferSource, "patient or patient/study", source)}, fields...)
		if others := othersMarked(c, tenant, source); others > 0 {
			fields = append(fields, markedChoice(others, "one transfer each, patients and studies only"))
		}
	}
	f := formScreen{
		base:    base{c.newID()},
		heading: "Transfer data out of " + clean(tenant),
		intro: []string{
			"The archived bytes of a patient, or one study of it, are handed to a receiver of type job of another tenant, so its own routing, profile and checks apply.",
			"A copy leaves the source as it is. A move deletes the source, as an ordinary delete, once every instance is confirmed in the target.",
			"Needs admin on this tenant and writer on the target; never a masked key.",
		},
		fields:  fields,
		verb:    "preview",
		pop:     1,
		refusal: true,
		topic:   topicTransfers,
	}
	if fromSelection {
		f.heading = "Transfer the selection of " + clean(tenant)
	}
	sourcesOf := func(f formScreen) []string {
		if fromSelection {
			return c.marked.marked(tenant)
		}
		var sources []string
		if v := f.valueOf(lblTransferSource); v != "" {
			sources = append(sources, v)
		}
		if f.index(lblMarkedToo) >= 0 && markedWanted(f) {
			for _, m := range c.marked.marked(tenant) {
				if m != f.valueOf(lblTransferSource) {
					sources = append(sources, m)
				}
			}
		}
		return sources
	}
	f.cmdOf = func(f formScreen) string {
		cmd := "nopacs transfer create " + clean(tenant) + " " + clean(orWords(strings.Join(sourcesOf(f)[:min(len(sourcesOf(f)), 1)], ""), "SOURCE")) +
			" --to " + clean(orWords(f.valueOf(lblTransferTo), "TENANT"))
		if v := f.valueOf(lblTransferVia); v != "" {
			cmd += " --receiver " + clean(v)
		}
		cmd += " --reason " + clean(orWords(f.valueOf("Reason"), "TEXT"))
		if f.valueOf("Move") == "yes" {
			cmd += " --move"
		}
		if n := len(sourcesOf(f)); n > 1 {
			cmd += "   (once for each of " + plural(n, "source") + ")"
		}
		return cmd
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		if f.valueOf(lblTransferTo) == "" {
			return nil, fault.New(fault.Invalid, "pick the tenant to transfer into: enter on it opens the list")
		}
		if f.valueOf("Reason") == "" {
			return nil, fault.New(fault.Invalid, "say why the data is transferred")
		}
		sources := sourcesOf(f)
		if len(sources) == 0 {
			return nil, fault.New(fault.Invalid, "name a patient or study, or choose the marked rows")
		}
		var reqs []*v1.CreateTransferRequest
		for _, src := range sources {
			parts := strings.Split(src, "/")
			if len(parts) > 2 {
				return nil, fault.New(fault.Invalid, clean(src)+" is a series: a transfer takes a patient or patient/study; unmark it or type a shorter one")
			}
			for _, p := range parts {
				if _, err := labelOf(p, "the label"); err != nil {
					return nil, err
				}
			}
			req := &v1.CreateTransferRequest{Tenant: tenant, PatientLabel: parts[0], TargetTenant: f.valueOf(lblTransferTo), Receiver: f.valueOf(lblTransferVia),
				Reason: f.valueOf("Reason"), Move: f.valueOf("Move") == "yes"}
			if len(parts) > 1 {
				req.StudyLabel = parts[1]
			}
			reqs = append(reqs, req)
		}
		if len(reqs) > 1 {
			return previewTransfers(c, f.id, reqs), nil
		}
		return previewTransfer(c, f.id, reqs[0]), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		switch m := msg.(type) {
		case transferPreviewMsg:
			return newTransferPreview(c, m), nil, true
		case transferBatchPreviewMsg:
			return newTransferBatchPreview(c, m), nil, true
		}
		return nil, nil, false
	}
	return f
}

// newTransferPreview shows what a transfer would cover, with the key that goes
// on to the confirmation.
func newTransferPreview(c *ctx, m transferPreviewMsg) screen {
	d := detailScreen{base: base{c.newID()}, heading: "Transfer " + clean(transferTargetWord(m.req)) + " to " + clean(m.req.GetTargetTenant()), ref: m, panels: transferPreviewPanels}
	d.actions = []action{{key: "c", help: "confirm", do: func(c *ctx, _ screen, _ any) tea.Cmd { return push(newTransferConfirm(c, m), nil) }}}
	return d
}

// newTransferConfirm starts the transfer: a copy on a word, a move, which
// deletes the source, on the source tenant's name typed.
func newTransferConfirm(c *ctx, m transferPreviewMsg) screen {
	tenant := m.req.GetTenant()
	f := formScreen{
		base:    base{c.newID()},
		heading: "Transfer " + clean(transferTargetWord(m.req)) + " to " + clean(m.req.GetTargetTenant()),
		pop:     2,
		verb:    "start",
		refusal: true,
	}
	if m.req.GetMove() {
		f.intro = []string{
			"This moves " + itoa(m.prev.GetInstances()) + " instances into " + clean(m.req.GetTargetTenant()) + " and deletes them from " + clean(tenant) + " once each is confirmed there.",
			"A hold or a retention rule that stops the delete ends the job partial, and the copy stays.",
		}
		f.fields, f.want, f.confirms = []formField{{label: "Type the tenant", hint: tenant}}, tenant, true
		f.verb = "move"
	} else {
		f.intro = []string{"This copies " + itoa(m.prev.GetInstances()) + " instances into " + clean(m.req.GetTargetTenant()) + ". The source is left as it is."}
		f.fields = []formField{{label: "Start the copy", choices: []string{"no", "yes"}}}
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		if !m.req.GetMove() && f.value(0) != "yes" {
			return nil, fault.New(fault.Invalid, "choose yes to start the copy")
		}
		return startTransfer(c, f.id, m.req), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		started, ok := msg.(transferStartedMsg)
		if !ok {
			return nil, nil, false
		}
		note := "transfer " + started.t.GetJob().GetId() + " is " + transferWord(started.t.GetStep()) + ": " + itoa(m.prev.GetInstances()) + " instances to " + started.t.GetTargetTenant()
		return f, backThen(f.pop, note, push(newTransferDetail(c, tenant, started.t), nil)), true
	}
	return f
}

// transferPanels are the panels of a transfer: its instances confirmed in the
// target as a bar, where it goes and the step it has reached, and its timing.
func transferPanels(c *ctx, t *v1.Transfer) []panelSpec {
	j, n, it := t.GetJob(), t.GetJob().GetCounts(), t.GetItems()
	total := it.GetConfirmed() + it.GetCopied() + it.GetListed() + it.GetFailed()
	progress := func(inner int) []string {
		return measureRows(c, []meter{{"Confirmed", percentBar(it.GetConfirmed(), total, barCells),
			num(it.GetConfirmed()) + " of " + num(total) + " instances found in the target", toneNone}},
			[]pair{{"Copied", num(it.GetCopied()) + " not yet found"}, {"Waiting", num(it.GetListed()) + " not yet copied"}, {"Failed", num(it.GetFailed())},
				{"Size", output.Human(n.GetBytes())}}, inner)
	}
	source := ""
	if t.GetMove() {
		source = orWords(t.GetDeleteCorrectionId(), "deleted once every instance is confirmed")
	}
	return []panelSpec{
		{title: "Progress", lines: progress},
		rowsPanel(c, "Transfer", []pair{{"What", transferWhat(t)}, {"As a", transferMode(t.GetMove())}, {"To tenant", t.GetTargetTenant()},
			{"Through", t.GetReceiver()}, {"Source", source}, {"Topics", transferTopics}, {"Snapshots", transferDatasets}}),
		rowsPanel(c, "State", []pair{{"State", output.JobState(j.GetState())}, {"Step", transferWord(t.GetStep())}, {"Reason", t.GetReason()},
			{"Ended because", j.GetReason()}}),
		rowsPanel(c, "Timing", append(jobTimingPairs(c, j), pair{"Made by", makerWords(j.GetCreatedByKeyId(), output.ForwardMaker(j.GetSend()))})),
	}
}
