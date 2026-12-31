// SPDX-License-Identifier: Apache-2.0

package tui

import (
	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// This file builds the screens of a tenant's receivers: the list with their
// health, and one receiver with its keys to its routes and rule sets.

// newReceiverList makes the list of a tenant's receivers, with their
// health.
func newReceiverList(c *ctx, tenant string) (screen, tea.Cmd) {
	l := newList(c, topicReceivers, "Receivers of "+clean(tenant), []column{{"NAME", 8, 40}, {"PORT", 5, 5}, {"AE TITLE", 8, 16}, {"STORAGE", 8, 40}, {"HEALTH", 6, 60}},
		"no receiver yet; a adds one (nopacs receiver create)")
	l.live = true
	l.crumbText = "receivers"
	l.cmd = "nopacs receiver list " + clean(tenant)
	l.paneRows, l.pane = 8, receiverPane
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd { return receiversPage(c, l.id, l.gen, token, tenant) }
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		rc, _ := r.ref.(*v1.Receiver)
		return push(newReceiverDetail(c, tenant, rc))
	}
	l.actions = allowed(c, tenant, []action{{key: "a", help: "add", need: v1.Role_ROLE_ADMIN, plain: true, do: func(c *ctx, _ screen, _ any) tea.Cmd {
		return newAddReceiverFlow(c, tenant)
	}}, {key: "e", help: "change", needsRow: true, need: v1.Role_ROLE_ADMIN, do: func(c *ctx, _ screen, ref any) tea.Cmd {
		rc, _ := ref.(*v1.Receiver)
		return newEditReceiverFlow(c, tenant, rc)
	}}, {key: "d", help: "remove", needsRow: true, need: v1.Role_ROLE_ADMIN, do: func(c *ctx, _ screen, ref any) tea.Cmd {
		rc, _ := ref.(*v1.Receiver)
		return newDeleteReceiverFlow(c, tenant, rc, 1)
	}}})
	nl, cmd := l.start(c)
	return nl, cmd
}

// newReceiverDetail makes the screen of one receiver: its settings, who may
// send to it and its health, with keys to its routes and the versions of its
// rule set. A DICOM receiver's screen also follows the tenant's
// Query/Retrieve refusals from now on and counts this receiver's by caller.
func newReceiverDetail(c *ctx, tenant string, rc *v1.Receiver) (screen, tea.Cmd) {
	seen, recent, beside := &qrRefusals{}, &recentEvents{}, &receiversMsg{}
	d := detailScreen{base: base{c.newID()}, heading: "Receiver " + clean(rc.GetName()), ref: rc, panels: func(c *ctx, ref any) []panelSpec {
		rc, _ := ref.(*v1.Receiver)
		return receiverPanels(c, tenant, rc, seen, recent, output.PortSharers(rc, beside.all))
	}}
	d.topic = topicReceivers
	d.purpose = placePurposes["tenant/receiver"]
	d.cmd = "nopacs receiver show " + clean(tenant) + " " + clean(rc.GetName())
	d.refetch = func(c *ctx, id int, ref any) tea.Cmd {
		rc, _ := ref.(*v1.Receiver)
		return getReceiver(c, id, tenant, rc.GetName())
	}
	d.actions = []action{{key: "r", help: "routes", group: "Routing", do: func(c *ctx, _ screen, ref any) tea.Cmd {
		rc, _ := ref.(*v1.Receiver)
		s, cmd := newRouteList(c, tenant, rc.GetName())
		return push(s, cmd)
	}}, {key: "v", help: "versions", group: "Routing", do: func(c *ctx, _ screen, ref any) tea.Cmd {
		rc, _ := ref.(*v1.Receiver)
		s, cmd := newRuleSetList(c, tenant, rc.GetName())
		return push(s, cmd)
	}}, {key: "e", help: "change", group: "Change", need: v1.Role_ROLE_ADMIN, do: func(c *ctx, _ screen, ref any) tea.Cmd {
		rc, _ := ref.(*v1.Receiver)
		return newEditReceiverFlow(c, tenant, rc)
	}}, {key: "I", help: "import files", group: "Routing", need: v1.Role_ROLE_OPERATOR, do: func(c *ctx, _ screen, ref any) tea.Cmd {
		rc, _ := ref.(*v1.Receiver)
		if rc.GetImporter() == nil {
			return say("only an import receiver reads a folder: this one receives from a caller")
		}
		return newImportFlow(c, tenant, rc.GetName())
	}}, {key: "t", help: "try a profile", group: "Change", need: v1.Role_ROLE_ADMIN, plain: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
		rc, _ := ref.(*v1.Receiver)
		return newReceiverTrialFlow(c, tenant, rc)
	}}, {key: "n", help: "naming of labels", group: "Change", do: func(c *ctx, _ screen, ref any) tea.Cmd {
		rc, _ := ref.(*v1.Receiver)
		return newNamingFlow(c, tenant, rc)
	}}, {key: "s", help: "switch on or off", group: "Change", need: v1.Role_ROLE_ADMIN, do: func(c *ctx, _ screen, ref any) tea.Cmd {
		rc, _ := ref.(*v1.Receiver)
		return push(newToggleNode(c, tenant, nodeRef{receiver: rc}), nil)
	}}, {key: "d", help: "remove", group: "Change", need: v1.Role_ROLE_ADMIN, do: func(c *ctx, _ screen, ref any) tea.Cmd {
		rc, _ := ref.(*v1.Receiver)
		return newDeleteReceiverFlow(c, tenant, rc, 2)
	}}}
	if rc.GetDimse() != nil {
		d.actions = append(d.actions, blockActionsOf(tenant)...)
	}
	d.actions = allowed(c, tenant, d.actions)
	if rc.GetDimse() == nil {
		return d, nil
	}
	s := receiverScreen{detailScreen: d, tenant: tenant, name: rc.GetName(), seen: seen, recent: recent, beside: beside, following: true}
	return s, tea.Batch(followQRRefusals(c, s.id, tenant, ""), readBeside(c, s.id, tenant))
}
