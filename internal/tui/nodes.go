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
// that may send in, or a sender, one it sends out to.
type nodeRef struct {
	receiver *v1.Receiver
	sender   *v1.Sender
}

// name is the node's name.
func (n nodeRef) name() string {
	if n.receiver != nil {
		return n.receiver.GetName()
	}
	return n.sender.GetName()
}

// enabled says whether the node is switched on.
func (n nodeRef) enabled() bool {
	if n.receiver != nil {
		return n.receiver.GetEnabled()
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
	cl, loc := c.client, c.loc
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
		return pageMsg{gen: gen, rows: rows, whole: true, capped: capped || token != ""}
	})
}

// nodePane says under the table what the selected node is for: for a receiver
// who may send to it, for a sender where it sends, and what to do when it is
// not up.
func nodePane(c *ctx, l listScreen, sel *row) []string {
	if sel == nil {
		return nil
	}
	n, _ := sel.ref.(nodeRef)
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
// in) and its senders (where it sends out) as one table, with a key to test a
// connection, to switch a node on or off, to see its receptions or jobs, and
// to add a node.
func newNodeList(c *ctx, tenant string) (screen, tea.Cmd) {
	l := newList(c, topicNodes, "DICOM nodes of "+clean(tenant), []column{{"DIRECTION", 9, 9}, {"NAME", 8, 30}, {"AE TITLE", 8, 16},
		{"ADDRESS", 10, 40}, {"HEALTH", 6, 40}, {"ACTIVITY", 8, 24}},
		"no node yet: press a to add a receiver (who may send in) or a sender (where it sends out)")
	l.live = true
	l.crumbText = "nodes"
	l.cmd = "nopacs receiver list " + clean(tenant) + "   (senders: nopacs sender list " + clean(tenant) + ")"
	l.paneRows, l.pane = 8, nodePane
	l.fetch = func(c *ctx, l listScreen, _ string) tea.Cmd { return nodesPage(c, l.id, l.gen, tenant) }
	l.openWhat = "open node"
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		n, _ := r.ref.(nodeRef)
		if n.receiver != nil {
			return push(newReceiverDetail(c, tenant, n.receiver), nil)
		}
		return push(newSenderDetail(c, tenant, n.sender), nil)
	}
	l.actions = []action{
		{key: "t", help: "test", needsRow: true, need: v1.Role_ROLE_ADMIN, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			n, _ := ref.(nodeRef)
			if n.sender == nil {
				return say("a receiver is tried by sending it a study: send one to its port, for example with storescu")
			}
			s, cmd := newSenderTest(c, tenant, n.sender)
			return push(s, cmd)
		}},
		{key: "e", help: "on/off", needsRow: true, need: v1.Role_ROLE_ADMIN, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			n, _ := ref.(nodeRef)
			// A masked key may switch a receiver but not a sender: where the
			// archive sends is a person's choice.
			if n.sender != nil && c.acc.maskedKey() {
				return say("a masked key may not change a sender: where data is sent is chosen by a person")
			}
			return push(newToggleNode(c, tenant, n), nil)
		}},
		{key: "w", help: "receptions/jobs", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			n, _ := ref.(nodeRef)
			var s screen
			var cmd tea.Cmd
			if n.receiver != nil {
				s, cmd = newReceptionList(c, tenant)
			} else {
				s, cmd = newJobList(c, tenant)
			}
			// The list opens already narrowed to this node's name.
			switch v := s.(type) {
			case listScreen:
				v.filter = n.name()
				s = v
			case jobListScreen:
				v.filter = n.name()
				s = v
			}
			return push(s, cmd)
		}},
		{key: "a", help: "add a node", need: v1.Role_ROLE_ADMIN, do: func(c *ctx, _ screen, _ any) tea.Cmd {
			return push(newAddNode(c, tenant), nil)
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
			_, err := client.Call(ctx, cl, "receiver set", func(ctx context.Context) (*v1.SetReceiverResponse, error) {
				return cl.Receivers.SetReceiver(ctx, &v1.SetReceiverRequest{Tenant: tenant, Receiver: &v1.Receiver{Name: n.name(), Enabled: on}, UpdateMask: mask})
			})
			if err != nil {
				return failMsg{err}
			}
			return actionDoneMsg{note: "receiver " + clean(n.name()) + " " + word}
		}
		_, err := client.Call(ctx, cl, "sender set", func(ctx context.Context) (*v1.SetSenderResponse, error) {
			return cl.Senders.SetSender(ctx, &v1.SetSenderRequest{Tenant: tenant, Sender: &v1.Sender{Name: n.name(), Enabled: on}, UpdateMask: mask})
		})
		if err != nil {
			return failMsg{err}
		}
		return actionDoneMsg{note: "sender " + clean(n.name()) + " " + word}
	})
}

// directions are the two kinds of node a person adds, in words of what they do.
var directions = []string{"a receiver: it receives from a DICOM peer", "a sender: it sends to a DICOM peer"}

// directionsFor is the kinds of node the caller may add: a masked key may add
// a receiver and not a sender, which chooses where data goes.
func directionsFor(c *ctx) []string {
	if c.acc.maskedKey() {
		return directions[:1]
	}
	return directions
}

// newAddNode is the first step of adding a node: which direction, and its name.
// The next step asks for what that direction needs.
func newAddNode(c *ctx, tenant string) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Add a DICOM node to " + clean(tenant),
		intro: []string{
			"A receiver lets a scanner or a PACS send studies in; it listens on a port under an AE title and admits only the callers you list.",
			"A sender is a peer this tenant sends studies to. Either is added switched off: press e on it to switch it on.",
		},
		fields: []formField{{label: "It is", choices: directionsFor(c)}, {label: "Name", hint: "1 to 57 letters, digits and hyphens, such as scanner-1"}},
		verb:   "next",
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		name := f.value(1)
		if name == "" {
			return nil, fault.New(fault.Invalid, "give the node a name")
		}
		var next screen
		if f.fields[0].sel == 0 {
			next = newAddReceiver(c, tenant, name)
		} else {
			next = newAddSender(c, tenant, name)
		}
		return func() tea.Msg { return replaceMsg{s: next} }, nil
	}
	return f
}

// newAddReceiver asks for what a DICOM receiver needs: its AE title, its port,
// the storage it writes to, and who may call it. Nobody may call it unless a
// caller is listed.
func newAddReceiver(c *ctx, tenant, name string) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Add receiver " + clean(name),
		intro: []string{
			"Scanners send to this AE title on this port. List who may call: calling AE titles, separated by commas. Leave it empty and nobody may send yet.",
		},
		fields: []formField{{label: "AE title", hint: "up to 16 characters, such as NOPACS"}, {label: "Port", hint: "empty: the server picks one the tenant may use"},
			{label: "Storage", hint: "the name of one of the tenant's storages"}, {label: "Callers", hint: "calling AE titles, such as SCANNER1,SCANNER2"}},
		verb:    "add",
		refusal: true,
	}
	f.cmd = "nopacs receiver add " + clean(tenant) + " " + clean(name) + " --storage S --aet T --port N --allow-aet T"
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		// An empty port is the server's to choose: the lowest the tenant may use.
		var port int32
		if f.value(1) != "" {
			var err error
			if port, err = parsePort(f.value(1)); err != nil {
				return nil, err
			}
		}
		if f.value(0) == "" || f.value(2) == "" {
			return nil, fault.New(fault.Invalid, "the AE title and the storage are required")
		}
		dm := &v1.DimseReceiver{Port: port, AeTitle: f.value(0), Callers: &v1.DimseReceiver_AllowedCallers{AllowedCallers: callerRules(f.value(3))}}
		rc := &v1.Receiver{Name: name, Storage: f.value(2), Type: &v1.Receiver_Dimse{Dimse: dm}}
		return addNode(c, f.id, tenant, nodeRef{receiver: rc}), nil
	}
	return f
}

// callerRules makes a rule for each calling AE title in a comma list.
func callerRules(list string) *v1.AllowedCallers {
	out := &v1.AllowedCallers{}
	for _, t := range strings.Split(list, ",") {
		if t = strings.TrimSpace(t); t != "" {
			out.Rules = append(out.Rules, &v1.CallerRule{CallingAeTitle: t})
		}
	}
	return out
}

// parsePort reads a port number, from 1 to 65535.
func parsePort(s string) (int32, error) {
	n, err := strconv.ParseUint(s, 10, 16)
	if err != nil || n < 1 {
		return 0, fault.New(fault.Invalid, "the port is a number from 1 to 65535")
	}
	return int32(n), nil
}

// newAddSender asks for what a DICOM sender needs: the peer's host, port and AE
// title, and the AE title this server calls with.
func newAddSender(c *ctx, tenant, name string) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Add sender " + clean(name),
		intro:   []string{"The peer must be reachable from the server and allowed by the installation's list of destinations. The sender starts switched off."},
		fields: []formField{{label: "Host", hint: "the peer's name or address"}, {label: "Port", hint: "the peer's port, such as 104"},
			{label: "Its AE title", hint: "the peer's AE title"}, {label: "Our AE title", hint: "the title this server calls with"}},
		verb:    "add",
		refusal: true,
	}
	f.cmd = "nopacs sender add " + clean(tenant) + " " + clean(name) + " --type dimse --host H --port N --called-aet T --calling-aet T"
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
			_, err := client.Call(ctx, cl, "receiver add", func(ctx context.Context) (*v1.AddReceiverResponse, error) {
				return cl.Receivers.AddReceiver(ctx, &v1.AddReceiverRequest{Tenant: tenant, Receiver: n.receiver})
			})
			if err != nil {
				return failMsg{err}
			}
			return actionDoneMsg{note: "receiver " + clean(n.name()) + " added, switched off; press e on it to switch it on"}
		}
		_, err := client.Call(ctx, cl, "sender add", func(ctx context.Context) (*v1.AddSenderResponse, error) {
			return cl.Senders.AddSender(ctx, &v1.AddSenderRequest{Tenant: tenant, Sender: n.sender})
		})
		if err != nil {
			return failMsg{err}
		}
		return actionDoneMsg{note: "sender " + clean(n.name()) + " added, switched off; press e on it to switch it on"}
	})
}
