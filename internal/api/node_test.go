// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	connect "connectrpc.com/connect/v2"

	"github.com/amrshadid/go-dicom/dataelem"
	dcmdataset "github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/network"
	"github.com/amrshadid/go-dicom/tag"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/remote"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// nodeName is the patient's name the test peer answers, which no log or
// audit entry may hold.
const nodeName = "NODEPATIENT^SECRET"

// nodePeer is a DICOM peer, go-dicom's SCP, that answers C-ECHO and a
// C-FIND with two studies of a known patient and their counts.
type nodePeer struct{ network.BaseHandler }

// HandleCFind answers the two studies.
func (*nodePeer) HandleCFind(_ context.Context, req *network.CFindRequest) ([]*network.CFindResponse, error) {
	var out []*network.CFindResponse
	for i, uid := range []string{"1.2.840.99.1", "1.2.840.99.2"} {
		ds := dcmdataset.NewDataset()
		_ = ds.Add(dataelem.NewDataElement(tag.Tag(0x0020000D), dataelem.UI, uid))
		_ = ds.Add(dataelem.NewDataElement(tag.Tag(0x00201208), dataelem.IS, strconv.Itoa(3+i)))
		_ = ds.Add(dataelem.NewDataElement(tag.Tag(0x00100010), dataelem.PN, nodeName))
		out = append(out, &network.CFindResponse{MessageIDRespondedTo: req.MessageID, AffectedSOPClass: req.AffectedSOPClass,
			Status: network.StatusPending, DataSet: ds})
	}
	return out, nil
}

// startNodePeer starts the test peer as the AE "PACS", answering C-ECHO
// and, with find, the Study Root C-FIND; it returns its port. It is here,
// with the other test peer, since only this file of the package may speak
// DICOM on the network.
func startNodePeer(t *testing.T, find bool) int32 {
	t.Helper()
	srv, err := network.StartServer(context.Background(), network.SCPConfig{AETitle: "PACS", Port: 0, BindAddress: "127.0.0.1"}, &nodePeer{})
	if err != nil {
		t.Fatal(err)
	}
	classes := []string{network.VerificationSOPClassUID}
	if find {
		classes = append(classes, network.StudyRootQueryRetrieveFind)
	}
	srv.SetSupportedAbstractSyntaxes(classes)
	t.Cleanup(srv.Stop)
	_, port, err := net.SplitHostPort(srv.Addr())
	if err != nil {
		t.Fatal(err)
	}
	n, err := strconv.ParseInt(port, 10, 32)
	if err != nil {
		t.Fatal(err)
	}
	return int32(n)
}

// peerNodes reaches every node at the test peer by a plain dial, in place of
// the server's connections through sender.destinations.
type peerNodes struct{ addr string }

// Client returns a client of n that dials the peer.
func (p peerNodes) Client(_ context.Context, _, _ string, n tenant.Node, _ func(context.Context) ([]byte, error)) (*remote.Client, error) {
	return remote.New(remote.Config{Node: n, Dial: func(ctx context.Context) (net.Conn, error) { return (&net.Dialer{}).DialContext(ctx, "tcp", p.addr) }})
}

// nodeFixture is the place fixture with lab1's DIMSE and job receivers,
// both de-identifying with the basic profile, a DIMSE receiver "asis" that
// archives as received, sender.destinations listing the test peer's host,
// a masked operator, and the handlers reaching nodes at the test peer.
type nodeFixture struct {
	*placeFixture
	masked caller
}

// newNodeFixture returns the node fixture.
func newNodeFixture(t *testing.T) *nodeFixture {
	t.Helper()
	f := &nodeFixture{placeFixture: newPlaceFixture(t)}
	srv, err := network.StartServer(context.Background(), network.SCPConfig{AETitle: "PACS", Port: 0, BindAddress: "127.0.0.1"}, &nodePeer{})
	if err != nil {
		t.Fatal(err)
	}
	srv.SetSupportedAbstractSyntaxes([]string{network.VerificationSOPClassUID, network.StudyRootQueryRetrieveFind})
	t.Cleanup(srv.Stop)
	api.SetNodes(f.handlers, peerNodes{addr: srv.Addr()})
	f.setSetting(installation(), settings.SenderDestinations, "pacs.lab.example\n127.0.0.1\ndicom.lab.example")
	f.masked, _ = f.maskedKey(f.onTenant("lab1", master.RoleAdmin))
	ctx := context.Background()
	if _, err := f.pipelineOf("lab1").Storage(ctx, "main"); err != nil {
		mustCall[*v1.CreateStorageResponse](t, "add lab1's storage", createStorage("lab1", dirStorage("main", "fast", "lab1"))(f.as(local)))
	}
	entry := master.AuditEntry{ID: "a-node-receivers", Time: t0, KeyID: "K1234567890a", RemoteAddress: "192.0.2.10:50000", Method: "Test",
		TenantName: "lab1", Outcome: master.OutcomeDone, RequestID: "r-node"}
	storeVersion(t, f.env, "plain", basicDocument())
	plain := tenant.ProfileRef{Name: "plain", Version: 1}
	for _, r := range []tenant.Receiver{
		{Name: "scanner", Type: tenant.ReceiverDIMSE, Enabled: true, Storage: "main", Profile: plain, DIMSE: tenant.DIMSEReceiver{Port: 11112, AETitle: "ARCHIVE"}},
		{Name: "pulled", Type: tenant.ReceiverJob, Enabled: true, Storage: "main", Profile: plain},
		{Name: "asis", Type: tenant.ReceiverDIMSE, Enabled: true, Storage: "main", DIMSE: tenant.DIMSEReceiver{Port: 11113, AETitle: "ASIS"}},
	} {
		r.QuietPeriod, r.MaxOpenTime, r.MaxFileBytes = 5*time.Second, time.Minute, 1<<30
		entry.ID = "a-node-receiver-" + r.Name
		if _, err := f.pipelineOf("lab1").CreateReceiver(ctx, r, t0, entry, nil); err != nil {
			t.Fatalf("CreateReceiver %s: %v", r.Name, err)
		}
	}
	return f
}

// peerNode returns a DIMSE node at the test peer's host and port.
func (f *nodeFixture) peerNode(name, receiver string) *v1.Node {
	return &v1.Node{Name: name, Receiver: receiver, Type: &v1.Node_Dimse{Dimse: &v1.DimseNode{Host: "127.0.0.1", Port: 104, CalledAeTitle: "PACS",
		CallingAeTitle: "NOPACS"}}}
}

// createNode is a call of CreateNode on lab1.
func createNode(n *v1.Node) func(clients) outcome {
	return func(c clients) outcome {
		return call(c.nodes.CreateNode, &v1.CreateNodeRequest{Tenant: "lab1", Node: n})
	}
}

// added makes a node on lab1 as its admin.
func (f *nodeFixture) added(t *testing.T, n *v1.Node) *v1.Node {
	t.Helper()
	o := createNode(n)(f.as(f.lab1Admin))
	if o.err != nil {
		t.Fatalf("CreateNode %s: %v", n.GetName(), o.err)
	}
	return o.res.(*v1.CreateNodeResponse).GetNode()
}

// noValueInLogs fails the test when the peer's patient name is in an entry
// of lab1's or the installation's log.
func (f *nodeFixture) noValueInLogs(t *testing.T) {
	t.Helper()
	for name, log := range map[string][]master.AuditEntry{"lab1": f.tenantLog("lab1"), "installation": f.masterLog()} {
		if strings.Contains(fmt.Sprintf("%+v", log), "NODEPATIENT") || strings.Contains(fmt.Sprintf("%+v", log), "1.2.840.99.") {
			t.Errorf("a value a node answered is in the %s's audit log", name)
		}
	}
}

// testCreateNode guards CreateNode: admin on the tenant only and never a
// masked key; the rules of a node's fields; sender.destinations as a
// precondition; a receiver missing or of another type; the warning of a
// receiver that would refuse the node's files; a DICOMweb credential sealed
// for the node's row and never answered; a name taken; a receiver that
// archives as received only for a node with allow_identified, which only
// the installation's admin sets.
func testCreateNode(t *testing.T) {
	f := newNodeFixture(t)
	ok := createNode(f.peerNode("pacs", "scanner"))
	marked := func(name string) *v1.Node {
		n := f.peerNode(name, "asis")
		n.AllowIdentified = true
		return n
	}
	web := &v1.Node{Name: "cloud", Receiver: "pulled", Type: &v1.Node_Dicomweb{Dicomweb: &v1.DicomwebNode{Url: "https://dicom.lab.example/dicom-web",
		Authentication: v1.StowAuthentication_STOW_AUTHENTICATION_BEARER, Credential: "token-abc"}}}
	f.run(t, []tcase{
		{name: "no key", as: nobody, call: ok, code: connect.CodeUnauthenticated},
		{name: "reader", as: f.lab1Reader, call: ok, code: connect.CodePermissionDenied},
		{name: "operator", as: f.lab1Operator, call: ok, code: connect.CodePermissionDenied},
		{name: "a masked key", as: f.masked, call: ok, code: connect.CodePermissionDenied, audit: maskedRefusal()},
		{name: "no receiver", as: f.lab1Admin, call: createNode(f.peerNode("pacs", "")), code: connect.CodeInvalidArgument, msg: "receiver"},
		{name: "no type", as: f.lab1Admin, call: createNode(&v1.Node{Name: "pacs", Receiver: "scanner"}), code: connect.CodeInvalidArgument, msg: "type"},
		{name: "a host not listed", as: f.lab1Admin, call: createNode(&v1.Node{Name: "pacs", Receiver: "scanner", Type: &v1.Node_Dimse{Dimse: &v1.DimseNode{
			Host: "elsewhere.example", Port: 104, CalledAeTitle: "PACS", CallingAeTitle: "NOPACS"}}}), code: connect.CodeFailedPrecondition, msg: "sender.destinations"},
		{name: "a receiver missing", as: f.lab1Admin, call: createNode(f.peerNode("pacs", "nothing")), code: connect.CodeFailedPrecondition, msg: "receiver"},
		{name: "a C-MOVE node through a job receiver", as: f.lab1Admin, call: createNode(f.peerNode("pacs", "pulled")), code: connect.CodeFailedPrecondition, msg: "type"},
		{name: "a credential without authentication", as: f.lab1Admin, call: createNode(&v1.Node{Name: "cloud", Receiver: "pulled", Type: &v1.Node_Dicomweb{
			Dicomweb: &v1.DicomwebNode{Url: "https://dicom.lab.example/", Authentication: v1.StowAuthentication_STOW_AUTHENTICATION_NONE, Credential: "x"}}}),
			code: connect.CodeInvalidArgument, msg: "credential"},
		{name: "made", as: f.lab1Admin, call: ok,
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: "pacs", details: map[string]string{"type": "dimse", "destination": "127.0.0.1:104"}},
			check: func(t *testing.T, o outcome) {
				r := o.res.(*v1.CreateNodeResponse)
				d := r.GetNode().GetDimse()
				if d.GetModel() != v1.NodeModel_NODE_MODEL_STUDY_ROOT || d.GetMethod() != v1.NodeRetrieveMethod_NODE_RETRIEVE_METHOD_MOVE ||
					r.GetNode().GetMaxAssociations() != 2 {
					t.Errorf("the node made: %v", r.GetNode())
				}
				if len(r.GetWarnings()) != 1 || !strings.Contains(r.GetWarnings()[0], "does not admit") {
					t.Errorf("warnings: %q", r.GetWarnings())
				}
			}},
		{name: "a name taken", as: f.lab1Admin, call: ok, code: connect.CodeAlreadyExists},
		{name: "through a receiver that archives as received", as: f.lab1Admin, call: createNode(f.peerNode("raw", "asis")),
			code: connect.CodeFailedPrecondition, msg: "allow_identified"},
		{name: "allow_identified by the tenant's admin", as: f.lab1Admin, call: createNode(marked("raw")), code: connect.CodePermissionDenied,
			msg: "allow_identified", audit: &wantAudit{outcome: master.OutcomeRefused}},
		{name: "allow_identified by the local operator", as: local, call: createNode(marked("raw")), check: func(t *testing.T, o outcome) {
			if !o.res.(*v1.CreateNodeResponse).GetNode().GetAllowIdentified() {
				t.Errorf("the node made: %v", o.res)
			}
		}},
		{name: "a dicomweb node", as: f.lab1Admin, call: createNode(web), check: func(t *testing.T, o outcome) {
			w := o.res.(*v1.CreateNodeResponse).GetNode().GetDicomweb()
			if !w.GetCredentialSet() || w.GetCredential() != "" {
				t.Errorf("the credential answered, or not that one is held: %v", w)
			}
			sealed, err := f.pipelineOf("lab1").NodeCredential(ctx, "cloud")
			if err != nil {
				t.Fatal(err)
			}
			plain, err := f.keys.Open(place.NodeCredentialContext(f.tenantID("lab1"), "cloud"), sealed)
			if err != nil || string(plain) != "token-abc" {
				t.Errorf("the sealed credential opens to %q: %v", plain, err)
			}
			if _, err := f.keys.Open(place.NodeCredentialContext(f.tenantID("lab1"), "other"), sealed); err == nil {
				t.Error("the credential opens for another node's row")
			}
		}},
	})
	if strings.Contains(fmt.Sprintf("%+v", f.tenantLog("lab1")), "token-abc") {
		t.Error("the credential is in the audit log")
	}
}

// testGetNode guards GetNode: reader on the tenant; a node it does not have.
func testGetNode(t *testing.T) {
	f := newNodeFixture(t)
	f.added(t, f.peerNode("pacs", "scanner"))
	get := func(name string) func(clients) outcome {
		return func(c clients) outcome { return call(c.nodes.GetNode, &v1.GetNodeRequest{Tenant: "lab1", Name: name}) }
	}
	f.run(t, []tcase{
		{name: "no grant", as: f.noGrant, call: get("pacs"), code: connect.CodePermissionDenied},
		{name: "reader", as: f.lab1Reader, call: get("pacs"), audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: "pacs"}},
		{name: "not there", as: f.lab1Reader, call: get("nothing"), code: connect.CodeNotFound},
		{name: "a bad name", as: f.lab1Reader, call: get("Not A Name"), code: connect.CodeInvalidArgument},
	})
}

// testListNodes guards ListNodes: reader; pages in order of name.
func testListNodes(t *testing.T) {
	f := newNodeFixture(t)
	f.added(t, f.peerNode("b-pacs", "scanner"))
	f.added(t, f.peerNode("a-pacs", "scanner"))
	list := func(size int32, token string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.nodes.ListNodes, &v1.ListNodesRequest{Tenant: "lab1", PageSize: size, PageToken: token})
		}
	}
	var next string
	f.run(t, []tcase{
		{name: "no grant", as: f.noGrant, call: list(0, ""), code: connect.CodePermissionDenied},
		{name: "first page", as: f.lab1Reader, call: list(1, ""), check: func(t *testing.T, o outcome) {
			r := o.res.(*v1.ListNodesResponse)
			if len(r.GetNodes()) != 1 || r.GetNodes()[0].GetName() != "a-pacs" || r.GetNextPageToken() == "" {
				t.Fatalf("first page: %v", r)
			}
			next = r.GetNextPageToken()
		}},
	})
	o := list(10, next)(f.as(f.lab1Reader))
	if o.err != nil || len(o.res.(*v1.ListNodesResponse).GetNodes()) != 1 || o.res.(*v1.ListNodesResponse).GetNodes()[0].GetName() != "b-pacs" {
		t.Fatalf("second page: %v %v", o.res, o.err)
	}
}

// testUpdateNode guards UpdateNode: admin only; the mask's fields change and
// no other; a type's whole message and a field of the other type refused; a
// destination not listed refused; a DICOMweb URL changed without its
// credential refused; allow_identified set, and the receiver of a node that
// has it changed, only by the installation's admin; a receiver that
// archives as received refused to a node without it.
func testUpdateNode(t *testing.T) {
	f := newNodeFixture(t)
	f.added(t, f.peerNode("pacs", "scanner"))
	update := func(n *v1.Node, paths ...string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.nodes.UpdateNode, &v1.UpdateNodeRequest{Tenant: "lab1", Node: n, UpdateMask: mask(paths...)})
		}
	}
	port := &v1.Node{Name: "pacs", Type: &v1.Node_Dimse{Dimse: &v1.DimseNode{Port: 11113, Host: "elsewhere.example"}}}
	f.run(t, []tcase{
		{name: "operator", as: f.lab1Operator, call: update(port, "dimse.port"), code: connect.CodePermissionDenied},
		{name: "no mask", as: f.lab1Admin, call: update(port), code: connect.CodeInvalidArgument},
		{name: "a whole type", as: f.lab1Admin, call: update(port, "dimse"), code: connect.CodeInvalidArgument},
		{name: "another type's field", as: f.lab1Admin, call: update(port, "dicomweb.url"), code: connect.CodeInvalidArgument},
		{name: "a host not listed", as: f.lab1Admin, call: update(port, "dimse.host"), code: connect.CodeFailedPrecondition, msg: "sender.destinations"},
		{name: "the port", as: f.lab1Admin, call: update(port, "dimse.port"), check: func(t *testing.T, o outcome) {
			d := o.res.(*v1.UpdateNodeResponse).GetNode().GetDimse()
			if d.GetPort() != 11113 || d.GetHost() != "127.0.0.1" {
				t.Errorf("after the change: %v", d)
			}
		}},
		{name: "to a receiver that archives as received", as: f.lab1Admin, call: update(&v1.Node{Name: "pacs", Receiver: "asis"}, "receiver"),
			code: connect.CodeFailedPrecondition, msg: "allow_identified"},
		{name: "allow_identified by the tenant's admin", as: f.lab1Admin, call: update(&v1.Node{Name: "pacs", AllowIdentified: true}, "allow_identified"),
			code: connect.CodePermissionDenied, msg: "allow_identified"},
		{name: "allow_identified by the local operator", as: local, call: update(&v1.Node{Name: "pacs", AllowIdentified: true}, "allow_identified")},
		{name: "a marked node's receiver by the tenant's admin", as: f.lab1Admin, call: update(&v1.Node{Name: "pacs", Receiver: "asis"}, "receiver"),
			code: connect.CodePermissionDenied, msg: "allow_identified"},
		{name: "a marked node's receiver by the local operator", as: local, call: update(&v1.Node{Name: "pacs", Receiver: "asis"}, "receiver"),
			check: func(t *testing.T, o outcome) {
				if n := o.res.(*v1.UpdateNodeResponse).GetNode(); n.GetReceiver() != "asis" || !n.GetAllowIdentified() {
					t.Errorf("after the change: %v", n)
				}
			}},
	})
}

// testDeleteNode guards DeleteNode: admin only; a node removed is gone.
func testDeleteNode(t *testing.T) {
	f := newNodeFixture(t)
	f.added(t, f.peerNode("pacs", "scanner"))
	del := func(c clients) outcome {
		return call(c.nodes.DeleteNode, &v1.DeleteNodeRequest{Tenant: "lab1", Name: "pacs"})
	}
	f.run(t, []tcase{
		{name: "operator", as: f.lab1Operator, call: del, code: connect.CodePermissionDenied},
		{name: "removed", as: f.lab1Admin, call: del, audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: "pacs"}},
		{name: "again", as: f.lab1Admin, call: del, code: connect.CodeNotFound},
	})
}

// testEchoNode guards EchoNode: operator on the tenant; a node that
// answers, and one that does not, said as a result.
func testEchoNode(t *testing.T) {
	f := newNodeFixture(t)
	f.added(t, f.peerNode("pacs", "scanner"))
	echo := func(c clients) outcome {
		return call(c.nodes.EchoNode, &v1.EchoNodeRequest{Tenant: "lab1", Name: "pacs"})
	}
	f.run(t, []tcase{
		{name: "reader", as: f.lab1Reader, call: echo, code: connect.CodePermissionDenied},
		{name: "answered", as: f.lab1Operator, call: echo, audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: "pacs",
			details: map[string]string{"answered": "true"}}, check: func(t *testing.T, o outcome) {
			if !o.res.(*v1.EchoNodeResponse).GetAnswered() {
				t.Errorf("not answered: %v", o.res)
			}
		}},
	})
	api.SetNodes(f.handlers, peerNodes{addr: "127.0.0.1:1"})
	o := echo(f.as(f.lab1Operator))
	if o.err != nil || o.res.(*v1.EchoNodeResponse).GetAnswered() || o.res.(*v1.EchoNodeResponse).GetPhrase() == "" {
		t.Fatalf("a node not reached: %v %v", o.res, o.err)
	}
	if !o.res.(*v1.EchoNodeResponse).GetUnreachable() {
		t.Errorf("a node that took no connection is not said unreachable: %v", o.res)
	}
	// A destination the installation's rules refuse is a state that forbids
	// the try, not a node that did not answer; a failed TLS handshake is an
	// answer that is not success, not an unreachable node.
	api.SetNodes(f.handlers, faultNodes{fault: tenant.SenderFaultAddressNotAllowed})
	if o := echo(f.as(f.lab1Operator)); connect.CodeOf(o.err) != connect.CodeFailedPrecondition || !strings.Contains(o.err.Error(), "refuses") {
		t.Errorf("a destination the installation does not allow: %v %v", o.res, o.err)
	}
	api.SetNodes(f.handlers, faultNodes{fault: tenant.SenderFaultTLSFailed})
	if o := echo(f.as(f.lab1Operator)); o.err != nil || o.res.(*v1.EchoNodeResponse).GetAnswered() || o.res.(*v1.EchoNodeResponse).GetUnreachable() {
		t.Errorf("a failed TLS handshake: %v %v", o.res, o.err)
	}
}

// faultNodes reaches every node by a dial that fails with the fault, as the
// server's connections fail before anything is said on them.
type faultNodes struct{ fault tenant.SenderFault }

// Client returns a client of n whose every connection fails with the fault.
func (p faultNodes) Client(_ context.Context, _, _ string, n tenant.Node, _ func(context.Context) ([]byte, error)) (*remote.Client, error) {
	return remote.New(remote.Config{Node: n,
		Dial:   func(context.Context) (net.Conn, error) { return nil, errors.New("no connection") },
		Phrase: func(error) (string, tenant.SenderFault, bool) { return "the installation refuses it", p.fault, true }})
}

// queryAll runs Query and gathers what it streamed.
func queryAll(c clients, req *v1.QueryRequest) outcome {
	ctx, info := connect.NewClientContext(context.Background())
	s, err := c.nodes.Query(ctx, req)
	if err != nil {
		return outcome{err: err, requestID: info.ResponseHeader().Get(api.RequestIDHeader)}
	}
	defer func() { _ = s.Close() }()
	out := &v1.QueryResponse{}
	for {
		m, err := s.Receive()
		if errors.Is(err, io.EOF) {
			return outcome{res: out, requestID: info.ResponseHeader().Get(api.RequestIDHeader)}
		}
		if err != nil {
			return outcome{err: err, requestID: info.ResponseHeader().Get(api.RequestIDHeader)}
		}
		out.Matches = append(out.Matches, m.GetMatches()...)
		out.Last, out.Total, out.Truncated = m.GetLast(), m.GetTotal(), m.GetTruncated()
	}
}

// testQuery guards Query: operator on the tenant and never a masked key,
// since the answers are original values; a condition an identifier cannot
// say refused with the leaf named; the matches streamed whole; the audit
// entry naming the node, the level, the tags and the count, and no value;
// at most MaxNodeQueries of a tenant at once, each tenant counted alone.
func testQuery(t *testing.T) {
	f := newNodeFixture(t)
	f.added(t, f.peerNode("pacs", "scanner"))
	q := func(cond string) func(clients) outcome {
		return func(c clients) outcome {
			return queryAll(c, &v1.QueryRequest{Tenant: "lab1", Node: "pacs", Condition: cond})
		}
	}
	maskedOp, _ := f.maskedKey(f.onTenant("lab1", master.RoleOperator))
	f.run(t, []tcase{
		{name: "reader", as: f.lab1Reader, call: q(""), code: connect.CodePermissionDenied},
		{name: "a masked key", as: maskedOp, call: q(""), code: connect.CodePermissionDenied, audit: maskedRefusal()},
		{name: "an or", as: f.lab1Operator, call: q(`PatientID == "a" or PatientID == "b"`), code: connect.CodeInvalidArgument, msg: "condition"},
		{name: "no such node", as: f.lab1Operator, call: func(c clients) outcome {
			return queryAll(c, &v1.QueryRequest{Tenant: "lab1", Node: "nothing"})
		}, code: connect.CodeNotFound},
		{name: "answered", as: f.lab1Operator, call: q(`PatientName == "` + nodeName + `"`),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: "pacs", details: map[string]string{"node": "pacs", "level": "STUDY",
				"matches": "2", "keys": "*"}},
			check: func(t *testing.T, o outcome) {
				r := o.res.(*v1.QueryResponse)
				if !r.GetLast() || r.GetTotal() != 2 || len(r.GetMatches()) != 2 {
					t.Fatalf("the answer: %v", r)
				}
				found := false
				for _, a := range r.GetMatches()[0].GetAttributes() {
					found = found || (a.GetKeyword() == "PatientName" && a.GetValue() == nodeName)
				}
				if !found {
					t.Errorf("the original value is not answered: %v", r.GetMatches()[0])
				}
			}},
	})
	f.noValueInLogs(t)

	var releases []func()
	for range api.MaxNodeQueries {
		release, err := api.TakeNodeQuery(f.handlers, "lab1")
		if err != nil {
			t.Fatal(err)
		}
		releases = append(releases, release)
	}
	if o := q("")(f.as(f.lab1Operator)); connect.CodeOf(o.err) != connect.CodeResourceExhausted {
		t.Errorf("a query past the tenant's queries at once: %v", o.err)
	}
	if _, err := api.TakeNodeQuery(f.handlers, "lab2"); err != nil {
		t.Errorf("another tenant's query is held by lab1's: %v", err)
	}
	for _, release := range releases {
		release()
	}
	if o := q("")(f.as(f.lab1Operator)); o.err != nil {
		t.Errorf("a query once the others ended: %v", o.err)
	}
}

// testRetrieve guards Retrieve: operator and never a masked key; neither or
// both of the selections refused; a job of kind retrieve made, queued, its
// studies those named with what the node said each holds, its originals
// sealed for the job's row and never answered or audited; a study a
// retrieve not ended asks for refused; a node without allow_identified
// refused once its receiver archives as received.
func testRetrieve(t *testing.T) {
	f := newNodeFixture(t)
	f.added(t, f.peerNode("pacs", "scanner"))
	r := func(studyUIDs []string, cond string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.nodes.Retrieve, &v1.RetrieveRequest{Tenant: "lab1", Node: "pacs", StudyInstanceUids: studyUIDs, Condition: cond, Reason: "trial intake"})
		}
	}
	withID := func(studyUIDs []string, cond, id string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.nodes.Retrieve, &v1.RetrieveRequest{Tenant: "lab1", Node: "pacs", StudyInstanceUids: studyUIDs, Condition: cond, Reason: "trial intake", IdempotencyKey: id})
		}
	}
	var made string
	maskedOp, _ := f.maskedKey(f.onTenant("lab1", master.RoleOperator))
	f.run(t, []tcase{
		{name: "reader", as: f.lab1Reader, call: r([]string{"1.2.840.99.1"}, ""), code: connect.CodePermissionDenied},
		{name: "a masked key", as: maskedOp, call: r([]string{"1.2.840.99.1"}, ""), code: connect.CodePermissionDenied, audit: maskedRefusal()},
		{name: "neither", as: f.lab1Operator, call: r(nil, ""), code: connect.CodeInvalidArgument},
		{name: "both", as: f.lab1Operator, call: r([]string{"1.2.840.99.1"}, `PatientID == "x"`), code: connect.CodeInvalidArgument},
		{name: "not a UID", as: f.lab1Operator, call: r([]string{"abc"}, ""), code: connect.CodeInvalidArgument},
		{name: "made from a query", as: f.lab1Operator, call: withID(nil, `PatientName == "`+nodeName+`"`, "pull-1"),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, details: map[string]string{"node": "pacs", "studies": "2", "verify_instances": "false",
				"reason": "trial intake"}},
			check: func(t *testing.T, o outcome) {
				res := o.res.(*v1.RetrieveResponse)
				j := res.GetJob()
				made = j.GetId()
				if res.GetStudies() != 2 || j.GetState() != v1.JobState_JOB_STATE_QUEUED || j.GetRetrieve().GetNode() != "pacs" ||
					j.GetCounts().GetInstances() != 7 {
					t.Fatalf("the job made: %v", res)
				}
				sealed, err := f.pipelineOf("lab1").RetrieveSelection(ctx, j.GetId())
				if err != nil {
					t.Fatal(err)
				}
				uids, err := place.OpenRetrieveSelection(f.keys, f.tenantID("lab1"), j.GetId(), sealed)
				if err != nil || len(uids) != 2 || uids[0] != "1.2.840.99.1" {
					t.Errorf("the sealed selection opens to %v: %v", uids, err)
				}
				rep := call(f.as(f.lab1Reader).jobs.GetJobReport, &v1.GetJobReportRequest{Tenant: "lab1", Id: j.GetId()})
				if rep.err != nil || len(rep.res.(*v1.GetJobReportResponse).GetRetrieve().GetStudies()) != 2 {
					t.Fatalf("the report: %v %v", rep.res, rep.err)
				}
				s := rep.res.(*v1.GetJobReportResponse).GetRetrieve().GetStudies()[1]
				if s.GetState() != v1.RetrieveStudyState_RETRIEVE_STUDY_STATE_QUEUED || s.GetExpected() != 4 || s.GetArchivedStudyInstanceUid() != "" {
					t.Errorf("a study queued: %v", s)
				}
			}},
		{name: "sent again with its request id", as: f.lab1Operator, call: withID(nil, `PatientName == "`+nodeName+`"`, "pull-1"),
			check: func(t *testing.T, o outcome) {
				if got := o.res.(*v1.RetrieveResponse).GetJob().GetId(); got != made {
					t.Errorf("the repeat answered job %q, want the first, %q", got, made)
				}
			}},
		{name: "a study a retrieve not ended asks for", as: f.lab1Operator, call: r([]string{"1.2.840.99.2"}, ""), code: connect.CodeFailedPrecondition,
			msg: "has not ended"},
	})
	f.noValueInLogs(t)

	// A node whose receiver comes to archive as received is refused a
	// retrieve until the installation's admin marks it.
	rcv, err := f.pipelineOf("lab1").Receiver(ctx, "scanner")
	if err != nil {
		t.Fatal(err)
	}
	rcv.Profile = tenant.ProfileRef{}
	if _, err := f.pipelineOf("lab1").UpdateReceiver(ctx, rcv, []tenant.ReceiverField{tenant.FieldDeidentification}, f.now(), f.setupEntry(), nil); err != nil {
		t.Fatal(err)
	}
	if o := r([]string{"1.2.840.99.3"}, "")(f.as(f.lab1Operator)); connect.CodeOf(o.err) != connect.CodeFailedPrecondition ||
		!strings.Contains(o.err.Error(), "allow_identified") {
		t.Errorf("a retrieve through a receiver that archives as received: %v", o.err)
	}
}

// testGetJobReport guards GetJobReport: reader on the tenant; a job it does
// not have; a job of a kind that keeps no report; a masked key told nothing
// of a retrieve's originals when its receiver archives as received.
func testGetJobReport(t *testing.T) {
	f := newNodeFixture(t)
	report := func(id string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.jobs.GetJobReport, &v1.GetJobReportRequest{Tenant: "lab1", Id: id})
		}
	}
	f.run(t, []tcase{
		{name: "no grant", as: f.noGrant, call: report("j1"), code: connect.CodePermissionDenied},
		{name: "no such job", as: f.lab1Reader, call: report("nojob"), code: connect.CodeNotFound},
	})
	other := mustCall[*v1.CreateJobResponse](t, "make a scrub job", func(c clients) outcome {
		return call(c.jobs.CreateJob, &v1.CreateJobRequest{Tenant: "lab1", Kind: &v1.CreateJobRequest_Scrub{Scrub: &v1.ScrubJob{}}})
	}(f.as(local)))
	f.run(t, []tcase{
		{name: "a scrub job", as: f.lab1Reader, call: report(other.GetJob().GetId()), code: connect.CodeFailedPrecondition, msg: "report"},
	})

	// A retrieve through a receiver that archives as received: a masked key
	// is not told the archived study's UID or the missing instances, which
	// are the node's originals there.
	n := f.peerNode("raw", "asis")
	n.AllowIdentified = true
	mustCall[*v1.CreateNodeResponse](t, "make a marked node", createNode(n)(f.as(local)))
	job := mustCall[*v1.RetrieveResponse](t, "retrieve", func(c clients) outcome {
		return call(c.nodes.Retrieve, &v1.RetrieveRequest{Tenant: "lab1", Node: "raw", StudyInstanceUids: []string{"1.2.840.99.1"}, Reason: "trial intake"})
	}(f.as(f.lab1Operator))).GetJob()
	if !job.GetRetrieve().GetAsReceived() {
		t.Errorf("the job made: %v", job)
	}
	maskedReader, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	f.run(t, []tcase{
		{name: "a masked key on an as-received retrieve", as: maskedReader, call: report(job.GetId()), check: func(t *testing.T, o outcome) {
			if s := o.res.(*v1.GetJobReportResponse).GetRetrieve().GetStudies(); len(s) != 1 || !s[0].GetWithheld() {
				t.Errorf("the report: %v", o.res)
			}
		}},
		{name: "a key not masked on it", as: f.lab1Reader, call: report(job.GetId()), check: func(t *testing.T, o outcome) {
			if s := o.res.(*v1.GetJobReportResponse).GetRetrieve().GetStudies(); len(s) != 1 || s[0].GetWithheld() {
				t.Errorf("the report: %v", o.res)
			}
		}},
	})
}
