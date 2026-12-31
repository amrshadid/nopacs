// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/pullwindow"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
	tenantrules "github.com/amrshadid/nopacs/internal/tenant"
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
	lblNWindows  = "Pull windows"
	lblNZone     = "Windows' time zone"
	lblNStudies  = "Studies an hour"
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

// nodeReceiverItems are the receivers a node may land its files through, as
// a picker offers them: a DIMSE receiver (its AE title is a C-MOVE's
// destination) or a receiver of type job (a C-GET and DICOMweb node's); a
// DICOMweb node is offered the second kind only.
func nodeReceiverItems(set choiceSet, web bool) []pickItem {
	var items []pickItem
	if !web {
		for _, r := range set.dimseReceivers {
			items = append(items, pickItem{word: r.name, desc: "DIMSE, AE " + r.aet + ", the C-MOVE destination"})
		}
	}
	for _, r := range set.jobReceivers {
		items = append(items, pickItem{word: r, desc: "type job, for C-GET and DICOMweb"})
	}
	return items
}

// nodeReceiverField is the picker of the receiver a node lands through, with
// the one it holds picked and, for an add, the tenant's first DICOM receiver
// when a node pulled by move is the likelier kind; empty when the tenant has
// none to pick.
func nodeReceiverField(set choiceSet, web bool, current string) formField {
	items := nodeReceiverItems(set, web)
	if len(items) == 0 {
		none := "the tenant has no DIMSE receiver or receiver of type job: add one first (a on the nodes screen)"
		if web {
			none = "the tenant has no receiver of type job: add one first (a on the nodes screen)"
		}
		return emptyChoice(lblNReceiver, none)
	}
	if current == "" {
		current = items[0].word
	}
	return pickerField(lblNReceiver, "the receiver the node's files come in through; its routing, de-identification and quarantine apply", "receiver", items, current)
}

// nodeTLSFields are the TLS fields of a node's form, with what the node holds.
func nodeTLSFields(tls *v1.SenderTls) []formField { return tlsFields(tls, "node") }

// nodePullFields are when and how fast studies are pulled from a node: its
// windows and their zone, and the rate its kind takes.
func nodePullFields(n *v1.Node, web bool) []formField {
	fields := []formField{
		filled(lblNWindows, "optional: when studies may be pulled, such as mon-fri 19:00-06:00; sat,sun 00:00-24:00; empty: at any time", pullwindow.ListText(n.GetPullWindows())),
		filled(lblNZone, "optional: the zone the windows are read in, such as Europe/Paris; empty: the server's own", n.GetPullTimeZone()),
	}
	if web {
		rate := ""
		if v := n.GetMaxBytesPerSecond(); v > 0 {
			rate = settings.FormatSize(v)
		}
		return append(fields, withKind(kindSize, filled(lblSRate, "optional: the most bytes a second read from the node, such as 10MiB, over every retrieve together; empty: no bound", rate)))
	}
	studies := ""
	if v := n.GetMaxStudiesPerHour(); v > 0 {
		studies = itoa(int64(v))
	}
	return append(fields, filled(lblNStudies, "optional: the most studies begun in any hour, 1 to 10000, over every retrieve together; empty: no bound", studies))
}

// nodePullFromForm puts when and how fast studies are pulled into n from a
// form and returns the mask paths of what is given. An emptied field clears
// what the node holds: each has a default that means none.
func nodePullFromForm(f formScreen, n *v1.Node, edit bool, changed func(string) bool) ([]string, error) {
	var paths []string
	taken := func(label string) bool {
		return f.index(label) >= 0 && changed(label) && (edit || f.valueOf(label) != "")
	}
	var err error
	if taken(lblNWindows) {
		if n.PullWindows, err = pullwindow.ParseList(f.valueOf(lblNWindows)); err != nil {
			return nil, err
		}
		paths = append(paths, "pull_windows")
	}
	if taken(lblNZone) {
		n.PullTimeZone = f.valueOf(lblNZone)
		paths = append(paths, "pull_time_zone")
	}
	if taken(lblSRate) {
		if n.MaxBytesPerSecond, err = sizeField("the bytes per second", orWords(f.valueOf(lblSRate), "0")); err != nil {
			return nil, err
		}
		paths = append(paths, "max_bytes_per_second")
	}
	if taken(lblNStudies) {
		if n.MaxStudiesPerHour, err = wholeIn(orWords(f.valueOf(lblNStudies), "0"), "the studies an hour", 0, tenantrules.MaxNodeStudiesPerHour); err != nil {
			return nil, err
		}
		paths = append(paths, "max_studies_per_hour")
	}
	return paths, nil
}

// nodeLimitFields are the bounds of a retrieve from a node.
func nodeLimitFields(n *v1.Node) []formField {
	assoc := ""
	if n.GetMaxAssociations() > 0 {
		assoc = itoa(int64(n.GetMaxAssociations()))
	}
	return []formField{
		filled(lblSAssoc, "optional: the most studies pulled at once, 1 to 16 (default 2)", assoc),
		withKind(kindDuration, filled(lblSConnect, "optional: how long to wait for a connection, such as 30s (default 30s)", spanText(n.GetConnectTimeout()))),
		withKind(kindDuration, filled(lblSAnswer, "optional: how long to wait for the node's answer, such as 5m (default 5m)", spanText(n.GetResponseTimeout()))),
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
			aePicker(lblSCalled, "the node's AE title; offered: the titles of the tenant's senders and other nodes", peerAETItems(set), d.GetCalledAeTitle()),
			aePicker(lblSCalling, "the title this server calls the node with: a receiver's is offered", receiverAETItems(set), d.GetCallingAeTitle()),
			formField{label: lblNModel, choices: nodeModels, sel: model, hint: "study root asks at study level; patient root also names the Patient ID"},
			formField{label: lblNMethod, choices: nodeMethods, sel: method, hint: "move: the node sends to the receiver's AE title; get: the node sends back on this association"},
			nodeReceiverField(set, false, n.GetReceiver()),
			aePicker(lblNStore, "move only: the AE title the node calls the receiver with, one of the receivers' is offered; nothing picked: the node's own title", receiverAETItems(set), d.GetStoreAeTitle()))
	}
	fields = append(append(fields, nodePullFields(n, web)...), nodeLimitFields(n)...)
	tls := n.GetDimse().GetTls()
	if web {
		tls = n.GetDicomweb().GetTls()
	}
	return append(fields, nodeTLSFields(tls)...)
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
		if f.index(lblNReceiver) < 0 || len(nodeReceiverItems(set, web)) == 0 || f.valueOf(lblNReceiver) == "" {
			return fail("pick the receiver the files land through; the tenant has none to pick when it has no DIMSE receiver or receiver of type job")
		}
		n.Receiver = f.valueOf(lblNReceiver)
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
	pp, err := nodePullFromForm(f, n, edit, changed)
	if err != nil {
		return nil, nil, "", "", err
	}
	paths = append(paths, pp...)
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
	if f.index(lblNReceiver) < 0 || f.valueOf(lblNReceiver) == "" {
		return nil
	}
	chosen := f.valueOf(lblNReceiver)
	isDimse := slices.ContainsFunc(set.dimseReceivers, func(r receiverChoice) bool { return r.name == chosen })
	switch {
	case f.valueOf(lblNMethod) == "get" && isDimse:
		return fault.New(fault.Invalid, "retrieve by get lands through a receiver of type job: pick one marked type job, or retrieve by move")
	case f.valueOf(lblNMethod) != "get" && !isDimse:
		return fault.New(fault.Invalid, "retrieve by move names a DIMSE receiver, whose AE title is the C-MOVE's destination: pick one marked DIMSE, or retrieve by get")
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
