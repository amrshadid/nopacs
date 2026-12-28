// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// This file builds the screens of a tenant's senders: the list with their
// health, one sender, the test of its peer drawn as steps, and the removal.
// Adding and changing are the flow of sender_flow.go.

// yesNoWord is a bool as a word.
func yesNoWord(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// senderActions are the keys of the senders list: add, test, change, switch on
// or off and remove, each an admin's on the tenant. Where data is sent is a
// person's choice, which the server refuses a masked key, so a masked key is
// offered none that changes a sender.
func senderActions(c *ctx, tenant string) []action {
	return allowed(c, tenant, []action{
		{key: "a", help: "add", need: v1.Role_ROLE_ADMIN, plain: true, do: func(c *ctx, _ screen, _ any) tea.Cmd { return newAddSenderFlow(c, tenant) }},
		{key: "t", help: "test", needsRow: true, need: v1.Role_ROLE_ADMIN, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			s, _ := ref.(*v1.Sender)
			ts, cmd := newSenderTest(c, tenant, s)
			return push(ts, cmd)
		}},
		{key: "e", help: "change", needsRow: true, need: v1.Role_ROLE_ADMIN, plain: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			s, _ := ref.(*v1.Sender)
			return newEditSenderFlow(c, tenant, s.GetName())
		}},
		{key: "s", help: "switch on or off", needsRow: true, need: v1.Role_ROLE_ADMIN, plain: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			s, _ := ref.(*v1.Sender)
			return push(newToggleNode(c, tenant, nodeRef{sender: s}), nil)
		}},
		{key: "d", help: "remove", needsRow: true, need: v1.Role_ROLE_ADMIN, plain: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			s, _ := ref.(*v1.Sender)
			return newRemoveSenderFlow(c, tenant, s.GetName(), 1)
		}},
	})
}

// newSenderList makes the list of a tenant's senders, with their health; it
// refreshes itself on a timer, so a peer that goes down shows without a key
// being pressed.
func newSenderList(c *ctx, tenant string) (screen, tea.Cmd) {
	l := newList(c, topicSenders, "Senders of "+clean(tenant), []column{{"NAME", 8, 40}, {"TYPE", 5, 5}, {"TO", 12, 60}, {"ENABLED", 7, 7}, {"HEALTH", 6, 60}},
		"no sender yet; \"nopacs sender create\" makes one")
	l.live = true
	l.crumbText = "senders"
	l.cmd = "nopacs sender list " + clean(tenant)
	l.paneRows, l.pane = 6, senderPane
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd { return sendersPage(c, l.id, l.gen, token, tenant) }
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		s, _ := r.ref.(*v1.Sender)
		return push(newSenderDetail(c, tenant, s), nil)
	}
	l.actions = senderActions(c, tenant)
	if len(l.actions) > 0 {
		l.empty = "no sender yet: press a to add a DICOM peer or a DICOMweb service to send to"
	}
	nl, cmd := l.start(c)
	return nl, cmd
}

// newSenderDetail makes the screen of one sender: where it sends, its limits
// and its health now, with its actions. The credential of a stow sender is
// never here: the server answers only whether one is held.
func newSenderDetail(c *ctx, tenant string, s *v1.Sender) screen {
	d := detailScreen{base: base{c.newID()}, heading: "Sender " + clean(s.GetName()), ref: s, topic: topicSenders}
	d.cmd = "nopacs sender show " + clean(tenant) + " " + clean(s.GetName())
	d.panels = func(c *ctx, ref any) []panelSpec {
		s, _ := ref.(*v1.Sender)
		return senderPanels(c, s)
	}
	d.refetch = func(c *ctx, id int, ref any) tea.Cmd {
		s, _ := ref.(*v1.Sender)
		return getSender(c, id, tenant, s.GetName())
	}
	d.actions = []action{{key: "t", help: "test", group: "Test", need: v1.Role_ROLE_ADMIN, do: func(c *ctx, _ screen, ref any) tea.Cmd {
		s, _ := ref.(*v1.Sender)
		ts, cmd := newSenderTest(c, tenant, s)
		return push(ts, cmd)
	}}, {key: "e", help: "change", group: "Change", need: v1.Role_ROLE_ADMIN, plain: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
		s, _ := ref.(*v1.Sender)
		return newEditSenderFlow(c, tenant, s.GetName())
	}}, {key: "s", help: "switch on or off", group: "Change", need: v1.Role_ROLE_ADMIN, plain: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
		s, _ := ref.(*v1.Sender)
		return push(newToggleNode(c, tenant, nodeRef{sender: s}), nil)
	}}, {key: "i", help: "allow identified", group: "Change", installation: true, plain: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
		s, _ := ref.(*v1.Sender)
		return push(newAllowIdentifiedForm(c, tenant, s), nil)
	}}, {key: "d", help: "remove", group: "Remove", need: v1.Role_ROLE_ADMIN, plain: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
		s, _ := ref.(*v1.Sender)
		return newRemoveSenderFlow(c, tenant, s.GetName(), 2)
	}}}
	d.actions = allowed(c, tenant, d.actions)
	return d
}

// newSenderTest makes the screen that tries a sender's peer and shows each
// step, then what was found in plain words. A step that fails is a result, not
// an error: the screen says which and why.
func newSenderTest(c *ctx, tenant string, s *v1.Sender) (screen, tea.Cmd) {
	dimse := s.GetDimse() != nil
	d := detailScreen{base: base{c.newID()}, heading: "Test of sender " + clean(s.GetName()), ref: senderTest{res: &v1.TestSenderResponse{}, dimse: dimse}, loading: true, topic: topicSenders}
	d.cmd = "nopacs sender test " + clean(tenant) + " " + clean(s.GetName())
	d.panels = func(c *ctx, ref any) []panelSpec {
		t, _ := ref.(senderTest)
		return senderTestPanels(c, t)
	}
	d.refetch = func(c *ctx, id int, _ any) tea.Cmd { return testSender(c, id, tenant, s.GetName(), dimse) }
	return d, d.refetch(c, d.id, nil)
}

// senderTestPanels are the steps of a sender's test, each with its outcome and
// how long it took, then what was found in a sentence.
func senderTestPanels(c *ctx, t senderTest) []panelSpec {
	var ps []pair
	for _, r := range t.res.GetResults() {
		v := output.SenderTestOutcome(r.GetOutcome())
		if r.GetDuration() != nil {
			v += ", " + r.GetDuration().AsDuration().Round(time.Millisecond).String()
		}
		if r.GetFault() != v1.SenderFault_SENDER_FAULT_UNSPECIFIED {
			v += ", " + output.SenderFault(r.GetFault())
		}
		if r.GetDetail() != "" {
			v += ": " + r.GetDetail()
		}
		ps = append(ps, pair{output.UpperFirst(output.SenderTestStep(r.GetStep())), withDot(v)})
	}
	if len(ps) == 0 {
		return []panelSpec{rowsPanel(c, "Steps", []pair{{"Test", "waiting for the peer"}})}
	}
	return []panelSpec{
		rowsPanel(c, "Steps", ps),
		rowsPanel(c, "Found", []pair{{"Found", output.SenderTestSummary(t.res.GetResults(), t.dimse)}}),
	}
}

// senderDeleteCommand is the command that removes a sender.
func senderDeleteCommand(tenant, name string, cancelJobs bool) string {
	cmd := "nopacs sender delete " + clean(tenant) + " " + clean(name) + " --yes"
	if cancelJobs {
		cmd += " --cancel-jobs"
	}
	return cmd
}

// newRemoveSenderFlow reads the tenant's receivers, then opens the form that
// removes a sender, listing the receivers that forward to it, which the server
// refuses to leave without it. pop is how many screens the removal leaves.
func newRemoveSenderFlow(c *ctx, tenant, name string, pop int) tea.Cmd {
	return withChoices(c, tenant, "Remove sender "+clean(name), senderDeleteCommand(tenant, name, false), choiceWant{receivers: true},
		func(c *ctx, set choiceSet) screen {
			var uses []string
			for _, r := range set.receiverList {
				for _, f := range r.GetForwardTo() {
					if f == name {
						uses = append(uses, "receiver "+clean(r.GetName())+" forwards to it")
					}
				}
			}
			return removeSenderForm(c, tenant, name, pop, uses)
		})
}

// removeSenderForm is the confirmation: what removing does and what names the
// sender, with the choice to cancel the jobs that are queued or running, which
// the server otherwise refuses to leave without their sender.
func removeSenderForm(c *ctx, tenant, name string, pop int, uses []string) screen {
	intro := []string{
		"This removes the sender and its sealed credential. Its ended jobs stay. The server refuses it while a receiver forwards to it, a routing rule names it or a job of it is queued or running, unless you choose to cancel its jobs below.",
	}
	if len(uses) > 0 {
		intro = append(intro, strings.Join(uses, "; ")+": the server refuses until each is changed. (Counted here from the tenant's receivers; rules and jobs the server checks itself.)")
	} else {
		intro = append(intro, "No receiver forwards to it. (Counted here from the tenant's receivers; rules and jobs the server checks itself.)")
	}
	f := formScreen{
		base:     base{c.newID()},
		heading:  "Remove sender " + clean(name),
		intro:    intro,
		fields:   []formField{{label: "Type the name", hint: name}, {label: "Cancel its jobs", choices: []string{"no", "yes"}, hint: "yes: cancel the jobs to it that are queued or running, in the same step"}},
		want:     name,
		confirms: true,
		verb:     "remove",
		pop:      pop,
		refusal:  true,
		topic:    topicSenders,
	}
	f.cmdOf = func(f formScreen) string { return senderDeleteCommand(tenant, name, f.value(1) == "yes") }
	cl := c.client
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		cancel := f.value(1) == "yes"
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "sender delete", func(ctx context.Context) (*v1.DeleteSenderResponse, error) {
				return cl.Senders.DeleteSender(ctx, &v1.DeleteSenderRequest{Tenant: tenant, Name: name, CancelJobs: cancel})
			})
			return answer(res, err, func(r *v1.DeleteSenderResponse) tea.Msg {
				note := "sender " + clean(name) + " removed"
				if n := r.GetJobsCanceled(); n > 0 {
					note += "; " + plural(int(n), "job") + " canceled"
				}
				return actionDoneMsg{note: note + "; undo: nopacs sender create " + clean(tenant) + " " + clean(name) + " with the settings it had"}
			})
		}), nil
	}
	return f
}
