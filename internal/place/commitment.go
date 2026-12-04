// SPDX-License-Identifier: Apache-2.0

package place

import (
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// CommitmentRequestContext is what a storage commitment request's sealed
// copy is bound to: the tenant's id, the receiver's name and the
// commitment's id, so a copy moved to another commitment's row, another
// receiver's or another tenant's does not open there.
func CommitmentRequestContext(tenantID, receiver, commitment string) string {
	return "tenant/" + tenantID + "/receiver/" + receiver + "/commitment/" + commitment + "/request"
}

// SealCommitmentRequest seals a storage commitment request's own values
// (its Transaction UID and its references as received) for its row
// (CommitmentRequestContext). At a receiver that de-identifies they are
// original identifiers: sealed, the database holds nothing an original
// could be read from without the installation key.
func SealCommitmentRequest(k Sealer, tenantID, receiver, commitment string, plain []byte) ([]byte, error) {
	sealed, err := k.Seal(CommitmentRequestContext(tenantID, receiver, commitment), plain)
	if err != nil {
		return nil, fault.Wrap(fault.Internal, err, "place: the commitment request could not be sealed")
	}
	if len(sealed) > tenant.MaxSealedCommitmentRequest {
		return nil, fault.New(fault.Internal, "place: a sealed commitment request is longer than the store keeps")
	}
	return sealed, nil
}

// OpenCommitmentRequest opens a storage commitment request's sealed copy.
// One sealed for another commitment, or damaged, is an Internal fault.
func OpenCommitmentRequest(k Keys, tenantID, receiver, commitment string, sealed []byte) ([]byte, error) {
	plain, err := k.Open(CommitmentRequestContext(tenantID, receiver, commitment), sealed)
	if err != nil {
		return nil, fault.Wrap(fault.Internal, err, "place: the commitment request could not be opened")
	}
	return plain, nil
}
