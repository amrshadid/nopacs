// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"context"
	"errors"
	"net"
	"strconv"
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/remote"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// dialNodes reaches each node at its own host and port by a plain dial, so
// a node's try meets what its configuration names: another AE title,
// another port, a host that listens nowhere.
type dialNodes struct{}

// Client returns a client of n that dials n's own address.
func (dialNodes) Client(_ context.Context, _, _ string, n tenant.Node, _ func(context.Context) ([]byte, error)) (*remote.Client, error) {
	addr := net.JoinHostPort(n.DIMSE.Host, strconv.Itoa(n.DIMSE.Port))
	return remote.New(remote.Config{Node: n, Dial: func(ctx context.Context) (net.Conn, error) { return (&net.Dialer{}).DialContext(ctx, "tcp", addr) }})
}

// refusingNodes reaches no node: its dialer fails as the guarded dialer
// does for an address sender.destinations does not allow.
type refusingNodes struct{}

// Client returns a client of n whose every dial is refused by the rules.
func (refusingNodes) Client(_ context.Context, _, _ string, n tenant.Node, _ func(context.Context) ([]byte, error)) (*remote.Client, error) {
	return remote.New(remote.Config{Node: n,
		Dial: func(context.Context) (net.Conn, error) { return nil, errors.New("barred") },
		Phrase: func(error) (string, tenant.SenderFault, bool) {
			return "the host resolves to no address sender.destinations allows", tenant.SenderFaultAddressNotAllowed, true
		}})
}

// TestValidateNodeRefusedDestination guards the answer of a try whose
// address the installation's rules refuse at dial time: destination_refused
// is true and unreachable is false, so a caller can tell a refusal that
// needs a person from a peer that may answer later.
func TestValidateNodeRefusedDestination(t *testing.T) {
	t.Parallel()
	f := newNodeFixture(t)
	api.SetNodes(f.handlers, refusingNodes{})
	f.run(t, []tcase{{name: "refused at dial", as: f.lab1Admin, call: func(c clients) outcome {
		return call(c.nodes.CreateNode, &v1.CreateNodeRequest{Tenant: "lab1", ValidateOnly: true, Node: &v1.Node{Name: "pacs", Receiver: "scanner",
			Type: &v1.Node_Dimse{Dimse: &v1.DimseNode{Host: "127.0.0.1", Port: 104, CalledAeTitle: "PACS", CallingAeTitle: "NOPACS"}}}})
	}, audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, details: map[string]string{"validate_only": "true", "passed": "false"}},
		check: func(t *testing.T, o outcome) {
			test := o.res.(*v1.CreateNodeResponse).GetTest()
			if test.GetPassed() || !test.GetDestinationRefused() || test.GetUnreachable() {
				t.Errorf("test %v, want refused and not unreachable", test)
			}
		}}})
}

// nodeSteps writes a node's try as STEP=OUTCOME, space-separated.
func nodeSteps(test *v1.NodeTest) string {
	var out []string
	for _, r := range test.GetResults() {
		out = append(out, strings.TrimPrefix(r.GetStep().String(), "NODE_TEST_STEP_")+"="+strings.TrimPrefix(r.GetOutcome().String(), "NODE_TEST_OUTCOME_"))
	}
	return strings.Join(out, " ")
}

// TestCreateNodeValidateOnly guards CreateNode with validate_only, against
// go-dicom's SCP: a node called by its AE title passes the echo and the
// C-FIND for one study, whose match (a patient's name) is in no answer
// and no log; one called by another AE title fails the echo with the
// association's rejection and skips the find; a port that listens nowhere
// fails the echo as unreachable; a peer that does not take the C-FIND
// passes the echo and fails the find. Each is a result, the entry says
// validate_only and passed, and no node is saved. A host the
// installation does not list and a name the tenant holds are refused as
// the add refuses them, the second by the store's own check; a masked
// admin is refused as for the add.
func TestCreateNodeValidateOnly(t *testing.T) {
	t.Parallel()
	f := newNodeFixture(t)
	api.SetNodes(f.handlers, dialNodes{})
	good, echoOnly := startNodePeer(t, true), startNodePeer(t, false)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	down := int32(l.Addr().(*net.TCPAddr).Port) //nolint:gosec // G115: a port.
	_ = l.Close()
	node := func(name, called string, port int32) *v1.Node {
		return &v1.Node{Name: name, Receiver: "scanner", Type: &v1.Node_Dimse{Dimse: &v1.DimseNode{Host: "127.0.0.1", Port: port, CalledAeTitle: called, CallingAeTitle: "NOPACS"}}}
	}
	f.added(t, node("held", "PACS", good))
	validate := func(n *v1.Node) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.nodes.CreateNode, &v1.CreateNodeRequest{Tenant: "lab1", Node: n, ValidateOnly: true})
		}
	}
	try := func(want string, passed bool, phrase string) func(t *testing.T, o outcome) {
		return func(t *testing.T, o outcome) {
			res := o.res.(*v1.CreateNodeResponse)
			if got := nodeSteps(res.GetTest()); got != want || res.GetTest().GetPassed() != passed {
				t.Errorf("steps %q (passed %v), want %q", got, res.GetTest().GetPassed(), want)
			}
			if phrase != "" && !strings.Contains(res.GetTest().GetResults()[0].GetPhrase()+res.GetTest().GetResults()[1].GetPhrase(), phrase) {
				t.Errorf("no phrase holds %q: %v", phrase, res.GetTest().GetResults())
			}
			if strings.Contains(res.String(), "NODEPATIENT") || strings.Contains(res.String(), "1.2.840.99.") {
				t.Error("the answer holds what the node matched")
			}
		}
	}
	tried := func(passed bool) *wantAudit {
		return &wantAudit{log: "lab1", outcome: master.OutcomeDone, details: map[string]string{"validate_only": "true", "passed": strconv.FormatBool(passed)}}
	}
	f.run(t, []tcase{
		{name: "masked admin", as: f.masked, call: validate(node("pacs", "PACS", good)), code: connect.CodePermissionDenied, audit: maskedRefusal()},
		{name: "not a destination", as: f.lab1Admin, call: validate(&v1.Node{Name: "pacs", Receiver: "scanner", Type: &v1.Node_Dimse{Dimse: &v1.DimseNode{
			Host: "elsewhere.example", Port: 104, CalledAeTitle: "PACS", CallingAeTitle: "NOPACS"}}}), code: connect.CodeFailedPrecondition},
		{name: "a name held", as: f.lab1Admin, call: validate(node("held", "PACS", good)), code: connect.CodeAlreadyExists},
		{name: "good", as: f.lab1Admin, call: validate(node("pacs", "PACS", good)), audit: tried(true), check: try("ECHO=PASSED FIND=PASSED", true, "")},
		{name: "a wrong AE title", as: f.lab1Admin, call: validate(node("pacs", "WRONG", good)), audit: tried(false), check: try("ECHO=FAILED FIND=SKIPPED", false, remote.PhraseRejected)},
		{name: "unreachable", as: f.lab1Admin, call: validate(node("pacs", "PACS", down)), audit: tried(false), check: try("ECHO=FAILED FIND=SKIPPED", false, remote.PhraseUnreachable)},
		{name: "no C-FIND", as: f.lab1Admin, call: validate(node("pacs", "PACS", echoOnly)), audit: tried(false), check: try("ECHO=PASSED FIND=FAILED", false, remote.PhraseNoContext)},
		{name: "not saved", as: f.lab1Admin, call: func(c clients) outcome {
			return call(c.nodes.GetNode, &v1.GetNodeRequest{Tenant: "lab1", Name: "pacs"})
		}, code: connect.CodeNotFound},
	})
	f.noValueInLogs(t)
}

// TestUpdateNodeValidateOnly guards UpdateNode with validate_only: the
// node as the change would leave it is tried (a port that listens nowhere
// fails), and the stored node keeps its port.
func TestUpdateNodeValidateOnly(t *testing.T) {
	t.Parallel()
	f := newNodeFixture(t)
	api.SetNodes(f.handlers, dialNodes{})
	good := startNodePeer(t, true)
	f.added(t, &v1.Node{Name: "pacs", Receiver: "scanner", Type: &v1.Node_Dimse{Dimse: &v1.DimseNode{Host: "127.0.0.1", Port: good, CalledAeTitle: "PACS", CallingAeTitle: "NOPACS"}}})
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	down := int32(l.Addr().(*net.TCPAddr).Port) //nolint:gosec // G115: a port.
	_ = l.Close()
	f.run(t, []tcase{
		{name: "a port that listens nowhere", as: f.lab1Admin, call: func(c clients) outcome {
			return call(c.nodes.UpdateNode, &v1.UpdateNodeRequest{Tenant: "lab1", Node: &v1.Node{Name: "pacs", Type: &v1.Node_Dimse{Dimse: &v1.DimseNode{Port: down}}},
				UpdateMask: mask("dimse.port"), ValidateOnly: true})
		}, audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: "pacs", details: map[string]string{"validate_only": "true", "passed": "false"}},
			check: func(t *testing.T, o outcome) {
				res := o.res.(*v1.UpdateNodeResponse)
				if got := nodeSteps(res.GetTest()); got != "ECHO=FAILED FIND=SKIPPED" || res.GetNode().GetDimse().GetPort() != down {
					t.Errorf("steps %q, node %v", got, res.GetNode())
				}
			}},
		{name: "unchanged", as: f.lab1Admin, call: func(c clients) outcome {
			return call(c.nodes.GetNode, &v1.GetNodeRequest{Tenant: "lab1", Name: "pacs"})
		}, check: func(t *testing.T, o outcome) {
			if p := o.res.(*v1.GetNodeResponse).GetNode().GetDimse().GetPort(); p != good {
				t.Errorf("the port is %d after a try only, want %d", p, good)
			}
		}},
	})
}
