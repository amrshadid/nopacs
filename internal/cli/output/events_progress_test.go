// SPDX-License-Identifier: Apache-2.0

package output

import (
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestReceptionProgressIsOneLine guards the words of a reception's progress
// in a followed feed: its id, receiver, arrival, counts and step on one
// line, the duplicates only when there are some, rather than the empty line
// a type without words gets.
func TestReceptionProgressIsOneLine(t *testing.T) {
	p := &v1.ReceptionProgressed{Reception: "rc-1", Receiver: "scanner1", Arrival: 1, Step: v1.ReceptionStep_RECEPTION_STEP_RECEIVING,
		Counts: &v1.ReceptionCounts{FilesReceived: 812, FilesArchived: 790, FilesQuarantined: 2}}
	e := &v1.Event{Payload: &v1.Event_ReceptionProgress{ReceptionProgress: p}}
	if got, want := EventSummary(e), "reception rc-1 scanner1 #1: 812 received, 790 archived, 2 quarantined (receiving)"; got != want {
		t.Errorf("the line is %q, want %q", got, want)
	}
	p.Step, p.Counts.FilesDuplicate = v1.ReceptionStep_RECEPTION_STEP_IDENTIFIED, 3
	if got, want := EventSummary(e), "reception rc-1 scanner1 #1: 812 received, 790 archived, 3 duplicate, 2 quarantined (identified)"; got != want {
		t.Errorf("the line is %q, want %q", got, want)
	}
}
