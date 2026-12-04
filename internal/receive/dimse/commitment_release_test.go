// SPDX-License-Identifier: Apache-2.0

package dimse_test

import (
	"context"
	"log/slog"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/network"

	"github.com/amrshadid/nopacs/internal/commitment"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/receive/dimse"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// releaseStore is the tenant database a commitment service reaches for one
// request that is never decided: a sender named for the requestor, the
// request kept, nothing ever committed.
type releaseStore struct {
	tenant.Pipeline
	tenant.Events
	mu  sync.Mutex
	rec tenant.CommitmentRecord
}

func (s *releaseStore) Sender(context.Context, string) (tenant.Sender, error) {
	return tenant.Sender{Name: "ct1", Type: tenant.SenderDIMSE, DIMSE: tenant.DIMSESender{CalledAETitle: "MODALITY"}}, nil
}

func (s *releaseStore) StartCommitment(_ context.Context, c tenant.CommitmentStart, _ master.AuditEntry) (tenant.CommitmentRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rec = tenant.CommitmentRecord{ID: c.ID, Receiver: c.Receiver, Sender: c.Sender, State: tenant.CommitmentPending}
	return s.rec, nil
}

func (s *releaseStore) CommitmentReady(context.Context, string, bool, time.Time) (bool, error) {
	return false, nil
}

func (s *releaseStore) CommitmentMark(context.Context) (string, error) { return "", nil }

func (s *releaseStore) DecideCommitments(context.Context, string, string, bool, bool, time.Time) ([]tenant.CommitmentRecord, error) {
	return nil, nil
}

func (s *releaseStore) DueCommitmentReports(context.Context, string, time.Time, int) ([]tenant.CommitmentRecord, error) {
	return nil, nil
}

func (s *releaseStore) AppendEvents(_ context.Context, e []tenant.EventAppend) (int, error) {
	return len(e), nil
}

// TestAnAssociationIsGivenBackWhenItsReportGoesToTheSender guards the
// association of a request whose wait passed undecided and was left to its
// sender: the library holds a claimed association for its own report wait
// (the block's wait and ten seconds) for a report that will never come on
// it, and the requestor's next request, here a C-ECHO sent at once, waited
// all of it. Releasing the reporter when the request is let go answers the
// C-ECHO as soon as the block's one second wait has passed.
func TestAnAssociationIsGivenBackWhenItsReportGoesToTheSender(t *testing.T) {
	if testing.Short() {
		t.Skip("opens a port; left out under -short")
	}
	store := &releaseStore{}
	cfg := &commitment.Config{Tenant: "lab", Store: func() (tenant.Pipeline, error) { return store, nil },
		ArchivedUID:        func(_ context.Context, _, uid string) (string, error) { return uid, nil },
		Seal:               func(_ context.Context, _, _ string, plain []byte) ([]byte, error) { return plain, nil },
		Open:               func(_ context.Context, _, _ string, sealed []byte) ([]byte, error) { return sealed, nil },
		TransactionKey:     func(_ context.Context, _, transaction string) (string, error) { return "k" + transaction, nil },
		CallerAssociations: func(context.Context) (int, error) { return 10, nil },
		Audit:              func(tenant.Pipeline, master.AuditEntry) {},
		NewID:              func() string { return "id1" },
		Now:                time.Now}
	block := &tenant.Commitment{Callers: []tenant.CallerRule{{CallingAETitle: "MODALITY", AddressRange: "127.0.0.0/8"}},
		Destinations: []string{"ct1"}, Wait: time.Second}
	r := tenant.Receiver{Name: "scanner", Type: tenant.ReceiverDIMSE, Storage: "main", Enabled: true,
		DIMSE:       tenant.DIMSEReceiver{Port: 11112, AETitle: "ARCHIVE", Callers: []tenant.CallerRule{{CallingAETitle: "STORESCU"}}, Commitment: block},
		QuietPeriod: tenant.DefaultQuietPeriod, MaxOpenTime: tenant.DefaultMaxOpenTime, MaxFileBytes: tenant.DefaultMaxFileBytes}
	l, err := dimse.New(dimse.Config{Receiver: r, Sink: nopSink{}, Commitment: cfg, Tenant: "lab", BindAddress: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	dimse.SetAnyPort(l)
	if err := l.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Stop(context.Background()) })

	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	var conn net.Conn
	scu := network.NewSCU(network.SCUConfig{CallingAE: "MODALITY", CalledAE: "ARCHIVE", Logger: slog.New(slog.DiscardHandler),
		DialFunc: func(ctx context.Context) (net.Conn, error) {
			c, err := (&net.Dialer{}).DialContext(ctx, "tcp", l.Addr())
			conn = c
			return c, err
		}})
	if err := scu.Associate(ctx, []network.PresentationContextItem{
		{ID: 1, AbstractSyntax: network.StorageCommitmentPushModelUID, TransferSyntaxes: []string{network.ImplicitVRLittleEndianUID}},
		{ID: 3, AbstractSyntax: network.VerificationSOPClassUID, TransferSyntaxes: []string{network.ImplicitVRLittleEndianUID}}}); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := scu.RequestStorageCommitment(ctx, &network.StorageCommitmentRequest{TransactionUID: "2.25.4242",
		Instances: []network.SOPInstanceReference{{SOPClassUID: network.CTImageStorageUID, SOPInstanceUID: "2.25.4243"}}}); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := scu.Echo(ctx); err != nil {
		t.Fatalf("C-ECHO: %v", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("the C-ECHO was answered after %v; the association was held for a report that never comes on it", d)
	}
}
