// SPDX-License-Identifier: Apache-2.0

package api

import (
	"testing"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestReceptionProgressEventIsAnswered guards that a reception_progress
// event carries its payload as the contract writes it, with its type, step
// and counts, not an empty event a client would skip, and that a Watch
// filter may name its type.
func TestReceptionProgressEventIsAnswered(t *testing.T) {
	t.Parallel()
	e := tenant.Event{Cursor: "c", Type: tenant.EventReceptionProgress, Time: time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC),
		Payload: &tenant.ReceptionProgressed{Reception: "rc-1", Receiver: "scanner1", Arrival: 1, Step: reception.Identified,
			Counts: tenant.EventCounts{FilesReceived: 812, BytesReceived: 8120, FilesArchived: 790, FilesQuarantined: 2}}}
	m := eventMessage("lab1", e)
	got := m.GetReceptionProgress()
	if m.GetType() != v1.EventType_EVENT_TYPE_RECEPTION_PROGRESS || got == nil || got.GetReception() != "rc-1" ||
		got.GetReceiver() != "scanner1" || got.GetArrival() != 1 || got.GetStep() != v1.ReceptionStep_RECEPTION_STEP_IDENTIFIED ||
		got.GetCounts().GetFilesReceived() != 812 || got.GetCounts().GetBytesReceived() != 8120 ||
		got.GetCounts().GetFilesArchived() != 790 || got.GetCounts().GetFilesQuarantined() != 2 {
		t.Fatalf("answered as %v", m)
	}
	types, err := eventTypesOf([]v1.EventType{v1.EventType_EVENT_TYPE_RECEPTION_PROGRESS})
	if err != nil || len(types) != 1 || types[0] != tenant.EventReceptionProgress {
		t.Fatalf("the filter reads as %v (%v)", types, err)
	}
}
