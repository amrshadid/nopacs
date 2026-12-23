// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
)

// TestPersonsReasonNeverReadsAsANotes guards the reason of a correction a
// person makes: one that begins as the deletes of a rejection note do
// (IHE RAD-66; RejectionTitle.DeleteReason) is refused, so a person's delete
// is never read, in a record, a list or a restore, as a note's, while the
// same reason on a delete a note makes is taken.
func TestPersonsReasonNeverReadsAsANotes(t *testing.T) {
	noteReason := TitleQuality.DeleteReason()
	if !strings.HasPrefix(noteReason, RejectionReasonPrefix) {
		t.Fatalf("a note's delete reason %q does not begin with %q", noteReason, RejectionReasonPrefix)
	}
	for _, r := range []string{noteReason, RejectionReasonPrefix + "anything"} {
		if err := ValidatePersonsReason(r); fault.KindOf(err) != fault.Invalid {
			t.Errorf("a person's reason %q: %v, want Invalid", r, err)
		}
	}
	for _, r := range []string{"the scanner sent a test image", "Rejected: by the radiologist", "not rejected: kept"} {
		if err := ValidatePersonsReason(r); err != nil {
			t.Errorf("a person's reason %q: %v, want taken", r, err)
		}
	}
	p := CorrectionPrepare{ID: "01j00000000000000000000000", Kind: record.KindDelete,
		Target: CorrectionTarget{Patient: "pat-1", Study: "stu-1", Series: "ser-1"}, Reason: noteReason, Confirm: "token", Now: time.Unix(1_800_000_000, 0).UTC()}
	if err := p.Validate(); fault.KindOf(err) != fault.Invalid || !strings.Contains(fault.Message(err), RejectionReasonPrefix) {
		t.Errorf("a person's delete with a note's reason: %v, want Invalid naming %q", err, RejectionReasonPrefix)
	}
	p.Rejection = &RejectionOrigin{ID: "01j00000000000000000000001", Ords: []int{1}}
	if err := p.Validate(); err != nil {
		t.Errorf("a note's delete with its reason: %v, want valid", err)
	}
	b := DeleteBatchQueue{ID: "01j00000000000000000000002", Targets: []CorrectionTarget{p.Target}, Reason: noteReason, Max: 10,
		Confirm: "x", Now: p.Now}
	if err := b.Validate(); fault.KindOf(err) != fault.Invalid || !strings.Contains(fault.Message(err), RejectionReasonPrefix) {
		t.Errorf("a batch delete with a note's reason: %v, want Invalid naming %q", err, RejectionReasonPrefix)
	}
}
