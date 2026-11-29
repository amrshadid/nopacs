package cli_test

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestSessionIngest guards "session ingest": a session's arrivals as a
// table and, under each, the scans it archived into; the line that says
// whether every arrival ended; the JSON document with the contract's names; a
// session that is not there is exit 4; and a path that is not
// <subject>/<session> is refused before anything is sent.
func TestSessionIngest(t *testing.T) {
	r := newArchiveRig(t)
	seedReceptions(r)

	res := r.run("session", "ingest", "lab1", "sub-xyz/ses-abc")
	for _, want := range []string{
		"ARRIVAL  RECEPTION  STEP  RECEIVED  ARCHIVED  DUPLICATE  QUARANTINED  SCANS  STARTED",
		"1        rcp-done   done  3         3         0          0            1      2026-11-17 14:00:00 +03:00",
		"Arrival 1 (rcp-done):\n  scan scan-aaaa: 3 instances now, 300 bytes\n",
		"Every arrival has ended.\n",
	} {
		if res.code != 0 || !strings.Contains(res.stdout, want) {
			t.Errorf("session ingest lacks %q (exit %d):\n%s", want, res.code, res.stdout)
		}
	}
	doc := document(t, r.run("session", "ingest", "lab1", "sub-xyz/ses-abc", "--json"))
	arrivals, _ := doc["arrivals"].([]any)
	if len(arrivals) != 1 || doc["settled"] != true || arrivals[0].(map[string]any)["reception"] != "rcp-done" {
		t.Errorf("session ingest --json: %v", doc)
	}
	if res := r.run("session", "ingest", "lab1", "sub-xyz/nothere"); res.code != 4 {
		t.Errorf("a session that is not there: %+v, want exit 4", res)
	}
	before := r.fake.Requests()
	for _, arg := range []string{"sub-xyz", "sub-xyz/ses-abc/scan", "Smith^John/ses-abc"} {
		if res := r.run("session", "ingest", "lab1", arg); res.code != 2 || res.stdout != "" {
			t.Errorf("session ingest %q: %+v, want a usage error (exit 2)", arg, res)
		}
	}
	if got := r.fake.Requests(); got != before {
		t.Errorf("%d requests were sent for a path that is not one", got-before)
	}
}

// TestWatchSessionSettled guards the line "watch" writes for a
// session_settled event: the arrival, the session's labels, how it ended,
// and what it brought, with the first arrival marked.
func TestWatchSessionSettled(t *testing.T) {
	r := jobRig(t)
	r.fake.QueueEvent("lab1", &v1.Event{Cursor: "s1", Time: timestamppb.New(fixedNow), Type: v1.EventType_EVENT_TYPE_SESSION_SETTLED,
		Payload: &v1.Event_SessionSettled{SessionSettled: &v1.SessionSettled{Reception: "rcp-1", Receiver: "scanner1", Arrival: 1, FirstArrival: true,
			SubjectLabel: "sub-01", SessionLabel: "ses-01", End: v1.ReceptionStep_RECEPTION_STEP_DONE,
			Counts: &v1.ReceptionCounts{FilesArchived: 5, FilesQuarantined: 1},
			Summary: &v1.IngestSummary{Scans: []*v1.IngestScan{{Label: "scan-a"}, {Label: "scan-b"}},
				Quarantined: []*v1.IngestQuarantine{{Code: v1.QuarantineReason_QUARANTINE_REASON_NOT_DICOM, Files: 1}}}}}})
	res := r.run("watch", "lab1", "--count", "1")
	if res.code != 0 || !strings.Contains(res.stdout, "session-settled") ||
		!strings.Contains(res.stdout, "arrival 1 of sub-01/ses-01 ended done: 2 scans, 5 files archived, 1 quarantined (the first)") {
		t.Errorf("watch of a settled event: %+v", res)
	}
}
