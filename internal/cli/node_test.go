// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"strings"
	"testing"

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
