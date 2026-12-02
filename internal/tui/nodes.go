package tui

import (
	"context"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// nodeRef is what a row of the nodes list stands for: a receiver, a DICOM node
// that may send in, a sender, one it sends out to, or a node, an archive it
// queries and pulls studies in from.
type nodeRef struct {
	receiver *v1.Receiver
	sender   *v1.Sender
	node     *v1.Node
}

// name is the node's name.
func (n nodeRef) name() string {
	switch {
	case n.receiver != nil:
		return n.receiver.GetName()
	case n.node != nil:
		return n.node.GetName()
	}
	return n.sender.GetName()
}

// enabled says whether the node is switched on; a node to query has no switch.
func (n nodeRef) enabled() bool {
	switch {
	case n.receiver != nil:
		return n.receiver.GetEnabled()
	case n.node != nil:
		return true
	}
	return n.sender.GetEnabled()
}

// nodeHealth words a node's health: "disabled" for one switched off, since that
// is the fact a person acts on, and the receiver's or sender's own words
// otherwise.
func nodeHealth(n nodeRef) string {
	switch {
	case !n.enabled():
		return "disabled"
	case n.receiver != nil:
		return output.ReceiverHealth(n.receiver.GetHealth())
	case n.node != nil:
		return "not tried"
	}
	return output.SenderHealth(n.sender.GetHealth())
}

// nodeRow is the cells of one node: its direction, name, AE title, address,
// health and when it last did something.
func nodeRow(n nodeRef, loc *time.Location) row {
	var way, aet, addr, act string
	switch {
	case n.receiver != nil:
		rc := n.receiver
		way, aet, addr = "in", "-", "-"
		switch {
		case rc.GetDimse() != nil:
			aet = rc.GetDimse().GetAeTitle()
			addr = ":" + itoa(int64(rc.GetDimse().GetPort()))
			if b := rc.GetDimse().GetBindAddress(); b != "" {
				addr = b + addr
			}
		case rc.GetStow() != nil:
			addr = "DICOMweb (STOW-RS)"
		case rc.GetImporter() != nil:
			addr = "import from " + rc.GetImporter().GetRoot()
		}
		act = "-"
		if t := rc.GetHealth().GetSince(); t != nil {
			act = "since " + listDate(t, loc, "-")
		}
	default:
		s := n.sender
		way, aet, addr = "out", "-", output.SenderWhere(s)
		if d := s.GetDimse(); d != nil {
			aet = d.GetCalledAeTitle()
			addr = d.GetHost() + ":" + itoa(int64(d.GetPort()))
		}
		act = "never sent"
		if t := s.GetHealth().GetLastSuccessTime(); t != nil {
			act = "sent " + listDate(t, loc, "-")
		}
	}
	return row{cells: []string{way, n.name(), aet, addr, nodeHealth(n), act}, ref: n}
}

// nodePages is how many pages of receivers, and of senders, the nodes list
// follows: a tenant with more than nodePages times a page of either is shown
// the first of them and told there are more, so one screen never makes
// unbounded calls.
const nodePages = 10

// nodesPage reads a tenant's receivers and senders together, as one table,
// following each list's pages up to nodePages.
func nodesPage(c *ctx, owner, gen int, tenant string) tea.Cmd {
	cl, loc, book := c.client, c.loc, &c.echoes
	return c.call(owner, func(ctx context.Context) tea.Msg {
		var rows []row
		token := ""
		for range nodePages {
			rs, err := client.Call(ctx, cl, "receiver list", func(ctx context.Context) (*v1.ListReceiversResponse, error) {
				return cl.Receivers.ListReceivers(ctx, &v1.ListReceiversRequest{Tenant: tenant, PageSize: pageSize, PageToken: token})
			})
			if err != nil {
				return failMsg{err}
			}
			for _, r := range rs.GetReceivers() {
				rows = append(rows, nodeRow(nodeRef{receiver: r}, loc))
			}
			if token = rs.GetNextPageToken(); token == "" {
				break
			}
		}
		capped := token != ""
		token = ""
		for range nodePages {
			ss, err := client.Call(ctx, cl, "sender list", func(ctx context.Context) (*v1.ListSendersResponse, error) {
				return cl.Senders.ListSenders(ctx, &v1.ListSendersRequest{Tenant: tenant, PageSize: pageSize, PageToken: token})
			})
			if err != nil {
				return failMsg{err}
			}
			for _, s := range ss.GetSenders() {
				rows = append(rows, nodeRow(nodeRef{sender: s}, loc))
			}
			if token = ss.GetNextPageToken(); token == "" {
				break
			}
		}
		capped = capped || token != ""
		token = ""
		for range nodePages {
			ns, err := client.Call(ctx, cl, "node list", func(ctx context.Context) (*v1.ListNodesResponse, error) {
				return cl.Nodes.ListNodes(ctx, &v1.ListNodesRequest{Tenant: tenant, PageSize: pageSize, PageToken: token})
			})
			if err != nil {
				return failMsg{err}
			}
			for _, n := range ns.GetNodes() {
				rows = append(rows, row{cells: nodeCellsFrom(book, tenant, n), ref: nodeRef{node: n}})
			}
			if token = ns.GetNextPageToken(); token == "" {
				break
			}
		}
		return pageMsg{gen: gen, rows: rows, whole: true, capped: capped || token != ""}
	})
}

// nodePane says under the table what the selected node is for: for a receiver
// who may send to it, for a sender where it sends, for a node what it is asked
// and pulled through, and what to do when it is not up.
func nodePane(c *ctx, l listScreen, sel *row, tenant string) []string {
	if sel == nil {
		return nil
	}
	n, _ := sel.ref.(nodeRef)
	if n.node != nil {
		return pullNodePane(c, l, tenant, n.node)
	}
	// The receivers' and senders' own panes read the receiver or sender itself.
	inner := row{cells: sel.cells}
	if n.receiver != nil {
		inner.ref = n.receiver
	} else {
		inner.ref = n.sender
	}
	if !n.enabled() {
		kind := "receiver"
		if n.sender != nil {
			kind = "sender"
		}
		return paneCard(c, l.paneRoom(c), n.name(), []pair{{"State", "disabled: this " + kind + " is switched off"},
			{"Where", output.Dash(nodeWhere(n))},
			{"Next", "press e to switch it on, after which t tries it or enter shows its settings"}})
	}
	if n.receiver != nil {
		return receiverPane(c, l, &inner)
	}
	return senderPane(c, l, &inner)
}

// newNodeList makes the nodes screen of a tenant: its receivers (who may send
// in), its senders (where it sends out) and its nodes (the archives it queries
// and pulls studies in from) as one table, with a key to test a connection, to
// switch a receiver or sender on or off, to see its receptions or jobs, to
// query or retrieve from a node, and to add one.
func newNodeList(c *ctx, tenant string) (screen, tea.Cmd) {
	l := newList(c, topicNodes, "DICOM nodes of "+clean(tenant), []column{{"DIRECTION", 9, 9}, {"NAME", 8, 30}, {"AE TITLE", 8, 16},
		{"ADDRESS", 10, 40}, {"HEALTH", 6, 40}, {"ACTIVITY", 8, 24}},
		"no node yet: press a to add a receiver (who may send in), a sender (where it sends out) or a node (an archive to query and pull studies from)")
	l.live = true
	// Each refresh reads every page of receivers and senders, so the list
	// follows only the events that change a node's health, and its timer
	// slows while that stream is open (what else changes, such as the last
	// activity or a node added, is read by it).
	l.watch = tenant
	l.watchTypes = []v1.EventType{v1.EventType_EVENT_TYPE_RECEIVER_HEALTH, v1.EventType_EVENT_TYPE_SENDER_HEALTH}
	l.crumbText = "nodes"
	l.cmd = "nopacs receiver list " + clean(tenant) + "   (senders: nopacs sender list " + clean(tenant) + ", nodes: nopacs node list " + clean(tenant) + ")"
	l.paneRows = 8
	l.pane = func(c *ctx, l listScreen, sel *row) []string { return nodePane(c, l, sel, tenant) }
	l.fetch = func(c *ctx, l listScreen, _ string) tea.Cmd { return nodesPage(c, l.id, l.gen, tenant) }
	l.openWhat = "open node"
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		n, _ := r.ref.(nodeRef)
		switch {
		case n.node != nil:
			return push(newNodeDetail(c, tenant, n.node, nil), nil)
		case n.receiver != nil:
			return push(newReceiverDetail(c, tenant, n.receiver))
		}
		return push(newSenderDetail(c, tenant, n.sender), nil)
	}
	l.actions = []action{
		// Trying a node is an operator's (EchoNode); testing a sender, which
		// connects to its peer, an admin's (TestSender).
		{key: "t", help: "test", needsRow: true, need: v1.Role_ROLE_OPERATOR, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			n, _ := ref.(nodeRef)
			if n.node != nil {
				s, cmd := newNodeEcho(c, tenant, n.node)
				return push(s, cmd)
			}
			if n.sender == nil {
				return say("a receiver is tried by sending it a study: send one to its port, for example with storescu")
			}
			if !c.acc.onTenant(tenant, v1.Role_ROLE_ADMIN) {
				return say("testing a sender is an admin's on the tenant; an operator tries a node")
			}
			s, cmd := newSenderTest(c, tenant, n.sender)
			return push(s, cmd)
		}},
		{key: "e", help: "on/off", needsRow: true, need: v1.Role_ROLE_ADMIN, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			n, _ := ref.(nodeRef)
			if n.node != nil {
				return say("a node has no switch: it is asked only when you press Q or R; remove it with d to stop using it")
			}
			// A masked key may switch a receiver but not a sender: where the
			// archive sends is a person's choice.
			if n.sender != nil && c.acc.maskedKey() {
				return say("a masked key may not change a sender: where data is sent is chosen by a person")
			}
			return push(newToggleNode(c, tenant, n), nil)
		}},
		{key: "w", help: "receptions/jobs", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			n, _ := ref.(nodeRef)
			if n.node != nil {
				s, cmd := newJobList(c, tenant)
				return push(s, cmd)
			}
			// The server answers this node's rows alone, however many others
			// the tenant has.
			if n.receiver != nil {
				s, cmd := newReceptionListOf(c, tenant, n.name())
				return push(s, cmd)
			}
			s, cmd := newJobListOf(c, tenant, n.name())
			return push(s, cmd)
		}},
		{key: "a", help: "add a node", need: v1.Role_ROLE_ADMIN, do: func(c *ctx, _ screen, _ any) tea.Cmd {
			return push(newAddNode(c, tenant), nil)
		}},
		{key: "Q", help: "query", needsRow: true, need: v1.Role_ROLE_OPERATOR, plain: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			n, _ := ref.(nodeRef)
			if n.node == nil {
				return say("Q asks a node (a row marked pull) which studies it holds; this row is not one")
			}
			return newQueryFlow(c, tenant, n.name())
		}},
		{key: "R", help: "retrieve", needsRow: true, need: v1.Role_ROLE_OPERATOR, plain: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			n, _ := ref.(nodeRef)
			if n.node == nil {
				return say("R pulls studies in from a node (a row marked pull); this row is not one")
			}
			return newRetrieveFlow(c, tenant, n.name(), nil)
		}},
		{key: "c", help: "change", needsRow: true, need: v1.Role_ROLE_ADMIN, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			n, _ := ref.(nodeRef)
			if n.node != nil {
				if c.acc.maskedKey() {
					return say("a masked key may not change a node: where data comes from is chosen by a person")
				}
				return newEditNodeFlow(c, tenant, n.node, 1)
			}
			if n.sender != nil {
				if c.acc.maskedKey() {
					return say("a masked key may not change a sender: where data is sent is chosen by a person")
				}
				return push(newEditSenderForm(c, tenant, n.sender), nil)
			}
			return newEditReceiverFlow(c, tenant, n.receiver)
		}},
		{key: "d", help: "remove", needsRow: true, need: v1.Role_ROLE_ADMIN, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			n, _ := ref.(nodeRef)
			if n.node != nil {
				if c.acc.maskedKey() {
					return say("a masked key may not change a node: where data comes from is chosen by a person")
				}
				return push(newRemoveNode(c, tenant, n.name(), 1), nil)
			}
			if n.sender != nil {
				if c.acc.maskedKey() {
					return say("a masked key may not change a sender: where data is sent is chosen by a person")
				}
				return push(newDeleteSender(c, tenant, n.name()), nil)
			}
			return push(newDeleteReceiver(c, tenant, n.name(), 1), nil)
		}},
	}
	l.actions = allowed(c, tenant, l.actions)
	if !c.acc.onTenant(tenant, v1.Role_ROLE_ADMIN) {
		l.empty = "no node yet: only an admin on the tenant adds one"
	}
	nl, cmd := l.start(c)
	return nl, cmd
}

// newToggleNode asks for a node's name to be typed before it is switched on or
// off, and says what each does.
func newToggleNode(c *ctx, tenant string, n nodeRef) screen {
	name := n.name()
	on := !n.enabled()
	verb, what := "switch off", "It stops accepting what is sent to it; what it holds stays."
	switch {
	case on && n.receiver != nil:
		verb, what = "switch on", "It listens again on its port and admits only the callers it lists."
	case on:
		verb, what = "switch on", "Its queued jobs start sending."
	case n.sender != nil:
		what = "Its jobs are queued and wait, using none of their attempts, until it is switched on."
	}
	f := formScreen{
		base:     base{c.newID()},
		heading:  strings.ToUpper(verb[:1]) + verb[1:] + " " + clean(name),
		intro:    []string{what},
		fields:   []formField{{label: "Type the name", hint: name}},
		want:     name,
		confirms: true,
		verb:     verb,
		pop:      1,
	}
	kind := "receiver"
	if n.sender != nil {
		kind = "sender"
	}
	f.cmd = "nopacs " + kind + " set " + clean(tenant) + " " + clean(name) + " --enabled=" + yesNoBool(on)
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) { return setNodeEnabled(c, f.id, tenant, n, on), nil }
	return f
}

// yesNoBool is a bool as the word a flag takes.
func yesNoBool(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

// setNodeEnabled switches a receiver or a sender on or off, naming only the
// field that changes.
func setNodeEnabled(c *ctx, owner int, tenant string, n nodeRef, on bool) tea.Cmd {
	cl := c.client
	mask := &fieldmaskpb.FieldMask{Paths: []string{"enabled"}}
	return c.call(owner, func(ctx context.Context) tea.Msg {
		word := "switched off"
		if on {
			word = "switched on"
		}
		if n.receiver != nil {
			_, err := client.Call(ctx, cl, "receiver update", func(ctx context.Context) (*v1.UpdateReceiverResponse, error) {
				return cl.Receivers.UpdateReceiver(ctx, &v1.UpdateReceiverRequest{Tenant: tenant, Receiver: &v1.Receiver{Name: n.name(), Enabled: on}, UpdateMask: mask})
			})
			if err != nil {
				return failMsg{err}
			}
			return actionDoneMsg{note: "receiver " + clean(n.name()) + " " + word}
		}
		_, err := client.Call(ctx, cl, "sender update", func(ctx context.Context) (*v1.UpdateSenderResponse, error) {
			return cl.Senders.UpdateSender(ctx, &v1.UpdateSenderRequest{Tenant: tenant, Sender: &v1.Sender{Name: n.name(), Enabled: on}, UpdateMask: mask})
		})
		if err != nil {
			return failMsg{err}
		}
		return actionDoneMsg{note: "sender " + clean(n.name()) + " " + word}
	})
}

// directions are the kinds of node a person adds, in words of what they do;
// the last is the sender.
var directions = []string{
	"a receiver: it receives from a DICOM peer",
	"a DICOMweb receiver: STOW-RS with a key",
	"an import: files from a folder",
	"a DICOMweb sender: it sends by STOW-RS",
	"a sender: it sends to a DICOM peer",
	"a node: a DICOM peer it queries and pulls studies from",
	"a DICOMweb node: it queries and pulls studies by QIDO-RS and WADO-RS",
}

// The positions of the directions that are not receivers.
const (
	dirStowSender = 3
	dirSender     = 4
	dirNode       = 5
	dirWebNode    = 6
)

// directionsFor is the kinds of node the caller may add: a masked key may add
// a receiver and not a sender or a node, which choose where data goes or
// comes from.
func directionsFor(c *ctx) []string {
	if c.acc.maskedKey() {
		return directions[:3]
	}
	return directions
}

// newAddNode is the first step of adding a node: which kind, and its name.
// The next step reads the tenant's storages and profile versions and asks for
// what that kind needs.
func newAddNode(c *ctx, tenant string) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Add a DICOM node to " + clean(tenant),
		intro: []string{
			"A receiver lets a scanner or a PACS send studies in: a DICOM listener on a port, a DICOMweb (STOW-RS) endpoint for a key, or an import from a folder. It admits only the callers you list.",
			"A sender is a peer this tenant sends studies to. Either is added switched off: press e on it to switch it on.",
			"A node is another archive this tenant asks which studies it holds (a query) and pulls whole studies in from (a retrieve); it has no switch.",
		},
		fields: []formField{{label: "It is", choices: directionsFor(c)}, {label: "Name", hint: "1 to 63 lowercase letters, digits and hyphens, such as scanner-1"}},
		verb:   "next",
		cmd:    "nopacs receiver create " + clean(tenant) + " NAME   (senders: nopacs sender create " + clean(tenant) + " NAME)",
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		name := f.value(1)
		if name == "" {
			return nil, fault.New(fault.Invalid, "give the node a name")
		}
		switch f.fields[0].sel {
		case dirSender:
			next := newCreateSender(c, tenant, name)
			return func() tea.Msg { return replaceMsg{s: next} }, nil
		case dirStowSender:
			next := newAddStowSender(c, tenant, name)
			return func() tea.Msg { return replaceMsg{s: next} }, nil
		case dirNode, dirWebNode:
			return backThen(1, "", newAddNodeFlow(c, tenant, name, f.fields[0].sel == dirWebNode)), nil
		}
		// The form of the receiver opens over the nodes list once its
		// choices are read; this step is left first.
		return backThen(1, "", newCreateReceiverFlow(c, tenant, name, receiverKind(f.fields[0].sel))), nil
	}
	return f
}

// parsePort reads a port number, from 1 to 65535.
func parsePort(s string) (int32, error) {
	n, err := strconv.ParseUint(s, 10, 16)
	if err != nil || n < 1 {
		return 0, fault.New(fault.Invalid, "the port is a number from 1 to 65535")
	}
	return int32(n), nil
}

// newCreateSender asks for what a DICOM sender needs: the peer's host, port and AE
// title, and the AE title this server calls with.
func newCreateSender(c *ctx, tenant, name string) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Create sender " + clean(name),
		intro:   []string{"The peer must be reachable from the server and allowed by the installation's list of destinations. The sender starts switched off."},
		fields: []formField{{label: "Host", hint: "the peer's name or address"}, {label: "Port", hint: "the peer's port, such as 104"},
			{label: "Its AE title", hint: "the peer's AE title"}, {label: "Our AE title", hint: "the title this server calls with"}},
		verb:    "add",
		refusal: true,
	}
	f.cmd = "nopacs sender create " + clean(tenant) + " " + clean(name) + " --type dimse --host H --port N --called-aet T --calling-aet T"
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		port, err := parsePort(f.value(1))
		if err != nil {
			return nil, err
		}
		if f.value(0) == "" || f.value(2) == "" || f.value(3) == "" {
			return nil, fault.New(fault.Invalid, "the host and both AE titles are required")
		}
		sd := &v1.Sender{Name: name, Type: &v1.Sender_Dimse{Dimse: &v1.DimseSender{
			Host: f.value(0), Port: port, CalledAeTitle: f.value(2), CallingAeTitle: f.value(3)}}}
		return addNode(c, f.id, tenant, nodeRef{sender: sd}), nil
	}
	return f
}

// addNode makes a receiver or a sender, which the server stores switched off.
func addNode(c *ctx, owner int, tenant string, n nodeRef) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		if n.receiver != nil {
			_, err := client.Call(ctx, cl, "receiver create", func(ctx context.Context) (*v1.CreateReceiverResponse, error) {
				return cl.Receivers.CreateReceiver(ctx, &v1.CreateReceiverRequest{Tenant: tenant, Receiver: n.receiver})
			})
			if err != nil {
				return failMsg{err}
			}
			return actionDoneMsg{note: "receiver " + clean(n.name()) + " added, switched off; press e on it to switch it on", seek: n.name()}
		}
		_, err := client.Call(ctx, cl, "sender create", func(ctx context.Context) (*v1.CreateSenderResponse, error) {
			return cl.Senders.CreateSender(ctx, &v1.CreateSenderRequest{Tenant: tenant, Sender: n.sender})
		})
		if err != nil {
			return failMsg{err}
		}
		return actionDoneMsg{note: "sender " + clean(n.name()) + " added, switched off; press e on it to switch it on", seek: n.name()}
	})
}
