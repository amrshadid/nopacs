// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestTransferCommands guards the transfer commands' flow: a missing --to, a
// reference of more than two labels and a missing reason are refused before
// anything is sent; --preview shows what the transfer covers, the receiver
// and whether it de-identifies, and makes no job; a copy starts at once and
// names how to follow it; a move without --yes and with no terminal moves
// nothing (exit 2), and with --yes starts; a second transfer of the patient
// while one runs is refused (exit 5); show and list answer what was made, in
// a table and as JSON. The preview, the answer and show each say that topics
// are carried.
func TestTransferCommands(t *testing.T) {
	r := newRig(t)
	r.must("tenant", "create", "lab1")
	r.must("tenant", "create", "lab2")
	before := r.fake.Requests()
	for _, args := range [][]string{
		{"transfer", "create", "lab1", "pat-a", "--reason", "x"},
		{"transfer", "create", "lab1", "pat-a/stu-1/series", "--to", "lab2", "--reason", "x"},
		{"transfer", "create", "lab1", "pat-a", "--to", "lab2", "--reason", " "},
		{"transfer", "create", "lab1", "pat-a", "--to", "lab2"},
	} {
		if res := r.run(args...); res.code != 2 {
			t.Errorf("nopacs %v: %+v, want exit 2", args, res)
		}
	}
	if got := r.fake.Requests(); got != before {
		t.Errorf("refused commands sent %d requests", got-before)
	}
	res := r.run("transfer", "create", "lab1", "pat-a/stu-1", "--to", "lab2", "--reason", "study belongs to lab2", "--preview")
	if res.code != 0 || !strings.Contains(res.stdout, "Instances") || !strings.Contains(res.stdout, "xfer") || !strings.Contains(res.stdout, "de-identifies") {
		t.Errorf("a preview: %+v", res)
	}
	const topics = "carried: the rows in the target get the topics of the rows they come from"
	if !strings.Contains(res.stdout, "Topics:") || !strings.Contains(res.stdout, topics) || strings.Contains(res.stdout, "start with none") {
		t.Errorf("a preview does not say that topics are carried: %s", res.stdout)
	}
	if !strings.Contains(res.stdout, "Dataset snapshots:") || !strings.Contains(res.stdout, "not carried: they stay in the source") {
		t.Errorf("a preview does not say that dataset snapshots are not carried: %s", res.stdout)
	}
	if out := mustOut(r, "transfer", "list", "lab1"); strings.Contains(out, "pat-a") {
		t.Errorf("a preview made a transfer: %s", out)
	}
	out := mustOut(r, "transfer", "create", "lab1", "pat-a/stu-1", "--to", "lab2", "--via", "from-lab1", "--reason", "study belongs to lab2")
	if !strings.Contains(out, "transfer job_1 is queued: 3 instances to tenant lab2") || !strings.Contains(out, "nopacs transfer show lab1 job_1") ||
		!strings.Contains(out, "topics are "+topics) {
		t.Errorf("the transfer said %q", out)
	}
	if res := r.run("transfer", "create", "lab1", "pat-a", "--to", "lab2", "--move", "--reason", "x", "--yes"); res.code != 5 {
		t.Errorf("a move while a transfer of the patient runs: %+v, want exit 5", res)
	}
	r.must("tenant", "create", "lab3")
	res = r.run("transfer", "create", "lab1", "pat-b", "--to", "lab3", "--move", "--reason", "consent moved")
	if res.code != 2 || !strings.Contains(res.stderr, "nothing was moved") {
		t.Errorf("a move without --yes: %+v", res)
	}
	out = mustOut(r, "transfer", "create", "lab1", "pat-b", "--to", "lab3", "--move", "--reason", "consent moved", "--yes")
	if !strings.Contains(out, "transfer job_2 is queued") {
		t.Errorf("the move said %q", out)
	}
	if res := r.run("transfer", "create", "lab1", "pat-b", "--to", "lab3", "--reason", "again", "--yes"); res.code != 5 {
		t.Errorf("a second transfer of the patient: %+v, want exit 5", res)
	}
	show := mustOut(r, "transfer", "show", "lab1", "job_2")
	for _, want := range []string{"pat-b as a move to lab3 through xfer", "listing", "Delete of the source", topics} {
		if !strings.Contains(show, want) {
			t.Errorf("transfer show holds no %q:\n%s", want, show)
		}
	}
	list := mustOut(r, "transfer", "list", "lab1")
	if !strings.Contains(list, "job_2") || !strings.Contains(list, "move") || !strings.Contains(list, "pat-a/stu-1") || strings.Index(list, "job_2") > strings.Index(list, "job_1") {
		t.Errorf("transfer list, newest first:\n%s", list)
	}
	doc := document(t, r.run("transfer", "show", "lab1", "job_1", "--json"))
	if tr, _ := doc["transfer"].(map[string]any); tr == nil || tr["targetTenant"] != "lab2" || tr["receiver"] != "from-lab1" {
		t.Errorf("transfer show --json: %v", doc)
	}
	if res := r.run("transfer", "show", "lab1", "nojob"); res.code != 4 {
		t.Errorf("a transfer that does not exist: %+v, want exit 4", res)
	}
}

// TestTransferProvenanceCommand guards "transfer provenance": a UID is
// required (exit 2, nothing sent); the answer is a left-aligned table of
// what the target recorded, in the order asked, with the labels blank for an
// instance the source archived as received; a UID with no provenance is not
// listed, and when none has any the command says so instead of printing an
// empty table; --json writes the answer's document with every field.
func TestTransferProvenanceCommand(t *testing.T) {
	r := newRig(t)
	r.must("tenant", "create", "lab2")
	r.fake.AddTransferProvenance("lab2", &v1.InstanceProvenance{SopInstanceUid: "1.2.3.1", SourceTenantId: "ten_src", PatientLabel: "pat-a",
		StudyLabel: "stu-1", SeriesLabel: "ser-1", Revision: 3, JobId: "job_9"})
	r.fake.AddTransferProvenance("lab2", &v1.InstanceProvenance{SopInstanceUid: "1.2.3.2", SourceTenantId: "ten_src", Revision: 1, JobId: "job_10"})
	before := r.fake.Requests()
	if res := r.run("transfer", "provenance", "lab2"); res.code != 2 {
		t.Errorf("no UID: %+v, want exit 2", res)
	}
	if got := r.fake.Requests(); got != before {
		t.Errorf("a refused command sent %d requests", got-before)
	}
	out := mustOut(r, "transfer", "provenance", "lab2", "1.2.3.2", "1.2.3.9", "1.2.3.1")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 3 || strings.Fields(lines[0])[0] != "INSTANCE" || !strings.HasPrefix(lines[1], "1.2.3.2") || !strings.HasPrefix(lines[2], "1.2.3.1") {
		t.Fatalf("the table, in the order asked with the unknown UID left out:\n%s", out)
	}
	for _, want := range []string{"ten_src", "pat-a", "stu-1", "ser-1", "job_9", "job_10"} {
		if !strings.Contains(out, want) {
			t.Errorf("the table holds no %q:\n%s", want, out)
		}
	}
	if res := mustOut(r, "transfer", "provenance", "lab2", "1.2.3.9"); !strings.Contains(res, "has provenance") || strings.Contains(res, "INSTANCE") {
		t.Errorf("an answer with none: %q", res)
	}
	doc := document(t, r.run("transfer", "provenance", "lab2", "1.2.3.1", "--json"))
	rows, _ := doc["provenance"].([]any)
	if len(rows) != 1 {
		t.Fatalf("transfer provenance --json: %v", doc)
	}
	if row, _ := rows[0].(map[string]any); row["sopInstanceUid"] != "1.2.3.1" || row["sourceTenantId"] != "ten_src" || row["patientLabel"] != "pat-a" ||
		row["studyLabel"] != "stu-1" || row["seriesLabel"] != "ser-1" || row["revision"] != float64(3) || row["jobId"] != "job_9" {
		t.Errorf("the JSON row is %v", rows[0])
	}
}
