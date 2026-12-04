// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestStudyIngest guards "study ingest": a study's arrivals as a
// table and, under each, the series it archived into; the line that says
// whether every arrival ended; the JSON document with the contract's names; a
// study that is not there is exit 4; and a path that is not
// <patient>/<study> is refused before anything is sent.
func TestStudyIngest(t *testing.T) {
	r := newArchiveRig(t)
	seedReceptions(r)

	res := r.run("study", "ingest", "lab1", "pat-xyz/stu-abc")
	for _, want := range []string{
		"ARRIVAL  RECEPTION  STEP  RECEIVED  ARCHIVED  DUPLICATE  QUARANTINED  SERIES  STARTED",
		"1        rcp-done   done  3         3         0          0            1       2026-11-17 14:00:00 +03:00",
		"Arrival 1 (rcp-done):\n  series ser-aaaa: 3 instances now, 300 B\n",
		"Every arrival has ended.\n",
	} {
		if res.code != 0 || !strings.Contains(res.stdout, want) {
			t.Errorf("study ingest lacks %q (exit %d):\n%s", want, res.code, res.stdout)
		}
	}
	doc := document(t, r.run("study", "ingest", "lab1", "pat-xyz/stu-abc", "--json"))
	arrivals, _ := doc["arrivals"].([]any)
	if len(arrivals) != 1 || doc["settled"] != true || arrivals[0].(map[string]any)["reception"] != "rcp-done" {
		t.Errorf("study ingest --json: %v", doc)
	}
	if res := r.run("study", "ingest", "lab1", "pat-xyz/nothere"); res.code != 4 {
		t.Errorf("a study that is not there: %+v, want exit 4", res)
	}
	before := r.fake.Requests()
	for _, arg := range []string{"pat-xyz", "pat-xyz/stu-abc/series", "Smith^John/stu-abc"} {
		if res := r.run("study", "ingest", "lab1", arg); res.code != 2 || res.stdout != "" {
			t.Errorf("study ingest %q: %+v, want a usage error (exit 2)", arg, res)
		}
	}
	if got := r.fake.Requests(); got != before {
		t.Errorf("%d requests were sent for a path that is not one", got-before)
	}
}

// TestWatchStudySettled guards the line "watch" writes for a
// study_settled event: the arrival, the study's labels, how it ended,
// and what it brought, with the first arrival marked.
func TestWatchStudySettled(t *testing.T) {
	r := jobRig(t)
	r.fake.QueueEvent("lab1", &v1.Event{Cursor: "s1", Time: timestamppb.New(fixedNow), Type: v1.EventType_EVENT_TYPE_STUDY_SETTLED,
		Payload: &v1.Event_StudySettled{StudySettled: &v1.StudySettled{Reception: "rcp-1", Receiver: "scanner1", Arrival: 1, FirstArrival: true,
			PatientLabel: "pat-01", StudyLabel: "stu-01", End: v1.ReceptionStep_RECEPTION_STEP_DONE,
			Counts: &v1.ReceptionCounts{FilesArchived: 5, FilesQuarantined: 1},
			Summary: &v1.IngestSummary{Series: []*v1.IngestSeries{{Label: "ser-a"}, {Label: "ser-b"}},
				Quarantined: []*v1.IngestQuarantine{{Code: v1.QuarantineReason_QUARANTINE_REASON_NOT_DICOM, Files: 1}}}}}})
	res := r.run("tenant", "watch", "lab1", "--count", "1")
	if res.code != 0 || !strings.Contains(res.stdout, "study-settled") ||
		!strings.Contains(res.stdout, "arrival 1 of pat-01/stu-01 ended done: 2 series, 5 files archived, 1 quarantined (the first)") {
		t.Errorf("watch of a settled event: %+v", res)
	}
}
