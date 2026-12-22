// SPDX-License-Identifier: Apache-2.0

package api

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestDeleteRefusesANotesReason guards a person's delete request whose
// reason begins as the deletes of a rejection note do (IHE RAD-66): it is
// refused on its reason field before anything is prepared, so it can never
// be read as a note's; another reason is taken.
func TestDeleteRefusesANotesReason(t *testing.T) {
	target := tenant.CorrectionTarget{Patient: "pat-1", Study: "stu-1", Series: "ser-1"}
	err := checkDelete(&v1.DeleteRequest{Reason: tenant.TitleQuality.DeleteReason()}, target)
	if fault.KindOf(err) != fault.Invalid || !strings.Contains(fault.Message(err), "reason") ||
		!strings.Contains(fault.Message(err), tenant.RejectionReasonPrefix) {
		t.Errorf("a delete with a note's reason: %v, want Invalid on reason naming %q", err, tenant.RejectionReasonPrefix)
	}
	if err := checkDelete(&v1.DeleteRequest{Reason: "the scanner sent a test image", Confirm: "token"}, target); err != nil {
		t.Errorf("a delete with a person's reason: %v, want taken", err)
	}
}
