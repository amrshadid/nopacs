// SPDX-License-Identifier: Apache-2.0

package place

import (
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// WorklistStepContext is what a worklist step's sealed value is bound to:
// the tenant's id and the step's id, so a value moved to another step's
// row, or another tenant's, does not open.
func WorklistStepContext(tenantID, step string) string {
	return "tenant/" + tenantID + "/worklist/" + step
}

// SealWorklistStep seals a step's attributes (DICOM JSON, at most
// tenant.MaxWorklistStepBytes) with the installation key under
// WorklistStepContext: they are a patient's and an order's values as the
// ordering system holds them, never de-identified.
func SealWorklistStep(k Sealer, tenantID, step string, plain []byte) ([]byte, error) {
	if len(plain) > tenant.MaxWorklistStepBytes {
		return nil, fault.New(fault.Invalid, "a worklist step's attributes are at most 32 KiB")
	}
	sealed, err := k.Seal(WorklistStepContext(tenantID, step), plain)
	if err != nil {
		return nil, fault.Wrap(fault.Internal, err, "place: the worklist step could not be sealed")
	}
	if len(sealed) > tenant.MaxSealedWorklistStep {
		return nil, fault.New(fault.Internal, "place: a sealed worklist step is longer than the store keeps")
	}
	return sealed, nil
}

// OpenWorklistStep opens a step's sealed value. One sealed for another
// step, or damaged, is an Internal fault.
func OpenWorklistStep(k Keys, tenantID, step string, sealed []byte) ([]byte, error) {
	plain, err := k.Open(WorklistStepContext(tenantID, step), sealed)
	if err != nil {
		return nil, fault.Wrap(fault.Internal, err, "place: the worklist step could not be opened")
	}
	return plain, nil
}
