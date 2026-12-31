// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestNodeCommands guards the node, query, retrieve and job report commands
// end to end against the fake: "node create" sends a DIMSE node's fields
// and a DICOMweb node's credential from its environment variable, never an
// argument, and "show" never prints it; flags of both types are refused
// before anything is sent (exit 2); "node echo" says the node answered;
// "query" prints the node's matches as a table and --hide blanks an
// attribute; "retrieve" needs --study or --from-query and a reason, and
// says how to follow the job; "node update --allow-identified" sends the
// mark; "job report" prints each study's counts, why one differs, its
// quarantine reasons and missing UIDs, files of another study refused, and
// what a masked key is not shown.
func TestNodeCommands(t *testing.T) {
	r := newArchiveRig(t)
	res := r.run("node", "create", "lab1", "pacs", "--host", "pacs.lab.example", "--port", "104", "--called-aet", "PACS", "--calling-aet", "NOPACS",
		"--receiver", "scanner")
	if res.code != 0 || !strings.Contains(res.stdout, "PACS at pacs.lab.example:104") || !strings.Contains(res.stdout, "dimse, move") {
		t.Fatalf("node create: %+v", res)
	}
	r.env["CLOUD_TOKEN"] = "tok-123"
	res = r.run("node", "create", "lab1", "cloud", "--url", "https://dicom.lab.example/dicom-web", "--authentication", "bearer",
		"--credential-env", "CLOUD_TOKEN", "--receiver", "pulled")
	if res.code != 0 || strings.Contains(res.stdout, "tok-123") || r.fake.NodeCredential("lab1", "cloud") != "tok-123" {
		t.Fatalf("node create dicomweb: %+v, credential %q", res, r.fake.NodeCredential("lab1", "cloud"))
	}
	if res := r.run("node", "show", "lab1", "cloud"); res.code != 0 || strings.Contains(res.stdout, "tok-123") || !strings.Contains(res.stdout, "a credential is held") {
		t.Errorf("node show: %+v", res)
	}
	if res := r.run("node", "create", "lab1", "mixed", "--host", "h", "--url", "https://x.example", "--receiver", "scanner"); res.code != 2 {
		t.Errorf("node create of both types: %+v, want exit 2", res)
	}
	if res := r.run("node", "list", "lab1"); res.code != 0 || strings.Index(res.stdout, "cloud") > strings.Index(res.stdout, "pacs") {
		t.Errorf("node list: %+v", res)
	}
	if res := r.run("node", "update", "lab1", "pacs", "--allow-identified"); res.code != 0 || !strings.Contains(res.stdout, "Allow identified") ||
		!strings.Contains(res.stdout, "yes") {
		t.Errorf("node update --allow-identified: %+v", res)
	}
	if res := r.run("node", "echo", "lab1", "pacs"); res.code != 0 || !strings.Contains(res.stdout, "answered") {
		t.Errorf("node echo: %+v", res)
	}
	r.fake.SetQueryMatches([]*v1.QueryMatch{{Attributes: []*v1.QueryAttribute{
		{Tag: "00100010", Keyword: "PatientName", Value: "DOE^JOHN"}, {Tag: "0020000D", Keyword: "StudyInstanceUID", Value: "1.2.3"}}}})
	q := r.run("node", "query", "lab1", "pacs", `PatientName == "DOE^JOHN"`)
	if q.code != 0 || !strings.Contains(q.stdout, "DOE^JOHN") || !strings.Contains(q.stdout, "1 matches") || !strings.Contains(q.stdout, "StudyInstanceUID") {
		t.Errorf("query: %+v", q)
	}
	if q := r.run("node", "query", "lab1", "pacs", "--hide", "PatientName"); q.code != 0 || strings.Contains(q.stdout, "DOE^JOHN") {
		t.Errorf("query --hide: %+v", q)
	}
	if res := r.run("node", "retrieve", "lab1", "pacs", "--reason", "trial intake"); res.code != 2 {
		t.Errorf("retrieve with no studies: %+v, want exit 2", res)
	}
	if res := r.run("node", "retrieve", "lab1", "pacs", "--study", "1.2.3"); res.code != 2 {
		t.Errorf("retrieve with no reason: %+v, want exit 2", res)
	}
	doc := document(t, r.run("node", "retrieve", "lab1", "pacs", "--study", "1.2.3,1.2.4", "--reason", "trial intake", "--json"))
	job, _ := doc["job"].(map[string]any)
	id, _ := job["id"].(string)
	if id == "" || doc["studies"] != "2" {
		t.Fatalf("retrieve --json: %v", doc)
	}
	r.fake.SetRetrieveReport("lab1", id, &v1.RetrieveReport{Studies: []*v1.RetrieveStudyReport{
		{Unit: 0, ArchivedStudyInstanceUid: "2.25.1", State: v1.RetrieveStudyState_RETRIEVE_STUDY_STATE_DONE, Expected: 3, NodeCompleted: 3,
			Received: 3, Archived: 2, Quarantined: 1, Differs: true, Detail: "files of the study were held in quarantine",
			QuarantinedByReason: []*v1.RetrieveQuarantineCount{{Reason: v1.QuarantineReason_QUARANTINE_REASON_BURNED_IN_RISK, Files: 1}},
			MissingInstanceUids: []string{"2.25.9"}, PatientLabel: "pat-01", StudyLabel: "stu-1", Foreign: 2},
		{Unit: 1, State: v1.RetrieveStudyState_RETRIEVE_STUDY_STATE_DONE, Withheld: true},
	}})
	rep := r.run("job", "report", "lab1", id)
	for _, want := range []string{"2.25.1", "pat-01/stu-1", "differs", "held in quarantine", "quarantined as burned_in_risk", "missing 2.25.9",
		"2 files of another study refused", "not shown to a masked key"} {
		if rep.code != 0 || !strings.Contains(rep.stdout, want) {
			t.Errorf("job report lacks %q: %+v", want, rep)
		}
	}
	if res := r.run("job", "show", "lab1", id); res.code != 0 || !strings.Contains(res.stdout, "node pacs by") {
		t.Errorf("job show of a retrieve: %+v", res)
	}
}

// TestNodePullWindowCommands guards when and how fast studies are pulled
// in, on the command line: "node create" sends each --pull-window, the zone
// and the rate, which "show" reads back in the same words; a change of
// another flag names none of them; --no-pull-windows removes the windows;
// a window that cannot be read is refused before anything is sent (exit 2);
// and a retrieve and "job show" say what the studies wait for and until when.
func TestNodePullWindowCommands(t *testing.T) {
	r := newArchiveRig(t)
	create := []string{"node", "create", "lab1", "pacs", "--host", "pacs.lab.example", "--port", "104", "--called-aet", "PACS", "--calling-aet", "NOPACS",
		"--receiver", "scanner"}
	if res := r.run(append(create, "--pull-window", "someday 19:00-06:00")...); res.code != 2 || !strings.Contains(res.stderr, "a pull window is written") {
		t.Errorf("a window that cannot be read: %+v, want exit 2", res)
	}
	res := r.run(append(create, "--pull-window", "mon-fri 19:00-06:00", "--pull-window", "sat,sun 00:00-24:00", "--pull-time-zone", "Europe/Paris",
		"--max-studies-per-hour", "40")...)
	if res.code != 0 {
		t.Fatalf("node create: %+v", res)
	}
	shows := func(what string, res result, want ...string) {
		t.Helper()
		for _, w := range want {
			if res.code != 0 || !strings.Contains(res.stdout, w) {
				t.Errorf("%s lacks %q: %+v", what, w, res)
			}
		}
	}
	shows("node show", r.run("node", "show", "lab1", "pacs"), "mon-fri 19:00-06:00", "sat,sun 00:00-24:00", "Europe/Paris", "at most 40 studies in any hour")
	r.must("node", "update", "lab1", "pacs", "--max-associations", "3")
	shows("node show after another change", r.run("node", "show", "lab1", "pacs"), "mon-fri 19:00-06:00", "Europe/Paris", "at most 40 studies in any hour")
	if res := r.run("node", "update", "lab1", "pacs", "--no-pull-windows", "--pull-window", "mon 01:00-02:00"); res.code != 2 {
		t.Errorf("windows given and removed at once: %+v, want exit 2", res)
	}
	r.must("node", "update", "lab1", "pacs", "--no-pull-windows", "--max-studies-per-hour", "0")
	shows("node show after the removal", r.run("node", "show", "lab1", "pacs"), "at any time", "no bound")

	r.fake.AddJob("lab1", &v1.Job{Id: "job_waits", State: v1.JobState_JOB_STATE_QUEUED, Reason: "waiting for its window",
		Kind: &v1.Job_Retrieve{Retrieve: &v1.RetrieveJob{Node: "pacs", Receiver: "scanner", Studies: 2, WaitsUntil: timestamppb.New(fixedNow.Add(5 * time.Hour))}}})
	shows("job show", r.run("job", "show", "lab1", "job_waits"), "waiting for its window", "Waits until", fixedNow.Add(5*time.Hour).In(zone).Format("15:04"))
	r.fake.SetRetrieveWait("waiting for its window", fixedNow.Add(5*time.Hour))
	shows("node retrieve", r.run("node", "retrieve", "lab1", "pacs", "--study", "1.2.3", "--reason", "trial intake"),
		"the studies are waiting for its window, until ", fixedNow.Add(5*time.Hour).In(zone).Format("15:04"))
}
