// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
)

// This file is the screens of one node of a tenant: its panels, its keys
// (try, query, retrieve, change, remove) and the screen that tries it.

// getNode reads a node again.
func getNode(c *ctx, owner int, tenant, name string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "node show", func(ctx context.Context) (*v1.GetNodeResponse, error) {
			return cl.Nodes.GetNode(ctx, &v1.GetNodeRequest{Tenant: tenant, Name: name})
		})
		return answer(res, err, func(r *v1.GetNodeResponse) tea.Msg { return detailMsg{ref: r.GetNode()} })
	})
}

// nodeActions are the keys that act on a node, on its screen: try it
// (operator), ask it and pull from it (operator, and never a masked key, since
// what it answers are original values), change it and remove it (admin, never
// a masked key, since where data comes from and lands is a person's choice).
// leave is how many screens a removal leaves.
func nodeActions(c *ctx, tenant string, node func(ref any) *v1.Node, leave int) []action {
	return allowed(c, tenant, []action{
		{key: "t", help: "try", group: "Test", need: v1.Role_ROLE_OPERATOR, needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			s, cmd := newNodeEcho(c, tenant, node(ref))
			return push(s, cmd)
		}},
		{key: "Q", help: "query", group: "Pull", need: v1.Role_ROLE_OPERATOR, plain: true, needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			return newQueryFlow(c, tenant, node(ref).GetName())
		}},
		{key: "R", help: "retrieve", group: "Pull", need: v1.Role_ROLE_OPERATOR, plain: true, needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			return newRetrieveFlow(c, tenant, node(ref).GetName(), nil)
		}},
		{key: "e", help: "change", group: "Change", need: v1.Role_ROLE_ADMIN, plain: true, needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			return newEditNodeFlow(c, tenant, node(ref).GetName())
		}},
		{key: "d", help: "remove", group: "Remove", need: v1.Role_ROLE_ADMIN, plain: true, needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			return push(newRemoveNode(c, tenant, node(ref).GetName(), leave), nil)
		}},
	})
}

// newNodeDetail makes the screen of one node: where it is, how its studies are
// asked for and pulled, the receiver they land through, its limits, the result
// of its last try and the warnings the server gave when the node was written.
// The credential of a DICOMweb node is never here: the server answers only
// whether one is held.
func newNodeDetail(c *ctx, tenant string, n *v1.Node, warnings []string) screen {
	d := detailScreen{base: base{c.newID()}, heading: "Node " + clean(n.GetName()), ref: n, topic: topicNodes}
	d.crumbText = "node " + clean(n.GetName())
	d.cmd = "nopacs node show " + clean(tenant) + " " + clean(n.GetName())
	d.panels = func(c *ctx, ref any) []panelSpec {
		n, _ := ref.(*v1.Node)
		return nodePanels(c, tenant, n, warnings)
	}
	d.refetch = func(c *ctx, id int, ref any) tea.Cmd {
		n, _ := ref.(*v1.Node)
		return getNode(c, id, tenant, n.GetName())
	}
	d.actions = nodeActions(c, tenant, func(ref any) *v1.Node { n, _ := ref.(*v1.Node); return n }, 2)
	return d
}

// pullNodePane says under the nodes table what the selected node is for: where
// it is, how its studies come in and through which receiver, what its last try
// found, and which keys use it.
func pullNodePane(c *ctx, l listScreen, tenant string, n *v1.Node) []string {
	e, tried := c.echoes.get(tenant, n.GetName())
	return paneCard(c, l.paneRoom(c), n.GetName(), []pair{
		{"Pulls from", nodeKindWord(n) + " node at " + nodeAddress(n)},
		{"Retrieve by", nodeMethodLong(n)},
		{"Lands through", "receiver " + n.GetReceiver()},
		{"Last try", echoWords(e, tried)},
		{"Next", "tab, then query asks it which studies it holds and retrieve pulls studies in; t tries it, enter shows its settings"},
	})
}

// nodeEchoMsg is the answer of a try of a node.
type nodeEchoMsg struct{ echo nodeEcho }

// nodeEchoScreen is the screen that tries a node. Leaving it tells the screen
// under it to read its rows again, which show the result as a dot.
type nodeEchoScreen struct {
	detailScreen
	tenant, name string
}

// newNodeEcho makes the screen that tries a node, and sends the try: a DICOM
// node is sent a C-ECHO, a DICOMweb node is asked a search for one study. A
// node that does not answer is a result, not an error: the screen says so in
// the server's words.
func newNodeEcho(c *ctx, tenant string, n *v1.Node) (screen, tea.Cmd) {
	d := detailScreen{base: base{c.newID()}, heading: "Try of node " + clean(n.GetName()), ref: (*nodeEcho)(nil), topic: topicNodes, loading: true}
	d.crumbText = "try"
	d.cmd = "nopacs node echo " + clean(tenant) + " " + clean(n.GetName())
	d.panels = func(c *ctx, ref any) []panelSpec {
		e, _ := ref.(*nodeEcho)
		return echoPanels(c, n, e)
	}
	s := nodeEchoScreen{detailScreen: d, tenant: tenant, name: n.GetName()}
	cl := c.client
	return s, c.call(s.id, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "node echo", func(ctx context.Context) (*v1.EchoNodeResponse, error) {
			return cl.Nodes.EchoNode(ctx, &v1.EchoNodeRequest{Tenant: tenant, Name: n.GetName()})
		})
		return answer(res, err, func(r *v1.EchoNodeResponse) tea.Msg { return nodeEchoMsg{echo: echoOf(r, c.now())} })
	})
}

// update keeps the result of the try and asks the list under it to read its
// rows again when the screen is left.
func (s nodeEchoScreen) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case nodeEchoMsg:
		c.echoes.set(s.tenant, s.name, msg.echo)
		e := msg.echo
		s.ref, s.loading = &e, false
		return s, nil
	case tea.KeyPressMsg:
		if msg.String() == "esc" {
			return s, back(true, "")
		}
	}
	next, cmd := s.detailScreen.update(c, msg)
	if d, ok := next.(detailScreen); ok {
		s.detailScreen = d
		return s, cmd
	}
	return next, cmd
}
