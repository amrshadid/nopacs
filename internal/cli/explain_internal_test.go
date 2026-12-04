// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/fault"
)

// TestDeletePreviewNamesTheHoldThatBlocksIt guards the preview of a delete a
// hold covers: it lists the hold as "Blocked by", and the command ends with the
// precondition error (exit 5) and the command that releases the hold, before
// any confirmation is asked; a delete no hold covers has neither.
func TestDeletePreviewNamesTheHoldThatBlocksIt(t *testing.T) {
	a := &app{}
	prev := &v1.DeletePreview{Counts: &v1.CorrectionCounts{Instances: 1, Bytes: 34436}, Holds: []string{"hold_a", "hold_b"}}
	var blocked string
	for _, p := range a.previewDetails(&v1.CorrectionTarget{PatientLabel: "pat-1"}, prev) {
		if p.Label == "Blocked by" {
			blocked = p.Value
		}
		if p.Label == "Bytes" && p.Value != "33.6 KiB" {
			t.Errorf("Bytes is %q, want a size as a person reads it", p.Value)
		}
	}
	if !strings.Contains(blocked, "hold hold_a, hold_b") {
		t.Errorf("Blocked by is %q", blocked)
	}
	err := heldRefusal("lab1", prev)
	if err == nil || fault.KindOf(err) != fault.Precondition || !strings.Contains(fault.Message(err), "nopacs hold release lab1 hold_a --reason TEXT") {
		t.Errorf("the refusal: %v", err)
	}
	if err := heldRefusal("lab1", &v1.DeletePreview{}); err != nil {
		t.Errorf("a delete no hold covers is refused: %v", err)
	}
	for _, p := range a.previewDetails(&v1.CorrectionTarget{PatientLabel: "pat-1"}, &v1.DeletePreview{Counts: &v1.CorrectionCounts{}}) {
		if p.Label == "Blocked by" {
			t.Errorf("a preview with no hold says it is blocked")
		}
	}
}

// TestStaleTokenIsToldByItsKindAndWords guards the match of the server's
// stale-token refusal: a precondition with those words, and nothing else.
func TestStaleTokenIsToldByItsKindAndWords(t *testing.T) {
	if !staleToken(fault.New(fault.Precondition, "the confirm token is not one this server's preview gave, or the target changed since")) ||
		staleToken(fault.New(fault.Invalid, "the confirm token is not one this server's preview gave")) {
		t.Error("the stale-token refusal is told by its kind and its words")
	}
}

// TestDeletePreviewCountsSendsNotInstances guards the line of a sender a
// delete's data was sent to: the server counts sends, so two sends of one
// instance read "2 sends of 1 instance", never "2 instances".
func TestDeletePreviewCountsSendsNotInstances(t *testing.T) {
	a := &app{}
	prev := &v1.DeletePreview{Counts: &v1.CorrectionCounts{Instances: 1}, SentTo: []*v1.PeerCopy{{Sender: "viewer", Instances: 2}}}
	var got string
	for _, p := range a.previewDetails(&v1.CorrectionTarget{PatientLabel: "pat-1"}, prev) {
		if p.Label == "Sent to viewer" {
			got = p.Value
		}
	}
	if !strings.HasPrefix(got, "2 sends of 1 instance (") {
		t.Errorf("the preview says %q, want 2 sends of 1 instance", got)
	}
	prev.SentTo[0].Instances = 1
	for _, p := range a.previewDetails(&v1.CorrectionTarget{PatientLabel: "pat-1"}, prev) {
		if p.Label == "Sent to viewer" && !strings.HasPrefix(p.Value, "1 instance (") {
			t.Errorf("one send of one instance says %q", p.Value)
		}
	}
}
