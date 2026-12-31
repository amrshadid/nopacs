// SPDX-License-Identifier: Apache-2.0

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

// This file is the flow that adds and changes a node, an archive the tenant
// asks which studies it holds and pulls them in from. The server tries the node
// without saving it (an echo, then for a DICOM peer a C-FIND that matches
// nothing and asks for nothing that names a patient) and the steps are shown
// before the node is saved; once it is added, what the other side must set to
// reach this archive is said. The flow itself is the trial flow's.

// The two types of node, as the first field's words.
const (
	nodeDimse = "DICOM peer"
	nodeWeb   = "DICOMweb"
)

// nodeTypeWords are the types a person adds, in the first field.
var nodeTypeWords = []string{nodeDimse, nodeWeb}

// nodeFlow is what the flow of one node shares: the tenant's choices, the node
// changed (nil for an add), the node as the server saved it and the warnings it
// gave.
type nodeFlow struct {
	tenant   string
	set      choiceSet
	n        *v1.Node
	saved    *v1.Node
	warnings []string
	// public is the installation's server.public-url read when the node was
	// added, empty when unset or not readable.
	public string
}

// nodeChoices are what the flow reads before it opens: the receivers a node
// lands files through, and the nodes, one of which is the node as it is now.
var nodeChoices = choiceWant{receiverKinds: true, nodes: true, senders: true}

// newAddNodeFlow opens the flow that adds a node of either type.
func newAddNodeFlow(c *ctx, tenant string) tea.Cmd {
	return withChoices(c, tenant, "Add a node to "+clean(tenant), nodeCreateCommand(tenant, "NAME", nodeDimse, nil, true), nodeChoices,
		func(c *ctx, set choiceSet) screen {
			nf := &nodeFlow{tenant: tenant, set: set}
			return openTrial(c, nf.spec())
		})
}

// newEditNodeFlow reads the node as it is now, with its etag, then opens the
// flow that changes it.
func newEditNodeFlow(c *ctx, tenant, name string) tea.Cmd {
	return withChoices(c, tenant, "Change node "+clean(name), nodeUpdateCommand(tenant, name, nil, "", true), nodeChoices,
		func(c *ctx, set choiceSet) screen {
			for _, n := range set.nodeList {
				if n.GetName() == name {
					nf := &nodeFlow{tenant: tenant, set: set, n: n}
					return openTrial(c, nf.spec())
				}
			}
			return noticeScreen{base: base{c.newID()}, heading: "Change node " + clean(name),
				lines: []string{"The tenant has no node with this name now: it was removed."}}
		})
}

// spec is the trial spec of the flow: an add, or the change of a node.
func (nf *nodeFlow) spec() trialSpec {
	s := trialSpec{
		heading: "Add a node to " + clean(nf.tenant), noun: "node", topic: topicNodes,
		purpose: "A node is another archive this tenant asks which studies it holds, and pulls studies from.",
		intro:   []string{"The test asks the node from the server: an echo, then for a DICOM peer a C-FIND for one study that matches nothing and asks for nothing that names a patient. It waits as long as the connect wait and the answer wait allow (30 seconds and 5 minutes unless set) before a step fails; esc stops it."},
		fieldsFor: func(_ *ctx, typ string, prev map[string]string) []formField {
			if nf.n != nil {
				return nodeFields(nf.set, nf.n, nf.n.GetDicomweb() != nil)
			}
			name := formField{label: lblName, hint: "1 to 63 lowercase letters, digits and hyphens, such as pacs2"}
			return withValues(append([]formField{name}, nodeFields(nf.set, nil, typ == nodeWeb)...), prev)
		},
		cmdOf: nf.command, test: nf.test, save: nf.save, land: nf.land, after: nf.after,
	}
	if nf.n != nil {
		s.heading, s.change, s.etag = "Change node "+clean(nf.n.GetName()), true, nf.n.GetEtag()
		s.typ = nodeDimse
		if nf.n.GetDicomweb() != nil {
			s.typ = nodeWeb
		}
		s.reread = func(c *ctx) tea.Cmd { return newEditNodeFlow(c, nf.tenant, nf.n.GetName()) }
		s.undo = func(ref string) string {
			return "nopacs node update " + clean(nf.tenant) + " " + clean(ref) + " with the values it had"
		}
		return s
	}
	s.types = nodeTypeWords
	s.undo = func(ref string) string { return "nopacs node delete " + clean(nf.tenant) + " " + clean(ref) }
	return s
}

// nodeFlagOf is the flag of the command line for each field of a node's form.
//
//nolint:gosec // flag names, not credentials
var nodeFlagOf = map[string]string{
	lblSHost: "--host", lblPort: "--port", lblSCalled: "--called-aet", lblSCalling: "--calling-aet",
	lblNModel: "--model", lblNMethod: "--method", lblNReceiver: "--receiver", lblNStore: "--store-aet",
	lblSURL: "--url", lblSAuth: "--authentication", lblSUser: "--username", lblSHeader: "--header-name", lblSFile: "--credential-file", lblSCred: "--credential-file",
	lblSAssoc: "--max-associations", lblSConnect: "--connect-timeout", lblSAnswer: "--response-timeout",
	lblNWindows: "--pull-window", lblNZone: "--pull-time-zone", lblSRate: "--max-bytes-per-second", lblNStudies: "--max-studies-per-hour",
	lblSTLSCA: "--tls-ca-file", lblSTLSCert: "--tls-certificate-file", lblSTLSKey: "--tls-private-key-file", lblSTLSName: "--tls-server-name",
}

// nodeCreateCommand is the command that adds the node a form describes: as far
// as it is filled, with --test-only while testing.
func nodeCreateCommand(tenant, name, typ string, v *trialValues, testOnly bool) string {
	words := []string{"nopacs node create", clean(tenant), clean(name)}
	if v != nil {
		words = append(words, flagWords(*v, nodeFlagOf, true)...)
	} else if typ == nodeWeb {
		words = append(words, "--url URL --authentication KIND --credential-file FILE --receiver R")
	} else {
		words = append(words, "--host H --port N --called-aet T --calling-aet T --receiver R")
	}
	if testOnly {
		words = append(words, "--test-only")
	}
	return strings.Join(words, " ")
}

// nodeUpdateCommand is the command that changes a node: the flags of what
// changed, --test-only while testing and the etag it was read with after.
func nodeUpdateCommand(tenant, name string, v *trialValues, etag string, testOnly bool) string {
	words := []string{"nopacs node update", clean(tenant), clean(name)}
	if v != nil {
		words = append(words, flagWords(*v, nodeFlagOf, false)...)
		if v.get(lblSTLS) == "off" && slices.Contains(v.changed, lblSTLS) {
			words = append(words, "--no-tls")
		}
	}
	switch {
	case testOnly:
		words = append(words, "--test-only")
	case etag != "":
		words = append(words, "--if-match", etag)
	}
	return strings.Join(words, " ")
}

// command is the command the flow's values stand for.
func (nf *nodeFlow) command(v trialValues, testOnly bool) string {
	if nf.n != nil {
		return nodeUpdateCommand(nf.tenant, nf.n.GetName(), &v, nf.n.GetEtag(), testOnly)
	}
	return nodeCreateCommand(nf.tenant, orWords(v.get(lblName), "NAME"), v.typ, &v, testOnly)
}

// request is the node to send and the update-mask paths of a change (nil for
// an add), with a DICOMweb node's credential read from its file or field now,
// when the call is made.
func (nf *nodeFlow) request(v trialValues) (*v1.Node, []string, error) {
	web := v.typ == nodeWeb
	if nf.n == nil {
		if v.get(lblName) == "" {
			return nil, nil, fault.New(fault.Invalid, "give the node a name")
		}
		n, _, file, typed, err := nodeFromForm(v.form, nf.set, v.get(lblName), web, false, nil)
		if err != nil {
			return nil, nil, err
		}
		if w := n.GetDicomweb(); w != nil {
			if w.Credential, err = readStowCredential(file, typed); err != nil {
				return nil, nil, err
			}
		}
		return n, nil, nil
	}
	changed := func(label string) bool { return slices.Contains(v.changed, label) }
	next, paths, file, typed, err := nodeFromForm(v.form, nf.set, nf.n.GetName(), nf.n.GetDicomweb() != nil, true, changed)
	if err != nil {
		return nil, nil, err
	}
	if len(paths) == 0 {
		return nil, nil, fault.New(fault.Invalid, "nothing changed: change a value, or esc")
	}
	if next.GetDicomweb() != nil && slices.Contains(paths, "dicomweb.credential") {
		if next.GetDicomweb().Credential, err = readStowCredential(file, typed); err != nil {
			return nil, nil, err
		}
	}
	return next, paths, nil
}

// test makes the add or the change with validate_only and answers the steps of
// the server's try of the node, and the warnings it gave; nothing is saved. A
// destination the installation refuses is the server's refusal, shown on the
// form beside what was typed, and not a failed step.
func (nf *nodeFlow) test(ctx context.Context, cl *client.Client, v trialValues) (trialResult, error) {
	n, paths, err := nf.request(v)
	if err != nil {
		return trialResult{}, err
	}
	var test *v1.NodeTest
	var warnings []string
	if nf.n == nil {
		res, err := client.Call(ctx, cl, "node create", func(ctx context.Context) (*v1.CreateNodeResponse, error) {
			return cl.Nodes.CreateNode(ctx, &v1.CreateNodeRequest{Tenant: nf.tenant, Node: n, ValidateOnly: true})
		})
		if err != nil {
			return trialResult{}, err
		}
		test, warnings = res.GetTest(), res.GetWarnings()
	} else {
		res, err := client.Call(ctx, cl, "node update", func(ctx context.Context) (*v1.UpdateNodeResponse, error) {
			return cl.Nodes.UpdateNode(ctx, &v1.UpdateNodeRequest{Tenant: nf.tenant, Node: n, UpdateMask: &fieldmaskpb.FieldMask{Paths: paths}, ValidateOnly: true})
		})
		if err != nil {
			return trialResult{}, err
		}
		test, warnings = res.GetTest(), res.GetWarnings()
	}
	out := nodeSteps(test, n.GetDicomweb() != nil || nf.n.GetDicomweb() != nil)
	out.warnings = warnings
	return out, nil
}

// nodeSteps is the server's try of a node as the steps panel draws it: each
// step with how it ended, the server's phrase for a failed one (with the
// peer's status when it answered one) and the time it took.
func nodeSteps(res *v1.NodeTest, web bool) trialResult {
	var out trialResult
	for _, r := range res.GetResults() {
		var step trialStep
		switch r.GetStep() {
		case v1.NodeTestStep_NODE_TEST_STEP_ECHO:
			step.name = "echo"
			step.phrase = "the node answered the C-ECHO"
			if web {
				step.phrase = "the node answered a search for one study"
			}
		default:
			step.name, step.phrase = "find", "the node answered a query that matches nothing and asks for nothing that names a patient"
		}
		step.took = r.GetElapsed().AsDuration()
		switch r.GetOutcome() {
		case v1.NodeTestOutcome_NODE_TEST_OUTCOME_PASSED:
			step.outcome = stepPassed
		case v1.NodeTestOutcome_NODE_TEST_OUTCOME_FAILED:
			step.outcome, step.phrase = stepFailed, orWords(clean(r.GetPhrase()), "the node did not answer")
		default:
			step.outcome, step.phrase = stepSkipped, "not tried: a step before it failed, or it does not apply"
		}
		out.steps = append(out.steps, step)
	}
	return out
}

// save makes the add (with the flow's idempotency key) or the change (with the
// etag it was read with), and keeps the node as saved with the warnings the
// server gave.
func (nf *nodeFlow) save(ctx context.Context, cl *client.Client, v trialValues, etag, idemKey string) (string, error) {
	n, paths, err := nf.request(v)
	if err != nil {
		return "", err
	}
	if nf.n == nil {
		res, err := client.Call(ctx, cl, "node create", func(ctx context.Context) (*v1.CreateNodeResponse, error) {
			return cl.Nodes.CreateNode(ctx, &v1.CreateNodeRequest{Tenant: nf.tenant, Node: n, IdempotencyKey: idemKey})
		})
		if err != nil {
			return "", err
		}
		nf.saved, nf.warnings = res.GetNode(), res.GetWarnings()
		nf.public = readPublicURL(ctx, cl, nf.tenant)
		return nf.saved.GetName(), nil
	}
	res, err := client.Call(ctx, cl, "node update", func(ctx context.Context) (*v1.UpdateNodeResponse, error) {
		return cl.Nodes.UpdateNode(ctx, &v1.UpdateNodeRequest{Tenant: nf.tenant, Node: n, UpdateMask: &fieldmaskpb.FieldMask{Paths: paths}, Etag: etag})
	})
	if err != nil {
		return "", err
	}
	nf.saved, nf.warnings = res.GetNode(), res.GetWarnings()
	return nf.n.GetName(), nil
}

// land opens the screen of the node saved, with the warnings the server gave.
func (nf *nodeFlow) land(c *ctx, _ string) tea.Cmd {
	return push(newNodeDetail(c, nf.tenant, nf.saved, nf.warnings), nil)
}

// after is what the person reads before the node's screen opens: what the
// other side must set to reach this archive, from the receiver the node lands
// through and the host the program reaches the server at.
func (nf *nodeFlow) after(c *ctx, _ string) []string {
	if nf.n != nil || nf.saved == nil {
		return nil
	}
	var rc *v1.Receiver
	for _, r := range nf.set.receiverList {
		if r.GetName() == nf.saved.GetReceiver() {
			rc = r
		}
	}
	return nodeMustSet(nf.saved, rc, serverHost(c.where, nf.public), nf.warnings)
}

// nodeMustSet is what the other side of a node must be given to reach this
// archive: for a node pulled by C-MOVE the receiver's AE title, port and host,
// listed for the files it stores into this archive and as the destination a
// C-MOVE answers to; for a C-GET or a DICOMweb node, nothing to list for the
// files, which come back on the connection this archive opens.
func nodeMustSet(n *v1.Node, rc *v1.Receiver, host string, warnings []string) []string {
	lines := []string{"What the other side must set so node " + clean(n.GetName()) + " and this archive reach each other:", ""}
	switch d := n.GetDimse(); {
	case d != nil && d.GetMethod() != v1.NodeRetrieveMethod_NODE_RETRIEVE_METHOD_GET && rc.GetDimse() != nil:
		dm := rc.GetDimse()
		lines = append(lines,
			"Accept associations from AE title "+clean(d.GetCallingAeTitle())+", the title this archive calls the node with.",
			"List a destination for C-STORE into this archive, and for the answers of a C-MOVE:",
			"  AE title: "+clean(dm.GetAeTitle())+"  (receiver "+clean(rc.GetName())+")",
			"  Port: "+itoa(int64(dm.GetPort())),
			"  Host: "+host,
			"The node calls the receiver with AE title "+clean(orWords(d.GetStoreAeTitle(), d.GetCalledAeTitle()))+": the receiver's callers must admit it.")
	case d != nil:
		lines = append(lines,
			"Accept associations from AE title "+clean(d.GetCallingAeTitle())+", the title this archive calls the node with.",
			"A C-GET returns the files on the association this archive opens: nothing is listed for storing.")
	default:
		lines = append(lines, "A DICOMweb node needs nothing listed: this archive calls it with the credential kept sealed here, and its files come back on the same requests.")
	}
	if len(warnings) > 0 {
		lines = append(lines, "", "The server also said: "+strings.Join(warnings, "; "))
	}
	return append(lines, "", "Press t on the node to try it again; tab then query asks it which studies it holds.")
}
