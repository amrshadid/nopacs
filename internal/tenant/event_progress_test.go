// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/reception"
)

// TestReceptionProgressDueCountsFromStepAndLastEvent guards when a
// reception's progress event is due: only while receiving or identified,
// never before ReceptionProgressInterval has passed since its step or its
// last progress event, whichever is later, and from then on.
func TestReceptionProgressDueCountsFromStepAndLastEvent(t *testing.T) {
	t0 := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	r := Reception{State: reception.Receiving, StepTime: t0}
	cases := []struct {
		name      string
		state     reception.State
		last, now time.Duration
		want      bool
	}{
		{"within the interval of the step", reception.Receiving, -1, 4 * time.Second, false},
		{"at the interval of the step", reception.Receiving, -1, 5 * time.Second, true},
		{"within the interval of the last event", reception.Receiving, 6 * time.Second, 10 * time.Second, false},
		{"at the interval of the last event", reception.Receiving, 6 * time.Second, 11 * time.Second, true},
		{"a last event before the step", reception.Identified, -10 * time.Second, 3 * time.Second, false},
		{"archiving, past the interval", reception.Identified, -1, time.Minute, true},
		{"complete", reception.Complete, -1, time.Minute, false},
		{"archived", reception.Archived, -1, time.Minute, false},
		{"done", reception.Done, -1, time.Minute, false},
		{"failed", reception.Failed, -1, time.Minute, false},
	}
	for _, c := range cases {
		r.State = c.state
		var last time.Time
		if c.last != -1 {
			last = t0.Add(c.last)
		}
		if got := ReceptionProgressDue(r, last, t0.Add(c.now)); got != c.want {
			t.Errorf("%s: due is %v, want %v", c.name, got, c.want)
		}
	}
}

// TestReceptionProgressEventHoldsItsCounts guards the payload: a
// reception's id, receiver, arrival, step and counts, read back as written,
// and a step that takes no progress refused.
func TestReceptionProgressEventHoldsItsCounts(t *testing.T) {
	r := Reception{ID: "rc-1", Receiver: "scanner1", Arrival: 2, State: reception.Receiving,
		Counts: ReceptionCounts{FilesReceived: 812, BytesReceived: 9000, FilesArchived: 790, FilesQuarantined: 2}}
	at := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	e, err := ReceptionProgressEvent(r, at)
	if err != nil {
		t.Fatal(err)
	}
	p, ok := DecodeEvent(e.Type(), e.Payload())
	got, isProgress := p.(*ReceptionProgressed)
	if !ok || !isProgress || e.Type() != EventReceptionProgress {
		t.Fatalf("the event reads back as %T (%v)", p, ok)
	}
	if got.Reception != "rc-1" || got.Receiver != "scanner1" || got.Arrival != 2 || got.Step != reception.Receiving ||
		got.Counts != EventCounts(r.Counts) {
		t.Errorf("the payload is %+v", got)
	}
	r.State = reception.Archived
	if _, err := ReceptionProgressEvent(r, at); err == nil {
		t.Error("a progress event of an archived reception was made")
	}
}
