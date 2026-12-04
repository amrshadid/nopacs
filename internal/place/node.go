// SPDX-License-Identifier: Apache-2.0

package place

import (
	"strings"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// NodeCredentialContext is what a DICOMweb node's sealed credential is
// bound to: the tenant's id and the node's name, so a sealed credential
// copied to another node's row, a sender's or another tenant's, does not
// open there (package secret: the context is part of what the seal
// authenticates). Whatever opens it to ask the node uses the same context.
func NodeCredentialContext(tenantID, node string) string {
	return "tenant/" + tenantID + "/node/" + node + "/credential"
}

// SealNodeCredential seals a DICOMweb node's credential for its row
// (NodeCredentialContext). A sealed credential longer than a store keeps is
// the server's fault.
func SealNodeCredential(k Sealer, tenantID, node, credential string) ([]byte, error) {
	sealed, err := k.Seal(NodeCredentialContext(tenantID, node), []byte(credential))
	if err != nil {
		return nil, fault.Wrap(fault.Internal, err, "place: the node's credential could not be sealed")
	}
	if len(sealed) > tenant.MaxSealedCredentialLength {
		return nil, fault.New(fault.Internal, "place: a sealed credential is longer than the store keeps")
	}
	return sealed, nil
}

// RetrieveSelectionContext is what a retrieve job's sealed selection is
// bound to: the tenant's id and the job's id, so a selection copied to
// another job's row does not open there.
func RetrieveSelectionContext(tenantID, job string) string {
	return "tenant/" + tenantID + "/job/" + job + "/selection"
}

// SealRetrieveSelection seals the original Study Instance UIDs a retrieve
// job asks a node for, in the order of its units, for the job's row
// (RetrieveSelectionContext). They are original identifiers: sealed, the
// database holds nothing an original could be read from without the
// installation key.
func SealRetrieveSelection(k Sealer, tenantID, job string, studyUIDs []string) ([]byte, error) {
	sealed, err := k.Seal(RetrieveSelectionContext(tenantID, job), []byte(strings.Join(studyUIDs, "\\")))
	if err != nil {
		return nil, fault.Wrap(fault.Internal, err, "place: the retrieve's selection could not be sealed")
	}
	if len(sealed) > tenant.MaxSealedSelectionLength {
		return nil, fault.New(fault.Internal, "place: a sealed selection is longer than the store keeps")
	}
	return sealed, nil
}

// OpenRetrieveSelection opens a retrieve job's sealed selection, the
// original Study Instance UIDs in the order of its units. A selection
// sealed for another job, or damaged, is an Internal fault.
func OpenRetrieveSelection(k Keys, tenantID, job string, sealed []byte) ([]string, error) {
	plain, err := k.Open(RetrieveSelectionContext(tenantID, job), sealed)
	if err != nil {
		return nil, fault.Wrap(fault.Internal, err, "place: the retrieve's selection could not be opened")
	}
	if len(plain) == 0 {
		return nil, fault.New(fault.Internal, "place: the retrieve's selection is empty")
	}
	return strings.Split(string(plain), "\\"), nil
}
