// SPDX-License-Identifier: Apache-2.0

package dimse_test

import (
	"context"
	"errors"
	"net"
	"slices"
	"testing"

	"github.com/amrshadid/go-dicom/network"

	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/qr"
	"github.com/amrshadid/nopacs/internal/receive"
	"github.com/amrshadid/nopacs/internal/receive/dimse"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// qrListener returns a listener of a receiver that admits STORESCU to store
// CT images in explicit little endian and VIEWER to query, move and get in
// Study Root.
func qrListener(t *testing.T, q *tenant.QueryRetrieve) *dimse.Listener {
	t.Helper()
	r := tenant.Receiver{Name: "scanner", Type: tenant.ReceiverDIMSE, Storage: "main",
		DIMSE: tenant.DIMSEReceiver{Port: 11112, AETitle: "ARCHIVE", Callers: []tenant.CallerRule{{CallingAETitle: "STORESCU"}},
			SOPClasses: []string{network.CTImageStorageUID}, TransferSyntaxes: []string{network.ExplicitVRLittleEndianUID}, QueryRetrieve: q},
		QuietPeriod: tenant.DefaultQuietPeriod, MaxOpenTime: tenant.DefaultMaxOpenTime, MaxFileBytes: tenant.DefaultMaxFileBytes}
	l, err := dimse.New(dimse.Config{Receiver: r, Sink: nopSink{}})
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// nopSink is a Sink no test of this file reaches.
type nopSink struct{}

func (nopSink) Accept(context.Context, receive.Arrival) receive.Outcome {
	return receive.Outcome{Status: receive.Refused}
}

// request is an association request from a caller at 192.0.2.7.
func request(calling string) *network.AssociationRequest {
	return &network.AssociationRequest{CallingAE: calling, CalledAE: "ARCHIVE", RemoteAddr: &net.TCPAddr{IP: net.ParseIP("192.0.2.7"), Port: 4000}}
}

var qrBlock = &tenant.QueryRetrieve{Find: true, Move: true, Get: true, StudyRoot: true, Callers: tenant.QRCallers([]tenant.CallerRule{{CallingAETitle: "VIEWER", AddressRange: "192.0.2.0/24"}})}

// TestQueryRetrieveIsClosedApartFromStoring guards the negotiation of a
// receiver with a Query/Retrieve block (PS3.8 9.3.3.2): a caller admitted
// to store negotiates the receiver's storage classes and no Query/Retrieve
// class; a caller the block lists negotiates the block's classes, and for
// C-GET every storage class, and is admitted though it may not store; a
// stranger is rejected; and without a block nothing is narrowed.
func TestQueryRetrieveIsClosedApartFromStoring(t *testing.T) {
	l := qrListener(t, qrBlock)
	store := dimse.Narrow(l, request("STORESCU"))
	if !slices.Contains(store, network.CTImageStorageUID) || slices.Contains(store, network.StudyRootQueryRetrieveFind) ||
		slices.Contains(store, network.MRImageStorageUID) {
		t.Errorf("a store caller negotiates %v", store)
	}
	viewer := dimse.Narrow(l, request("VIEWER"))
	for _, c := range []string{network.StudyRootQueryRetrieveFind, network.StudyRootQueryRetrieveMove, network.StudyRootQueryRetrieveGet,
		network.MRImageStorageUID, network.VerificationSOPClassUID} {
		if !slices.Contains(viewer, c) {
			t.Errorf("the Q/R caller cannot negotiate %s", c)
		}
	}
	if slices.Contains(viewer, network.PatientRootQueryRetrieveFind) {
		t.Error("the Q/R caller negotiates a model the block does not turn on")
	}
	if rj := dimse.Admit(l, request("VIEWER")); rj != nil {
		t.Errorf("the Q/R caller is rejected: %+v", rj)
	}
	if rj := dimse.Admit(l, request("STRANGER")); rj == nil {
		t.Error("a stranger is admitted")
	}
	if got := dimse.Narrow(qrListener(t, nil), request("STORESCU")); got != nil {
		t.Errorf("without a block the classes are narrowed to %v", got)
	}
}

// TestRefusedCallersNameTheService guards what a receiver records of a
// caller it turned away for not being listed, so the list that would admit
// it is the one shown: a stranger is refused storage; a viewer whose title
// the Query/Retrieve block names, from an address its rule does not reach,
// is refused query_retrieve; a caller the storing rules admit by title
// alone, whose title the block names for another range, is admitted to
// store, offered no Query/Retrieve class, and refused query_retrieve; a
// modality the worklist block names likewise refused worklist; and a
// caller the block admits is refused nothing.
func TestRefusedCallersNameTheService(t *testing.T) {
	type refusal struct {
		service tenant.RefusedService
		caller  string
	}
	var got []refusal
	r := tenant.Receiver{Name: "scanner", Type: tenant.ReceiverDIMSE, Storage: "main",
		DIMSE: tenant.DIMSEReceiver{Port: 11112, AETitle: "ARCHIVE", Callers: []tenant.CallerRule{{CallingAETitle: "STORESCU"}, {CallingAETitle: "CT1"}},
			SOPClasses: []string{network.CTImageStorageUID}, TransferSyntaxes: []string{network.ExplicitVRLittleEndianUID},
			QueryRetrieve: &tenant.QueryRetrieve{Find: true, StudyRoot: true, Callers: tenant.QRCallers([]tenant.CallerRule{
				{CallingAETitle: "VIEWER", AddressRange: "10.20.0.0/24"}, {CallingAETitle: "CT1", AddressRange: "10.20.0.0/24"},
				{CallingAETitle: "WS", AddressRange: "192.0.2.0/24"}})},
			Worklist: &tenant.Worklist{Find: true, Callers: []tenant.WorklistCaller{{Rule: tenant.CallerRule{CallingAETitle: "MR1", AddressRange: "10.20.0.0/24"}}}}},
		QuietPeriod: tenant.DefaultQuietPeriod, MaxOpenTime: tenant.DefaultMaxOpenTime, MaxFileBytes: tenant.DefaultMaxFileBytes}
	l, err := dimse.New(dimse.Config{Receiver: r, Sink: nopSink{}, Refused: func(s tenant.RefusedService, c tenant.GroupCaller) {
		got = append(got, refusal{s, c.CallingAETitle + "@" + c.Address})
	}})
	if err != nil {
		t.Fatal(err)
	}
	if rj := dimse.Admit(l, request("STRANGER")); rj == nil {
		t.Fatal("a stranger is admitted")
	}
	if rj := dimse.Admit(l, request("VIEWER")); rj == nil {
		t.Fatal("a viewer from outside its rule's range is admitted")
	}
	if rj := dimse.Admit(l, request("MR1")); rj == nil {
		t.Fatal("a modality from outside its worklist rule's range is admitted")
	}
	if rj := dimse.Admit(l, request("CT1")); rj != nil {
		t.Fatalf("a caller the storing rules admit is rejected: %+v", rj)
	}
	if classes := dimse.Narrow(l, request("CT1")); slices.Contains(classes, network.StudyRootQueryRetrieveFind) {
		t.Error("a caller outside its Query/Retrieve rule's range is offered C-FIND")
	}
	if rj := dimse.Admit(l, request("WS")); rj != nil {
		t.Fatalf("a caller the block admits is rejected: %+v", rj)
	}
	dimse.Narrow(l, request("WS"))
	want := []refusal{{tenant.RefusedStorage, "STRANGER@192.0.2.7"}, {tenant.RefusedQueryRetrieve, "VIEWER@192.0.2.7"},
		{tenant.RefusedWorklist, "MR1@192.0.2.7"}, {tenant.RefusedQueryRetrieve, "CT1@192.0.2.7"}}
	if !slices.Equal(got, want) {
		t.Errorf("refusals recorded %+v, want %+v", got, want)
	}
}

// TestListenerSyntaxesWithQueryRetrieve guards what the listener supports:
// without a block, the receiver's own lists as before; with C-GET, every
// storage class and transfer syntax besides, since a C-GET sends what the
// archive holds back on the contexts its requestor proposes.
func TestListenerSyntaxesWithQueryRetrieve(t *testing.T) {
	d := tenant.DIMSEReceiver{SOPClasses: []string{network.CTImageStorageUID}, TransferSyntaxes: []string{network.ExplicitVRLittleEndianUID}}
	abstract, transfer := dimse.ListenSyntaxes(d)
	if slices.Contains(abstract, network.StudyRootQueryRetrieveFind) || slices.Contains(transfer, network.JPEG2000LosslessUID) {
		t.Errorf("without a block: %v %v", abstract, transfer)
	}
	d.QueryRetrieve = &tenant.QueryRetrieve{Find: true, PatientRoot: true}
	abstract, transfer = dimse.ListenSyntaxes(d)
	if !slices.Contains(abstract, network.PatientRootQueryRetrieveFind) || slices.Contains(abstract, network.MRImageStorageUID) ||
		slices.Contains(transfer, network.JPEG2000LosslessUID) {
		t.Errorf("with C-FIND alone: %v %v", abstract, transfer)
	}
	d.QueryRetrieve.Get = true
	abstract, transfer = dimse.ListenSyntaxes(d)
	if !slices.Contains(abstract, network.MRImageStorageUID) || !slices.Contains(transfer, network.JPEG2000LosslessUID) {
		t.Errorf("with C-GET: %v %v", abstract, transfer)
	}
}

// TestStoreRefusedToAQueryOnlyCaller guards the C-STORE of a receiver with
// a block: refused not authorized (0124) for a caller admitted only to
// query, and refused for a class or a syntax the receiver does not take,
// which the listener supports only to send back by C-GET; kept otherwise.
func TestStoreRefusedToAQueryOnlyCaller(t *testing.T) {
	l := qrListener(t, qrBlock)
	from := func(calling string) *network.AssociationInfo {
		return &network.AssociationInfo{CallingAE: calling, RemoteAddr: &net.TCPAddr{IP: net.ParseIP("192.0.2.7"), Port: 4000}}
	}
	ct := &network.CStoreRequest{AffectedSOPClass: network.CTImageStorageUID}
	if status, ok := dimse.StoreAllowed(l, from("VIEWER"), ct, network.ExplicitVRLittleEndianUID); ok || status != network.StatusRefusedNotAuthorized {
		t.Errorf("a query-only caller's store: %04X %v", status, ok)
	}
	if _, ok := dimse.StoreAllowed(l, from("STORESCU"), ct, network.ExplicitVRLittleEndianUID); !ok {
		t.Error("a store caller's store is refused")
	}
	if _, ok := dimse.StoreAllowed(l, from("STORESCU"), &network.CStoreRequest{AffectedSOPClass: network.MRImageStorageUID}, network.ExplicitVRLittleEndianUID); ok {
		t.Error("a class the receiver does not take is kept")
	}
	if _, ok := dimse.StoreAllowed(l, from("STORESCU"), ct, network.JPEG2000LosslessUID); ok {
		t.Error("a syntax the receiver does not take is kept")
	}
	if _, ok := dimse.StoreAllowed(qrListener(t, nil), nil, ct, network.JPEG2000LosslessUID); !ok {
		t.Error("without a block a store is judged here at all")
	}
}

// TestARefusedDestinationDropsItsPlan guards a C-MOVE planned whose
// destination is then refused when the association to it is to be made
// (here the server's senders are not ready): the library answers it A801
// and never asks for its instances, so its plan is dropped at once rather
// than kept, and the refusal is recorded in the audit with the
// destination; a plan of another association is kept.
func TestARefusedDestinationDropsItsPlan(t *testing.T) {
	var entries []master.AuditEntry
	cfg := &qr.Config{Tenant: "lab", Store: func() (tenant.Pipeline, error) { return nil, errors.New("not ready") },
		Stores:   func(tenant.Pipeline) *checkedread.Stores { return nil },
		Settings: func(tenant.Pipeline) qr.Settings { return nil },
		NewID:    func() string { return "id1" },
		Audit:    func(_ tenant.Pipeline, e master.AuditEntry) { entries = append(entries, e) }}
	r := tenant.Receiver{Name: "scanner", Type: tenant.ReceiverDIMSE, Storage: "main",
		DIMSE: tenant.DIMSEReceiver{Port: 11112, AETitle: "ARCHIVE", Callers: []tenant.CallerRule{{CallingAETitle: "STORESCU"}},
			SOPClasses: []string{network.CTImageStorageUID}, TransferSyntaxes: []string{network.ExplicitVRLittleEndianUID}, QueryRetrieve: qrBlock},
		QuietPeriod: tenant.DefaultQuietPeriod, MaxOpenTime: tenant.DefaultMaxOpenTime, MaxFileBytes: tenant.DefaultMaxFileBytes}
	l, err := dimse.New(dimse.Config{Receiver: r, Sink: nopSink{}, QR: cfg, Tenant: "lab", Senders: func() dimse.Outbounds { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	mine, other := &network.AssociationInfo{CallingAE: "VIEWER"}, &network.AssociationInfo{CallingAE: "VIEWER"}
	req, otherReq := &network.CMoveRequest{MoveDestination: "WS1"}, &network.CMoveRequest{MoveDestination: "WS1"}
	dimse.PlanMove(l, req, &qr.Retrieval{}, mine, "WS1")
	dimse.PlanMove(l, otherReq, &qr.Retrieval{}, other, "WS1")
	if _, err := dimse.ResolveOutbound(l, network.OutboundRequest{Purpose: network.OutboundMove, PeerAE: "WS1", Association: mine}); err == nil {
		t.Fatal("a destination was resolved with no senders ready")
	}
	if dimse.Planned(l, req) || !dimse.Planned(l, otherReq) {
		t.Errorf("kept the refused move's plan %v, the other association's %v; want only the other's",
			dimse.Planned(l, req), dimse.Planned(l, otherReq))
	}
	if len(entries) != 1 || entries[0].Outcome != master.OutcomeRefused || entries[0].Method != "dimse.CMove" {
		t.Fatalf("audit entries %+v, want the one refusal of a move", entries)
	}
}
