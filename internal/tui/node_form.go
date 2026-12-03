package tui

import (
	"context"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file holds the forms of a node: the archive a tenant queries and pulls
// studies in from. A DICOM node is a host, a port and two AE titles, asked by
// C-FIND and pulled by C-MOVE or C-GET; a DICOMweb node is a URL and a way to
// sign in, asked by QIDO-RS and pulled by WADO-RS. Either lands what it sends
// through one of the tenant's receivers. A DICOMweb node's credential comes
// from a file only its owner can read, or from a field drawn as stars; it is
// sent once and never read back, since the server answers only whether one is
// held.

// The labels of the node forms' fields beside those of the sender forms.
const (
	lblNModel    = "Model"
	lblNMethod   = "Retrieve by"
	lblNReceiver = "Lands through"
	lblNStore    = "Store AE title"
)

var (
	nodeModels  = []string{"study root", "patient root"}
	nodeMethods = []string{"move", "get"}
)

// retrieveMethodWord names a retrieve method in the words of the command
// line.
func retrieveMethodWord(m v1.NodeRetrieveMethod) string {
	switch m {
	case v1.NodeRetrieveMethod_NODE_RETRIEVE_METHOD_GET:
		return "get"
	case v1.NodeRetrieveMethod_NODE_RETRIEVE_METHOD_WADO:
		return "web (WADO-RS)"
	}
	return "move"
}

// nodeReceiverChoice is the receivers a node may land its files through, as
// the words the form shows and, in the same order, their names: a DIMSE
// receiver (its AE title is a C-MOVE's destination) or a receiver of type job
// (a C-GET and DICOMweb node's); a DICOMweb node is offered the second kind
// only.
func nodeReceiverChoice(set choiceSet, web bool) (words, names []string) {
	if !web {
		for _, r := range set.dimseReceivers {
			words = append(words, r.name+" (DIMSE, AE "+r.aet+")")
			names = append(names, r.name)
		}
	}
	for _, r := range set.jobReceivers {
		words = append(words, r+" (type job)")
		names = append(names, r)
	}
	return words, names
}

// nodeReceiverField is the choice of the receiver a node lands through, with
// the one it holds selected, or the words that say there is none to choose.
func nodeReceiverField(set choiceSet, web bool, current string) formField {
	words, names := nodeReceiverChoice(set, web)
	none := "the tenant has no DIMSE receiver or receiver of type job: add one first (N on the tenant, then a)"
	if web {
		none = "the tenant has no receiver of type job: add one first (N on the tenant, then a)"
	}
	return choiceOr(lblNReceiver, words, max(slices.Index(names, current), 0), none)
}

// nodeTLSFields are the TLS fields of a node's form, with what the node holds.
func nodeTLSFields(tls *v1.SenderTls) []formField {
	on := 0
	if tls != nil {
		on = 1
	}
	return []formField{
		{label: lblSTLS, choices: []string{"off", "on"}, sel: on, hint: "the files below are names in the tenant's TLS directory on the server"},
		filled(lblSTLSCA, "the PEM file of authorities the node's certificate must chain to", tls.GetCaFile()),
		filled(lblSTLSCert, "the PEM certificate chain this server shows; goes with the private key file", tls.GetCertificateFile()),
		filled(lblSTLSKey, "the PEM private key file of that certificate: a file name, not the key", tls.GetPrivateKeyFile()),
		filled(lblSTLSName, "the name the node's certificate must be issued for, when it is not the host", tls.GetServerName()),
	}
}

// nodeLimitFields are the bounds of a retrieve from a node.
func nodeLimitFields(n *v1.Node) []formField {
	assoc := ""
	if n.GetMaxAssociations() > 0 {
		assoc = itoa(int64(n.GetMaxAssociations()))
	}
	return []formField{
		filled(lblSAssoc, "optional: the most studies pulled at once, 1 to 16 (default 2)", assoc),
		filled(lblSConnect, "optional: how long to wait for a connection, such as 30s (default 30s)", spanText(n.GetConnectTimeout())),
		filled(lblSAnswer, "optional: how long to wait for the node's answer, such as 5m (default 5m)", spanText(n.GetResponseTimeout())),
	}
}

// nodeFields are the fields of the form of a node: a DICOM one's or a DICOMweb
// one's, filled with what n holds (nil for a node being added).
func nodeFields(set choiceSet, n *v1.Node, web bool) []formField {
	var fields []formField
	if web {
		w := n.GetDicomweb()
		fields = append(fields, stowFields(stowAuthIndex(w.GetAuthentication()), w.GetUrl(), w.GetUsername(), w.GetHeaderName(), "", "")[:6]...)
		fields[0].hint = "the node's base URL, such as https://pacs2.lab.example/dicom-web; searches go to its /studies"
		fields = append(fields, nodeReceiverField(set, true, n.GetReceiver()))
	} else {
		d := n.GetDimse()
		port := ""
		if d.GetPort() > 0 {
			port = itoa(int64(d.GetPort()))
		}
		model, method := 0, 0
		if d.GetModel() == v1.NodeModel_NODE_MODEL_PATIENT_ROOT {
			model = 1
		}
		if d.GetMethod() == v1.NodeRetrieveMethod_NODE_RETRIEVE_METHOD_GET {
			method = 1
		}
		fields = append(fields,
			filled(lblSHost, "the node's name or address", d.GetHost()),
			filled(lblPort, "the node's port, such as 104", port),
			filled(lblSCalled, "the node's AE title", d.GetCalledAeTitle()),
			filled(lblSCalling, "the title this server calls the node with", d.GetCallingAeTitle()),
			formField{label: lblNModel, choices: nodeModels, sel: model, hint: "study root asks at study level; patient root also names the Patient ID"},
			formField{label: lblNMethod, choices: nodeMethods, sel: method, hint: "move: the node sends to the receiver's AE title; get: the node sends back on this association"},
			nodeReceiverField(set, false, n.GetReceiver()),
			filled(lblNStore, "move only: the AE title the node calls the receiver with; empty: the node's own title", d.GetStoreAeTitle()))
	}
	fields = append(fields, nodeLimitFields(n)...)
	tls := n.GetDimse().GetTls()
	if web {
		tls = n.GetDicomweb().GetTls()
	}
	return append(fields, nodeTLSFields(tls)...)
}

// nodeAddCommand is the command that adds a node, for the hint line.
func nodeAddCommand(tenant, name string, web bool) string {
	if web {
		return "nopacs node create " + clean(tenant) + " " + clean(name) + " --url U --authentication KIND --credential-file PATH --receiver R"
	}
	return "nopacs node create " + clean(tenant) + " " + clean(name) + " --host H --port N --called-aet T --calling-aet T --receiver R"
}

// nodeSavedMsg is the answer of a node added or changed: the node and the
// warnings the server gave.
type nodeSavedMsg struct {
	node     *v1.Node
	warnings []string
	note     string
}

// newAddNodeFlow reads the tenant's receivers, then opens the form that adds
// a node of the kind named.
func newAddNodeFlow(c *ctx, tenant, name string, web bool) tea.Cmd {
	return withChoices(c, tenant, "Add node "+clean(name), nodeAddCommand(tenant, name, web), choiceWant{receiverKinds: true},
		func(c *ctx, set choiceSet) screen { return newNodeAddForm(c, tenant, name, web, set) })
}

// newNodeAddForm asks for what a node needs. The server checks the host and
// port against the installation's list of destinations and says, as a warning,
// when the receiver would refuse what the node sends.
func newNodeAddForm(c *ctx, tenant, name string, web bool, set choiceSet) screen {
	intro := []string{
		"A node is another archive this tenant asks which studies it holds and pulls whole studies in from: a DICOM peer (C-FIND, then C-MOVE or C-GET) or a DICOMweb service (QIDO-RS, then WADO-RS). The server connects only to addresses the installation's list of destinations allows.",
		"What a node sends comes in through one of the tenant's receivers, so its routing, de-identification and quarantine apply. A C-MOVE names a DIMSE receiver, and the node's own table must route that receiver's AE title to its host and port, which this server cannot check.",
	}
	if web {
		intro[1] = "What a node sends comes in through a receiver of type job, so routing, de-identification and quarantine apply. Give the credential as a file only you can read, or type it in its field; it is never shown again."
	}
	f := formScreen{
		base:    base{c.newID()},
		heading: "Add node " + clean(name),
		intro:   intro,
		fields:  nodeFields(set, nil, web),
		verb:    "add",
		refusal: true,
		cmd:     nodeAddCommand(tenant, name, web),
		topic:   topicNodes,
		pop:     1,
	}
	cl := c.client
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		n, _, credFile, typed, err := nodeFromForm(f, set, name, web, false, nil)
		if err != nil {
			return nil, err
		}
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			if web {
				cred, err := readStowCredential(credFile, typed)
				if err != nil {
					return failMsg{err}
				}
				n.GetDicomweb().Credential = cred
			}
			res, err := client.Call(ctx, cl, "node create", func(ctx context.Context) (*v1.CreateNodeResponse, error) {
				return cl.Nodes.CreateNode(ctx, &v1.CreateNodeRequest{Tenant: tenant, Node: n})
			})
			return answer(res, err, func(r *v1.CreateNodeResponse) tea.Msg {
				return nodeSavedMsg{node: r.GetNode(), warnings: r.GetWarnings(), note: "node " + clean(name) + " added; t tries it, Q asks it which studies it holds"}
			})
		}), nil
	}
	f.result = nodeSavedResult(tenant, 1)
	return f
}

// nodeSavedResult handles the answer of a node saved: with no warning the form
// goes back to the screen under it, which reads the node again; with warnings
// the screens the form was opened over are left and the node's own screen is
// opened with them, since a warning (a receiver that would refuse the node's
// files) is what the person must read before using it.
func nodeSavedResult(tenant string, leave int) func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
	return func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(nodeSavedMsg)
		if !ok {
			return f, nil, false
		}
		if len(m.warnings) == 0 {
			return f, func() tea.Msg { return backMsg{n: max(f.pop, 1), reload: true, note: m.note, seek: m.node.GetName()} }, true
		}
		return f, backThen(leave, m.note+" with "+plural(len(m.warnings), "warning")+": read them below", push(newNodeDetail(c, tenant, m.node, m.warnings), nil)), true
	}
}

// nodeFromForm builds the node a form describes and, for a change, the mask
// paths of the fields that changed (only those are sent). With edit false
// every field is taken, an optional one left empty being left out; with edit
// true a field is taken only when changed says it changed. It returns where a
// DICOMweb node's credential comes from, which is read when the call is made.
func nodeFromForm(f formScreen, set choiceSet, name string, web, edit bool, changed func(string) bool) (n *v1.Node, paths []string, credFile, typed string, err error) {
	if !edit {
		changed = func(label string) bool { return f.index(label) >= 0 }
	}
	n = &v1.Node{Name: name}
	fail := func(msg string) (*v1.Node, []string, string, string, error) {
		return nil, nil, "", "", fault.New(fault.Invalid, msg)
	}
	add := func(p string) { paths = append(paths, p) }
	if changed(lblNReceiver) || (edit && changed(lblNMethod)) {
		_, names := nodeReceiverChoice(set, web)
		i := f.index(lblNReceiver)
		if i < 0 || len(names) == 0 {
			return fail("the tenant has no receiver to land the files through: add one first")
		}
		n.Receiver = names[f.fields[i].sel]
		if changed(lblNReceiver) {
			add("receiver")
		}
	}
	// optional says an empty field is left out when adding and refused when
	// changed, so a value is never cleared by leaving the field empty.
	optional := func(label string) (string, bool, error) {
		v := f.valueOf(label)
		if !changed(label) {
			return "", false, nil
		}
		if v == "" {
			if edit {
				return "", false, fault.New(fault.Invalid, label+" cannot be cleared: give a value, or leave it as it was")
			}
			return "", false, nil
		}
		return v, true, nil
	}
	if v, ok, err := optional(lblSAssoc); err != nil {
		return nil, nil, "", "", err
	} else if ok {
		if n.MaxAssociations, err = wholeIn(v, "the associations", 1, 16); err != nil {
			return nil, nil, "", "", err
		}
		add("max_associations")
	}
	if v, ok, err := optional(lblSConnect); err != nil {
		return nil, nil, "", "", err
	} else if ok {
		if n.ConnectTimeout, err = parseSpanField("the connect wait", v); err != nil {
			return nil, nil, "", "", err
		}
		add("connect_timeout")
	}
	if v, ok, err := optional(lblSAnswer); err != nil {
		return nil, nil, "", "", err
	} else if ok {
		if n.ResponseTimeout, err = parseSpanField("the answer wait", v); err != nil {
			return nil, nil, "", "", err
		}
		add("response_timeout")
	}
	var setTLS func(*v1.SenderTls)
	prefix := "dimse"
	if web {
		prefix = "dicomweb"
		w, wp, file, tp, err := nodeWebFromForm(f, edit, changed)
		if err != nil {
			return nil, nil, "", "", err
		}
		n.Type, credFile, typed = &v1.Node_Dicomweb{Dicomweb: w}, file, tp
		paths = append(paths, wp...)
		setTLS = func(t *v1.SenderTls) { w.Tls = t }
	} else {
		d, dp, err := nodeDimseFromForm(f, set, edit, changed)
		if err != nil {
			return nil, nil, "", "", err
		}
		n.Type = &v1.Node_Dimse{Dimse: d}
		paths = append(paths, dp...)
		setTLS = func(t *v1.SenderTls) { d.Tls = t }
	}
	tp, err := tlsEdit(f, changed, prefix, setTLS)
	if err != nil {
		return nil, nil, "", "", err
	}
	paths = append(paths, tp...)
	return n, paths, credFile, typed, nil
}

// nodeDimseFromForm reads the fields of a DICOM node's form.
func nodeDimseFromForm(f formScreen, set choiceSet, edit bool, changed func(string) bool) (*v1.DimseNode, []string, error) {
	d := &v1.DimseNode{}
	var paths []string
	required := func(label, what string) (string, bool, error) {
		if !changed(label) {
			return "", false, nil
		}
		if f.valueOf(label) == "" {
			return "", false, fault.New(fault.Invalid, what+" is required")
		}
		return f.valueOf(label), true, nil
	}
	if v, ok, err := required(lblSHost, "the host"); err != nil {
		return nil, nil, err
	} else if ok {
		d.Host = v
		paths = append(paths, "dimse.host")
	}
	if changed(lblPort) {
		p, err := parsePort(f.valueOf(lblPort))
		if err != nil {
			return nil, nil, err
		}
		d.Port = p
		paths = append(paths, "dimse.port")
	}
	if v, ok, err := required(lblSCalled, "the node's AE title"); err != nil {
		return nil, nil, err
	} else if ok {
		d.CalledAeTitle = v
		paths = append(paths, "dimse.called_ae_title")
	}
	if v, ok, err := required(lblSCalling, "our AE title"); err != nil {
		return nil, nil, err
	} else if ok {
		d.CallingAeTitle = v
		paths = append(paths, "dimse.calling_ae_title")
	}
	if changed(lblNModel) && (edit || f.valueOf(lblNModel) == "patient root") {
		d.Model = v1.NodeModel_NODE_MODEL_STUDY_ROOT
		if f.valueOf(lblNModel) == "patient root" {
			d.Model = v1.NodeModel_NODE_MODEL_PATIENT_ROOT
		}
		paths = append(paths, "dimse.model")
	}
	if changed(lblNMethod) {
		d.Method = v1.NodeRetrieveMethod_NODE_RETRIEVE_METHOD_MOVE
		if f.valueOf(lblNMethod) == "get" {
			d.Method = v1.NodeRetrieveMethod_NODE_RETRIEVE_METHOD_GET
		}
		if edit || d.Method == v1.NodeRetrieveMethod_NODE_RETRIEVE_METHOD_GET {
			paths = append(paths, "dimse.method")
		}
	}
	if err := checkReceiverFor(f, set); err != nil {
		return nil, nil, err
	}
	if changed(lblNStore) && (edit || f.valueOf(lblNStore) != "") {
		if f.valueOf(lblNStore) != "" && f.valueOf(lblNMethod) == "get" {
			return nil, nil, fault.New(fault.Invalid, "a store AE title goes with retrieve by move only: a get sends the files back on the same association")
		}
		d.StoreAeTitle = f.valueOf(lblNStore)
		paths = append(paths, "dimse.store_ae_title")
	}
	return d, paths, nil
}

// checkReceiverFor says, before anything is sent, that a move lands through a
// DIMSE receiver and a get through a receiver of type job, which the server
// also checks.
func checkReceiverFor(f formScreen, set choiceSet) error {
	i := f.index(lblNReceiver)
	if i < 0 {
		return nil
	}
	_, names := nodeReceiverChoice(set, false)
	if len(names) == 0 || f.fields[i].sel >= len(names) {
		return nil
	}
	chosen := names[f.fields[i].sel]
	isDimse := slices.ContainsFunc(set.dimseReceivers, func(r receiverChoice) bool { return r.name == chosen })
	switch {
	case f.valueOf(lblNMethod) == "get" && isDimse:
		return fault.New(fault.Invalid, "retrieve by get lands through a receiver of type job: choose one marked (type job), or retrieve by move")
	case f.valueOf(lblNMethod) != "get" && !isDimse:
		return fault.New(fault.Invalid, "retrieve by move names a DIMSE receiver, whose AE title is the C-MOVE's destination: choose one marked DIMSE, or retrieve by get")
	}
	return nil
}

// nodeWebFromForm reads the fields of a DICOMweb node's form and where its
// credential comes from. For a change the sign-in rules are those of a
// DICOMweb sender's: a changed URL or sign-in comes with the credential again.
func nodeWebFromForm(f formScreen, edit bool, changed func(string) bool) (w *v1.DicomwebNode, paths []string, credFile, typed string, err error) {
	var st *v1.StowSender
	var sp []string
	if edit {
		st, sp, credFile, typed, err = stowChanges(f, changed)
	} else {
		st, err = stowFromForm(f)
		credFile, typed = f.valueOf(lblSFile), f.valueOf(lblSCred)
		sp = []string{"stow.url", "stow.authentication", "stow.username", "stow.header_name"}
		if credFile != "" || typed != "" {
			sp = append(sp, "stow.credential")
		}
	}
	if err != nil {
		return nil, nil, "", "", err
	}
	w = &v1.DicomwebNode{Url: st.GetUrl(), Authentication: st.GetAuthentication(), Username: st.GetUsername(), HeaderName: st.GetHeaderName()}
	for _, p := range sp {
		paths = append(paths, "dicomweb."+strings.TrimPrefix(p, "stow."))
	}
	return w, paths, credFile, typed, nil
}

// newEditNodeFlow reads the tenant's receivers, then opens the form that
// changes a node. leave is how many screens the form leaves when the server
// warns about the change: the form, and the node's screen under it when it was
// opened from there.
func newEditNodeFlow(c *ctx, tenant string, n *v1.Node, leave int) tea.Cmd {
	return withChoices(c, tenant, "Change node "+clean(n.GetName()), "nopacs node update "+clean(tenant)+" "+clean(n.GetName())+" --FIELD VALUE",
		choiceWant{receiverKinds: true}, func(c *ctx, set choiceSet) screen { return newNodeEditForm(c, tenant, n, set, leave) })
}

// newNodeEditForm is the form that changes a node: each field starts at what
// the node holds and only the fields changed are sent, named in the update
// mask. A DICOMweb node's credential is never shown; a new one is given again
// when the URL or the sign-in changes, as the server asks.
func newNodeEditForm(c *ctx, tenant string, n *v1.Node, set choiceSet, leave int) screen {
	web := n.GetDicomweb() != nil
	f := formScreen{
		base:    base{c.newID()},
		heading: "Change node " + clean(n.GetName()),
		intro: []string{
			"Change what you need; only the fields you change are sent. A node's type does not change. A retrieve already running keeps the node as it read it at its start. The credential of a DICOMweb node is never shown: give it again, as a file or in its field, when you change the URL or the sign-in.",
		},
		fields:  nodeFields(set, n, web),
		verb:    "save",
		refusal: true,
		cmd:     "nopacs node update " + clean(tenant) + " " + clean(n.GetName()) + " --FIELD VALUE",
		topic:   topicNodes,
		pop:     1,
	}
	start := f
	cl := c.client
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		changed := func(label string) bool { return f.index(label) >= 0 && f.valueOf(label) != start.valueOf(label) }
		next, paths, credFile, typed, err := nodeFromForm(f, set, n.GetName(), web, true, changed)
		if err != nil {
			return nil, err
		}
		if len(paths) == 0 {
			return nil, fault.New(fault.Invalid, "nothing changed: change a field, or esc to leave it as it is")
		}
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			if web && slices.Contains(paths, "dicomweb.credential") {
				cred, err := readStowCredential(credFile, typed)
				if err != nil {
					return failMsg{err}
				}
				next.GetDicomweb().Credential = cred
			}
			res, err := client.Call(ctx, cl, "node update", func(ctx context.Context) (*v1.UpdateNodeResponse, error) {
				return cl.Nodes.UpdateNode(ctx, &v1.UpdateNodeRequest{Tenant: tenant, Node: next, UpdateMask: &fieldmaskpb.FieldMask{Paths: paths}})
			})
			return answer(res, err, func(r *v1.UpdateNodeResponse) tea.Msg {
				return nodeSavedMsg{node: r.GetNode(), warnings: r.GetWarnings(), note: "node " + clean(n.GetName()) + " changed: " + strings.Join(paths, ", ")}
			})
		}), nil
	}
	f.result = nodeSavedResult(tenant, leave)
	return f
}

// newRemoveNode asks for the node's name to be typed, then removes it with its
// credential; the server refuses one a retrieve of which has not ended.
func newRemoveNode(c *ctx, tenant, name string, pop int) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Remove node " + clean(name),
		intro: []string{
			"This removes the node and its sealed credential. What was pulled in stays, and the jobs that pulled it keep their reports. The server refuses it while a retrieve job of the node has not ended: cancel that job first.",
		},
		fields:   []formField{{label: "Type the name", hint: name}},
		want:     name,
		confirms: true,
		verb:     "remove",
		pop:      pop,
		refusal:  true,
		cmd:      "nopacs node delete " + clean(tenant) + " " + clean(name) + " --yes",
		topic:    topicNodes,
	}
	cl := c.client
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "node delete", func(ctx context.Context) (*v1.DeleteNodeResponse, error) {
				return cl.Nodes.DeleteNode(ctx, &v1.DeleteNodeRequest{Tenant: tenant, Name: name})
			})
			return answer(res, err, func(*v1.DeleteNodeResponse) tea.Msg {
				return actionDoneMsg{note: "node " + clean(name) + " removed; what it sent stays"}
			})
		}), nil
	}
	return f
}
