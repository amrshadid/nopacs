// SPDX-License-Identifier: Apache-2.0

package api

import (
	"strings"
	"testing"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestQuarantineReasonsMatchTheContract guards that every reason the
// contract names maps to the reason the store keeps, so a held file is never
// answered as UNSPECIFIED.
func TestQuarantineReasonsMatchTheContract(t *testing.T) {
	t.Parallel()
	for n, name := range v1.QuarantineReason_name {
		if v1.QuarantineReason(n) == v1.QuarantineReason_QUARANTINE_REASON_UNSPECIFIED {
			continue
		}
		r := tenant.QuarantineReason(strings.ToLower(strings.TrimPrefix(name, "QUARANTINE_REASON_")))
		if got, ok := reasons[r]; !ok || got != v1.QuarantineReason(n) {
			t.Errorf("the store's %q answers as %v, want %s", r, got, name)
		}
	}
}

// TestScrubFindingKindsMatchTheContract guards that every kind of finding the
// store keeps is answered as its own contract value.
func TestScrubFindingKindsMatchTheContract(t *testing.T) {
	t.Parallel()
	for _, k := range tenant.ScrubFindingKinds() {
		if findingKinds[k] == v1.ScrubFindingKind_SCRUB_FINDING_KIND_UNSPECIFIED {
			t.Errorf("the finding kind %q is answered as UNSPECIFIED", k)
		}
	}
	m := findingMessage(tenant.ScrubFinding{Kind: tenant.FindingRecordUnauthenticated, Storage: "s", Key: "k"})
	if m.GetKind() != v1.ScrubFindingKind_SCRUB_FINDING_KIND_RECORD_UNAUTHENTICATED {
		t.Errorf("answered as %v", m.GetKind())
	}
}

// TestMPPSExpiredEventIsAnswered guards that an mpps_expired event carries
// its payload, naming the procedure step, not an empty event.
func TestMPPSExpiredEventIsAnswered(t *testing.T) {
	t.Parallel()
	e := tenant.Event{Cursor: "c", Type: tenant.EventMPPSExpired, Time: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC),
		Payload: &tenant.MPPSExpiredEvent{MPPSEvent: tenant.MPPSEvent{Receiver: "rx", MPPS: "2.25.7", Modality: "CT"}}}
	m := eventMessage("lab1", e)
	got := m.GetMppsExpired()
	if m.GetType() != v1.EventType_EVENT_TYPE_MPPS_EXPIRED || got == nil || got.GetMpps() != "2.25.7" || got.GetReceiver() != "rx" {
		t.Fatalf("answered as %v", m)
	}
}

// TestCorrectionMessageNamesWhoWasSentTo guards that a correction read back
// lists the senders its data went to, as the preview did.
func TestCorrectionMessageNamesWhoWasSentTo(t *testing.T) {
	t.Parallel()
	c := tenant.Correction{ID: "c1", SentTo: []tenant.PeerCopy{{Sender: "pacs", Instances: 3}}}
	m := correctionMessage(c, false)
	if len(m.GetSentTo()) != 1 || m.GetSentTo()[0].GetSender() != "pacs" || m.GetSentTo()[0].GetInstances() != 3 {
		t.Fatalf("sent_to is %v", m.GetSentTo())
	}
}
