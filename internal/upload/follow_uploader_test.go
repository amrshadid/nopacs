// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
)

// TestFollowTellsAnUploaderItsHeldFilesByReason guards the follow for a key
// the quarantine is refused to, as an uploader's is: the reception is
// followed to its end as for any key, and its held files are told as a
// count by reason, read from the reception (quarantine_reasons), with no
// record id, path or command that shows a record, rather than failing
// the whole follow on the refused read of the records.
func TestFollowTellsAnUploaderItsHeldFilesByReason(t *testing.T) {
	fake, cl := followRig(t)
	since := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	fake.AddReception("lab1", &v1.Reception{Id: "rc-ct", Receiver: "web", StudyInstanceUid: ctSmallStudy, Step: v1.ReceptionStep_RECEPTION_STEP_QUARANTINED,
		StartTime: timestamppb.New(since.Add(time.Second)), KeyIds: []string{"upkey0000001"},
		Counts: &v1.ReceptionCounts{FilesReceived: 3, FilesQuarantined: 3}})
	for _, q := range []struct {
		id     string
		reason v1.QuarantineReason
	}{{"q-1", v1.QuarantineReason_QUARANTINE_REASON_DIFFERENT_FILE}, {"q-2", v1.QuarantineReason_QUARANTINE_REASON_DIFFERENT_FILE}, {"q-3", v1.QuarantineReason_QUARANTINE_REASON_BAD_LABEL}} {
		fake.AddQuarantined("lab1", &v1.QuarantinedFile{Id: q.id, Reception: "rc-ct", Receiver: "web", SopInstanceUid: "1.2.9." + q.id,
			Reason: q.reason, State: v1.QuarantineState_QUARANTINE_STATE_HELD, ContentKept: true}, "{}")
	}
	fake.FailWith(nopacsv1connect.QuarantineServiceListQuarantinedFilesProcedure, connect.CodePermissionDenied, "the key may not do this")

	f, err := Follow(t.Context(), cl, FollowOptions{Tenant: "lab1", Receiver: Receiver{Name: "web"}, Since: since, KeyID: "upkey0000001",
		Studies: []string{ctSmallStudy}, MatchUID: true, Paths: map[string]string{"1.2.9.q-1": "/data/a.dcm"}})
	if err != nil {
		t.Fatal(err)
	}
	if f.TimedOut || len(f.Receptions) != 1 {
		t.Fatalf("followed %+v", f)
	}
	held := f.Receptions[0].Held
	if len(held) != 2 || held[0].Files+held[1].Files != 3 {
		t.Fatalf("held %+v, want two reasons, three files", held)
	}
	for _, h := range held {
		if h.ID != "" || h.Path != "" || h.Show != "" || h.Words == "" || !strings.Contains(h.Next, "nopacs quarantine list lab1 --reception rc-ct") {
			t.Errorf("held by reason %+v", h)
		}
	}
}
