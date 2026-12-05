// SPDX-License-Identifier: Apache-2.0

package remote

import (
	"context"
	"errors"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/network"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// findPeer is a DICOM peer, go-dicom's SCP, that answers C-ECHO and answers
// a C-FIND with n studies, each UID of odd length (padded with NUL on the
// wire, PS3.5 6.2) and a count of instances, or with status when it is set.
type findPeer struct {
	network.BaseHandler
	n      int
	status uint16
	asked  *dataset.Dataset
	// big gives each match a Text Value (UT, no length limit of its own,
	// PS3.5 6.2) of 2 MiB.
	big bool
}

// HandleCFind answers the studies.
func (p *findPeer) HandleCFind(_ context.Context, req *network.CFindRequest) ([]*network.CFindResponse, error) {
	p.asked = req.DataSet
	if p.status != 0 {
		return nil, network.NewStatusError(p.status, "refused")
	}
	var out []*network.CFindResponse
	for i := range p.n {
		ds := dataset.NewDataset()
		_ = ds.Add(dataelem.NewDataElement(tag.Tag(tagStudyInstanceUID), dataelem.UI, "1.2.3."+strconv.Itoa(100+i)+"1"))
		_ = ds.Add(dataelem.NewDataElement(tag.Tag(tagStudyRelatedInstances), dataelem.IS, strconv.Itoa(i+1)))
		_ = ds.Add(dataelem.NewDataElement(tag.Tag(tagPatientName), dataelem.PN, "DOE^JOHN"))
		if p.big {
			_ = ds.Add(dataelem.NewDataElement(tag.Tag(0x0040A160), dataelem.UT, strings.Repeat("x", 2<<20)))
		}
		out = append(out, &network.CFindResponse{MessageIDRespondedTo: req.MessageID, AffectedSOPClass: req.AffectedSOPClass,
			Status: network.StatusPending, DataSet: ds})
	}
	return out, nil
}

// startFindPeer starts the peer on a free port of 127.0.0.1 and returns the
// node that points at it, reached by a plain dial.
func startFindPeer(t *testing.T, p *findPeer) (tenant.Node, func(context.Context) (net.Conn, error)) {
	t.Helper()
	srv, err := network.StartServer(context.Background(), network.SCPConfig{AETitle: "PEER", Port: 0, BindAddress: "127.0.0.1"}, p)
	if err != nil {
		t.Fatal(err)
	}
	srv.SetSupportedAbstractSyntaxes([]string{network.VerificationSOPClassUID, network.StudyRootQueryRetrieveFind})
	t.Cleanup(srv.Stop)
	host, port, _ := net.SplitHostPort(srv.Addr())
	pn, _ := strconv.Atoi(port)
	n := tenant.Node{Name: "peer", Type: tenant.NodeDIMSE, Receiver: "scanner",
		DIMSE: tenant.DIMSENode{Host: host, Port: pn, CalledAETitle: "PEER", CallingAETitle: "NOPACS"}}.Normalize()
	n.ConnectTimeout, n.ResponseTimeout = 5*time.Second, 5*time.Second
	addr := srv.Addr()
	return n, func(ctx context.Context) (net.Conn, error) { return (&net.Dialer{}).DialContext(ctx, "tcp", addr) }
}

// TestFindAgainstAPeer guards a query of a DIMSE node: the identifier asks
// the level and the keys; every match is handed on with its UID unpadded
// and its count as text; at the limit the query is canceled and said
// truncated; a node's failure status is a NodeError with that status; and
// C-ECHO answers.
func TestFindAgainstAPeer(t *testing.T) {
	p := &findPeer{n: 5}
	n, dial := startFindPeer(t, p)
	c, err := New(Config{Node: n, Dial: dial})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := c.Echo(ctx); err != nil {
		t.Fatalf("Echo: %v", err)
	}
	r, err := Build(`PatientName == "DOE^JOHN"`, LevelStudy, nil, tenant.NodeStudyRoot)
	if err != nil {
		t.Fatal(err)
	}
	var got []Match
	res, err := c.Find(ctx, r, 10, func(m Match) error { got = append(got, m); return nil })
	if err != nil || res.Total != 5 || res.Truncated || len(got) != 5 {
		t.Fatalf("Find: %+v, %d matches, %v", res, len(got), err)
	}
	if got[0].Value(tagStudyInstanceUID) != "1.2.3.1001" || got[0].Value(tagStudyRelatedInstances) != "1" || got[0].Value(tagPatientName) != "DOE^JOHN" {
		t.Errorf("the first match: %+v", got[0].Attributes)
	}
	if v, _ := p.asked.GetTextValue(tag.Tag(tagQueryRetrieveLevel)); unpad(v) != "STUDY" {
		t.Errorf("the level asked: %q", v)
	}
	got = nil
	res, err = c.Find(ctx, r, 2, func(m Match) error { got = append(got, m); return nil })
	if err != nil || !res.Truncated || res.Total != 2 || len(got) != 2 {
		t.Fatalf("Find at a limit: %+v, %d, %v", res, len(got), err)
	}
	p.status = 0xA700
	_, err = c.Find(ctx, r, 10, func(Match) error { return nil })
	var ne *NodeError
	if !errors.As(err, &ne) || ne.Status != 0xA700 || ne.Unreachable {
		t.Fatalf("a refused query: %v", err)
	}
}

// TestUnreachableNode guards a node that takes no connection: the error is
// a NodeError of a node that could not be reached, with the dialer's phrase
// when it gives one.
func TestUnreachableNode(t *testing.T) {
	n := tenant.Node{Name: "gone", Type: tenant.NodeDIMSE, Receiver: "scanner",
		DIMSE: tenant.DIMSENode{Host: "127.0.0.1", Port: 1, CalledAETitle: "X", CallingAETitle: "Y"}}.Normalize()
	refused := errors.New("refused")
	c, err := New(Config{Node: n, Dial: func(context.Context) (net.Conn, error) { return nil, refused },
		Phrase: func(err error) (string, tenant.SenderFault, bool) {
			return "the host did not resolve", tenant.SenderFaultUnreachable, errors.Is(err, refused)
		}})
	if err != nil {
		t.Fatal(err)
	}
	err = c.Echo(context.Background())
	var ne *NodeError
	if !errors.As(err, &ne) || !ne.Unreachable || ne.Phrase != "the host did not resolve" {
		t.Fatalf("Echo of a node not reached: %v", err)
	}
}

// TestAnUnreachableNodeIsToldFromARefusedOne guards the class of a connection
// that failed before anything was said: only one that was not made (no
// answer, refused) is a node that could not be reached; a destination the
// installation's rules do not allow is refused, and so is a failed TLS
// handshake, neither of which a retry mends.
func TestAnUnreachableNodeIsToldFromARefusedOne(t *testing.T) {
	n := tenant.Node{Name: "gone", Type: tenant.NodeDIMSE, Receiver: "scanner",
		DIMSE: tenant.DIMSENode{Host: "127.0.0.1", Port: 1, CalledAETitle: "X", CallingAETitle: "Y"}}.Normalize()
	for _, tc := range []struct {
		fault                tenant.SenderFault
		unreachable, refused bool
	}{
		{tenant.SenderFaultUnreachable, true, false},
		{tenant.SenderFaultConnectionRefused, true, false},
		{tenant.SenderFaultAddressNotAllowed, false, true},
		{tenant.SenderFaultTLSFailed, false, false},
	} {
		c, err := New(Config{Node: n, Dial: func(context.Context) (net.Conn, error) { return nil, errors.New("x") },
			Phrase: func(error) (string, tenant.SenderFault, bool) { return "a phrase", tc.fault, true }})
		if err != nil {
			t.Fatal(err)
		}
		var ne *NodeError
		if err := c.Echo(context.Background()); !errors.As(err, &ne) || ne.Unreachable != tc.unreachable || ne.Refused != tc.refused {
			t.Errorf("fault %s: %+v, want unreachable %v and refused %v", tc.fault, ne, tc.unreachable, tc.refused)
		}
	}
}

// TestAMatchPastTheBoundIsRefused guards the bound of a node's answer: a
// match larger than maxAnswerDataSet aborts the association rather than
// being held whole.
func TestAMatchPastTheBoundIsRefused(t *testing.T) {
	p := &findPeer{n: 1, big: true}
	n, dial := startFindPeer(t, p)
	c, err := New(Config{Node: n, Dial: dial})
	if err != nil {
		t.Fatal(err)
	}
	r, err := Build("", LevelStudy, nil, tenant.NodeStudyRoot)
	if err != nil {
		t.Fatal(err)
	}
	got := 0
	if _, err := c.Find(context.Background(), r, 10, func(Match) error { got++; return nil }); err == nil || got != 0 {
		t.Fatalf("a 2 MiB match: %d matches, %v", got, err)
	}
}
