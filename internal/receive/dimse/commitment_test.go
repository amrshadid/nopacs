// SPDX-License-Identifier: Apache-2.0

package dimse_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/network"

	"github.com/amrshadid/nopacs/internal/commitment"
	"github.com/amrshadid/nopacs/internal/receive/dimse"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// commitListener returns a listener of a receiver that admits STORESCU to
// store CT images and MODALITY to ask for storage commitment, with the
// block c and, when cfg is not nil, the service it is made from.
func commitListener(t *testing.T, c *tenant.Commitment, cfg *commitment.Config) *dimse.Listener {
	t.Helper()
	r := tenant.Receiver{Name: "scanner", Type: tenant.ReceiverDIMSE, Storage: "main",
		DIMSE: tenant.DIMSEReceiver{Port: 11112, AETitle: "ARCHIVE", Callers: []tenant.CallerRule{{CallingAETitle: "STORESCU"}},
			SOPClasses: []string{network.CTImageStorageUID}, TransferSyntaxes: []string{network.ExplicitVRLittleEndianUID}, Commitment: c},
		QuietPeriod: tenant.DefaultQuietPeriod, MaxOpenTime: tenant.DefaultMaxOpenTime, MaxFileBytes: tenant.DefaultMaxFileBytes}
	l, err := dimse.New(dimse.Config{Receiver: r, Sink: nopSink{}, Commitment: cfg})
	if err != nil {
		t.Fatal(err)
	}
	return l
}

var commitBlock = &tenant.Commitment{Callers: []tenant.CallerRule{{CallingAETitle: "MODALITY", AddressRange: "192.0.2.0/24"}}, Wait: time.Second}

// TestCommitmentIsClosedApartFromStoring guards the negotiation of a
// receiver with a storage commitment block (PS3.8 9.3.3.2): a caller
// admitted to store negotiates its storage classes and not the Storage
// Commitment class; a caller the block lists negotiates that class and is
// admitted though it may not store; a stranger is rejected; and the
// listener supports the class only with a block.
func TestCommitmentIsClosedApartFromStoring(t *testing.T) {
	l := commitListener(t, commitBlock, nil)
	store := dimse.Narrow(l, request("STORESCU"))
	if !slices.Contains(store, network.CTImageStorageUID) || slices.Contains(store, network.StorageCommitmentPushModelUID) {
		t.Errorf("a store caller negotiates %v", store)
	}
	asker := dimse.Narrow(l, request("MODALITY"))
	if !slices.Contains(asker, network.StorageCommitmentPushModelUID) || slices.Contains(asker, network.CTImageStorageUID) {
		t.Errorf("the commitment caller negotiates %v", asker)
	}
	if rj := dimse.Admit(l, request("MODALITY")); rj != nil {
		t.Errorf("the commitment caller is rejected: %+v", rj)
	}
	if rj := dimse.Admit(l, request("STRANGER")); rj == nil {
		t.Error("a stranger is admitted")
	}
	with := dimse.CommitmentSyntaxes(tenant.DIMSEReceiver{Commitment: commitBlock}, nil)
	without := dimse.CommitmentSyntaxes(tenant.DIMSEReceiver{}, nil)
	if !slices.Contains(with, network.StorageCommitmentPushModelUID) || len(without) != 0 {
		t.Errorf("supported with a block %v, without %v", with, without)
	}
}

// TestCommitmentRefusedWithoutService guards a listener given no service:
// an N-ACTION of the push model is answered with a failure, never
// acknowledged, whatever the receiver's block says.
func TestCommitmentRefusedWithoutService(t *testing.T) {
	l := commitListener(t, commitBlock, nil)
	_, err := dimse.HandleStorageCommitment(l, context.Background(), &network.StorageCommitmentRequest{TransactionUID: "2.25.1",
		Instances: []network.SOPInstanceReference{{SOPClassUID: network.CTImageStorageUID, SOPInstanceUID: "2.25.2"}}})
	if err == nil {
		t.Fatal("a listener without the service acknowledged a request")
	}
	var r *commitment.Refusal
	if errors.As(err, &r) {
		t.Errorf("refused as %v, want the service not served", r)
	}
}
