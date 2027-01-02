// SPDX-License-Identifier: Apache-2.0

package dimse_test

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/network"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/qr"
	"github.com/amrshadid/nopacs/internal/receive/dimse"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// ownLimit is a Query/Retrieve block whose rule for VIEWER has a limit of n
// associations of its own, and whose rule for WS has none.
func ownLimit(n int) *tenant.QueryRetrieve {
	return &tenant.QueryRetrieve{Find: true, StudyRoot: true, Callers: []tenant.QRCaller{
		{CallerRule: tenant.CallerRule{CallingAETitle: "VIEWER", AddressRange: "127.0.0.0/8"}, MaxAssociations: n},
		{CallerRule: tenant.CallerRule{CallingAETitle: "WS", AddressRange: "127.0.0.0/8"}}}}
}

// overLimit reports whether err is the rejection of an association past a
// limit: transient, by the presentation service, local-limit-exceeded (PS3.8
// Table 9-21).
func overLimit(err error) bool {
	var rj *network.AssociationError
	return errors.As(err, &rj) && rj.Code == "ASSOCIATION_REJECTED" && rj.Result == network.RJResultRejectedTransient &&
		rj.Source == network.RJSourceServiceProviderPresentation && rj.Reason == network.RJReasonLocalLimitExceeded
}

// dropped opens an association that proposes class at addr and returns what
// resets its connection with no release and no abort.
func dropped(t *testing.T, addr, calling, called, class string) func() {
	t.Helper()
	conn, pdu := proposed(t, addr, calling, called, class)
	if _, accepted := pdu.(*network.AssociateAC); !accepted {
		t.Fatalf("the association to be dropped is answered %T", pdu)
	}
	return func() {
		_ = conn.(*net.TCPConn).SetLinger(0)
		_ = conn.Close()
	}
}

// proposed asks for an association that proposes class at addr over a
// connection of its own, and returns the connection, left open, and the
// answer.
func proposed(t *testing.T, addr, calling, called, class string) (net.Conn, network.PDU) {
	t.Helper()
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	rq, err := network.EncodePDU(&network.AssociateRQ{ProtocolVersion: 1, CalledAE: called, CallingAE: calling, ApplicationContextUID: "1.2.840.10008.3.1.1.1",
		PresentationContexts: []network.PresentationContextItem{{ID: 1, AbstractSyntax: class, TransferSyntaxes: []string{network.ImplicitVRLittleEndianUID}}},
		UserInformation:      network.UserInformationItem{MaxPDULength: 16384, ImplementationClassUID: "1.2.3.4"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write(rq); err != nil {
		t.Fatal(err)
	}
	pdu, err := network.DecodePDU(conn)
	if err != nil {
		t.Fatal(err)
	}
	return conn, pdu
}

// TestACallersOwnLimitOfAssociations guards the limit a caller's rule has of
// its own: one association past it is rejected as transient, recorded in the
// audit and as a refused query, while another rule's caller, and the same
// caller's association that asks for no Query/Retrieve class, are taken; and
// the place is given back when an association is released, aborted, or its
// connection drops, so a caller that leaves badly is not locked out.
func TestACallersOwnLimitOfAssociations(t *testing.T) {
	const find, store = network.StudyRootQueryRetrieveFind, network.CTImageStorageUID
	var mu sync.Mutex
	var entries []master.AuditEntry
	p := newSharedPort(t)
	one := p.add("one", "ONE", "VIEWER", func(r *tenant.Receiver) { r.DIMSE.QueryRetrieve = ownLimit(2) }, func(c *dimse.Config) {
		c.QR = &qr.Config{Tenant: "lab", Store: func() (tenant.Pipeline, error) { return endlessStore{}, nil },
			Stores:   func(tenant.Pipeline) *checkedread.Stores { return nil },
			Settings: func(tenant.Pipeline) qr.Settings { return openSettings{} },
			NewID:    func() string { return "id1" },
			Audit: func(_ tenant.Pipeline, e master.AuditEntry) {
				mu.Lock()
				entries = append(entries, e)
				mu.Unlock()
			}}
	})
	past := func(when string) {
		t.Helper()
		if _, err := call(p.addr, "VIEWER", "ONE", find); !overLimit(err) {
			t.Fatalf("a third association %s: %v, want a transient rejection, local limit exceeded", when, err)
		}
	}
	// left waits for an association's end to reach the count, and takes the
	// place it gave back.
	left := func(how string) *network.SCU {
		t.Helper()
		waitFor(t, "the place of an association that "+how, func() bool { return dimse.RuleAssociations(one.l, 0) == 1 })
		scu := p.open("VIEWER", "ONE", find)
		past("after the place of one that " + how + " was taken again")
		return scu
	}
	p.open("VIEWER", "ONE", find)
	second := p.open("VIEWER", "ONE", find)
	past("with two open")
	mu.Lock()
	if len(entries) == 0 || entries[0].Outcome != master.OutcomeRefused || !strings.Contains(entries[0].Reason, "as many associations open as it allows") {
		t.Errorf("the rejection is audited as %+v", entries)
	}
	mu.Unlock()
	p.open("VIEWER", "ONE", store)
	p.open("WS", "ONE", find)
	past("beside a store and another rule's caller")

	if err := second.Release(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := left("was released").Abort(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := left("was aborted").Release(t.Context()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the last one's end", func() bool { return dimse.RuleAssociations(one.l, 0) == 1 })
	drop := dropped(t, p.addr, "VIEWER", "ONE", find)
	past("with one whose connection will drop")
	drop()
	left("dropped its connection")
}

// TestARejectedAssociationGivesItsPlaceBackOnce guards the place of an
// association that is rejected after it was admitted, here for proposing only
// C-MOVE to a block that answers C-FIND alone: its caller keeps the
// connection open, as it may for the ARTIM timer (PS3.8 9.1.5), and the next
// caller of the rule is taken at once. The place is given back once: when that
// connection closes later, the count is still of the one that is open, and
// one more is past the limit.
func TestARejectedAssociationGivesItsPlaceBackOnce(t *testing.T) {
	const find = network.StudyRootQueryRetrieveFind
	p := newSharedPort(t)
	one := p.add("one", "ONE", "VIEWER", func(r *tenant.Receiver) { r.DIMSE.QueryRetrieve = ownLimit(1) })
	conn, pdu := proposed(t, p.addr, "VIEWER", "ONE", network.StudyRootQueryRetrieveMove)
	if rj, ok := pdu.(*network.AssociateRJ); !ok || rj.Reason == network.RJReasonLocalLimitExceeded {
		t.Fatalf("a C-MOVE alone is answered %T %+v, want a rejection for another reason than the limit", pdu, pdu)
	}
	// The place is given back just after the rejection is written, so its
	// reader may be a moment ahead; the time allowed is far below ARTIM's.
	for end := time.Now().Add(2 * time.Second); dimse.RuleAssociations(one.l, 0) != 0; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("a rejected association holds its rule's place while its caller keeps the connection open")
		}
	}
	p.open("VIEWER", "ONE", find)
	_ = conn.Close()
	waitFor(t, "the rejected one's connection to end", func() bool { return dimse.Tracked(one.l) == 1 })
	if n := dimse.RuleAssociations(one.l, 0); n != 1 {
		t.Errorf("the rule counts %d associations with one open", n)
	}
	if _, err := call(p.addr, "VIEWER", "ONE", find); !overLimit(err) {
		t.Errorf("a second association: %v, want it past the limit", err)
	}
}

// matchlessStore answers every search with nothing found.
type matchlessStore struct{ endlessStore }

func (matchlessStore) Search(context.Context, tenant.SearchQuery) (tenant.SearchResult, error) {
	return tenant.SearchResult{}, nil
}

// findStatus returns the final status of a C-FIND of every study over scu.
func findStatus(t *testing.T, scu *network.SCU) uint16 {
	t.Helper()
	ds := dataset.NewDataset()
	_ = ds.Add(dataelem.NewDataElement(tag.Tag(0x00080052), dataelem.CS, "STUDY"))
	_ = ds.Add(dataelem.NewDataElement(tag.Tag(0x0020000D), dataelem.UI, ""))
	res, err := scu.FindEach(t.Context(), network.StudyRootQueryRetrieveFind, ds, network.FindOptions{}, func(network.FindMatch) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	return res.Status
}

// oneAssociation are bounds that give each caller one association at once.
type oneAssociation struct{ openSettings }

func (oneAssociation) QRCallerAssociations(context.Context) (int, error) { return 1, nil }

// TestARejectedAssociationLeavesItsCallersBound guards the same for the bound
// every caller has, qr.caller-associations: an association rejected after it
// was admitted, its connection still open, does not refuse its caller's next
// one, and that connection's later end gives back nothing more, so a second
// association open at once is still past the bound.
func TestARejectedAssociationLeavesItsCallersBound(t *testing.T) {
	const find = network.StudyRootQueryRetrieveFind
	p := newSharedPort(t)
	one := p.add("one", "ONE", "VIEWER", func(r *tenant.Receiver) { r.DIMSE.QueryRetrieve = ownLimit(0) }, func(c *dimse.Config) {
		c.QR = &qr.Config{Tenant: "lab", Store: func() (tenant.Pipeline, error) { return matchlessStore{}, nil },
			Stores:   func(tenant.Pipeline) *checkedread.Stores { return nil },
			Settings: func(tenant.Pipeline) qr.Settings { return oneAssociation{} },
			NewID:    func() string { return "id1" }, Audit: func(tenant.Pipeline, master.AuditEntry) {}}
	})
	conn, pdu := proposed(t, p.addr, "VIEWER", "ONE", network.StudyRootQueryRetrieveMove)
	if _, ok := pdu.(*network.AssociateRJ); !ok {
		t.Fatalf("a C-MOVE alone is answered %T, want a rejection", pdu)
	}
	// Given back just after the rejection is written; the time allowed is far
	// below ARTIM's.
	for end := time.Now().Add(2 * time.Second); dimse.Counted(one.l) != 0; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("a rejected association counts against its caller while the connection stays open")
		}
	}
	first := p.open("VIEWER", "ONE", find)
	if got := findStatus(t, first); got != 0 {
		t.Errorf("a caller whose last association was rejected is answered %04X with one open, want success", got)
	}
	_ = conn.Close()
	waitFor(t, "the rejected one's connection to end", func() bool { return dimse.Tracked(one.l) == 1 })
	if got := findStatus(t, p.open("VIEWER", "ONE", find)); got != statusOutOfResources {
		t.Errorf("a second association open at once is answered %04X, want %04X", got, statusOutOfResources)
	}
}

// TestAnAdmissionTooLateHoldsNoPlace guards an admission that ends after the
// library gave up waiting and the connection closed: nothing will give its
// places back later, so it keeps none.
func TestAnAdmissionTooLateHoldsNoPlace(t *testing.T) {
	p := newSharedPort(t)
	one := p.add("one", "ONE", "VIEWER", func(r *tenant.Receiver) { r.DIMSE.QueryRetrieve = ownLimit(0) }, func(c *dimse.Config) {
		c.QR = &qr.Config{Tenant: "lab", Store: func() (tenant.Pipeline, error) { return matchlessStore{}, nil },
			Stores:   func(tenant.Pipeline) *checkedread.Stores { return nil },
			Settings: func(tenant.Pipeline) qr.Settings { return oneAssociation{} },
			NewID:    func() string { return "id1" }, Audit: func(tenant.Pipeline, master.AuditEntry) {}}
	})
	dimse.AdmitLate(one.l, &network.AssociationRequest{CallingAE: "VIEWER", CalledAE: "ONE",
		RemoteAddr: net.TCPAddrFromAddrPort(netip.MustParseAddrPort("127.0.0.1:4000"))})
	if n := dimse.Tracked(one.l); n != 0 {
		t.Errorf("%d connections are kept of an admission nobody waited for", n)
	}
	if got := findStatus(t, p.open("VIEWER", "ONE", network.StudyRootQueryRetrieveFind)); got != 0 {
		t.Errorf("its caller's next association is answered %04X, want success", got)
	}
}

// TestCallersTogetherDoNotPassTheirLimit guards that a rule's count and its
// check are one step: of many associations asked for at the same time, as
// many as the limit are taken and no more.
func TestCallersTogetherDoNotPassTheirLimit(t *testing.T) {
	p := newSharedPort(t)
	p.add("one", "ONE", "CT", func(r *tenant.Receiver) { r.DIMSE.QueryRetrieve = ownLimit(3) })
	type answer struct {
		scu *network.SCU
		err error
	}
	answers := make(chan answer, 12)
	for range cap(answers) {
		go func() {
			scu, err := call(p.addr, "VIEWER", "ONE", network.StudyRootQueryRetrieveFind)
			answers <- answer{scu, err}
		}()
	}
	taken := 0
	for range cap(answers) {
		a := within(t, "an answer", answers)
		switch {
		case a.err == nil:
			taken++
			defer func() { _ = a.scu.Abort(context.Background()) }()
		case !overLimit(a.err):
			t.Errorf("a caller past the limit is answered %v", a.err)
		}
	}
	if taken != 3 {
		t.Errorf("%d associations were taken at once, want the limit, 3", taken)
	}
}

// oneSender is a tenant's store that holds the sender viewer.
type oneSender struct{ tenant.Pipeline }

// Sender answers viewer, whose called AE title is WSA, and no other.
func (oneSender) Sender(_ context.Context, name string) (tenant.Sender, error) {
	if name != "viewer" {
		return tenant.Sender{}, fault.New(fault.NotFound, "no sender")
	}
	return tenant.Sender{Name: name, Type: tenant.SenderDIMSE, Enabled: true, DIMSE: tenant.DIMSESender{CalledAETitle: "WSA", CallingAETitle: "GATEWAY"}}, nil
}

// asItsSender is how a server's senders make an association: under the
// sender's calling AE title.
type asItsSender struct{ target *network.OutboundTarget }

func (a asItsSender) Outbound(_ string, row tenant.Sender) (*network.OutboundTarget, error) {
	a.target.CalledAE, a.target.CallingAE = row.DIMSE.CalledAETitle, row.DIMSE.CallingAETitle
	return a.target, nil
}

// TestAMoveCallsAsItsSenderOrAsTheTitleCalled guards the calling AE title of a
// C-MOVE's sub-operations: the sender's own, as before the block had a choice,
// and the title the requestor called, the receiver's, when the block says so,
// with nothing else of the sender changed, its own record of the association
// included.
func TestAMoveCallsAsItsSenderOrAsTheTitleCalled(t *testing.T) {
	for _, c := range []struct {
		asCalled bool
		want     string
	}{{false, "GATEWAY"}, {true, "ARCHIVE"}} {
		made := &network.OutboundTarget{Address: "192.0.2.9:104"}
		r := row(func(r *tenant.Receiver) {
			r.DIMSE.AETitle = "ARCHIVE"
			r.DIMSE.QueryRetrieve = &tenant.QueryRetrieve{Move: true, StudyRoot: true, MoveAsCalled: c.asCalled, Destinations: []string{"viewer"},
				Callers: tenant.QRCallers([]tenant.CallerRule{{CallingAETitle: "VIEWER", AddressRange: "192.0.2.0/24"}})}
		})
		cfg := &qr.Config{Tenant: "lab", Store: func() (tenant.Pipeline, error) { return oneSender{}, nil },
			Stores:   func(tenant.Pipeline) *checkedread.Stores { return nil },
			Settings: func(tenant.Pipeline) qr.Settings { return openSettings{} },
			NewID:    func() string { return "id1" }}
		l, err := dimse.New(dimse.Config{Receiver: r, Sink: nopSink{}, QR: cfg, Tenant: "lab", Senders: func() dimse.Outbounds { return asItsSender{made} }})
		if err != nil {
			t.Fatal(err)
		}
		got, err := dimse.ResolveOutbound(l, network.OutboundRequest{Purpose: network.OutboundMove, PeerAE: "WSA",
			Association: &network.AssociationInfo{CallingAE: "VIEWER", CalledAE: "ARCHIVE", RemoteAddr: net.TCPAddrFromAddrPort(netip.MustParseAddrPort("192.0.2.7:4000"))}})
		if err != nil {
			t.Fatal(err)
		}
		if got.CallingAE != c.want || got.CalledAE != "WSA" || got.Address != made.Address {
			t.Errorf("with move as called %v the move calls %s at %s as %s, want as %s", c.asCalled, got.CalledAE, got.Address, got.CallingAE, c.want)
		}
		if made.CallingAE != "GATEWAY" {
			t.Errorf("the sender's own target was changed to call as %s", made.CallingAE)
		}
	}
}
