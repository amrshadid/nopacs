// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// topicSearchRig is a tenant whose search finds three series of two studies.
func topicSearchRig(t *testing.T) *rig {
	t.Helper()
	r := topicRig(t)
	r.fake.SetSearchRows(nil, []*v1.Study{{PatientLabel: "pat-01", Label: "stu-01"}, {PatientLabel: "pat-01", Label: "stu-02"}}, []*v1.Series{
		{PatientLabel: "pat-01", StudyLabel: "stu-01", Label: "ser-01", Modality: "MR"},
		{PatientLabel: "pat-01", StudyLabel: "stu-01", Label: "ser-02", Modality: "MR"},
		{PatientLabel: "pat-01", StudyLabel: "stu-02", Label: "ser-01", Modality: "CT"},
	})
	return r
}

// TestTopicChangeRefusesBeforeAnyRequest guards the checks "topic change"
// makes before it asks the server anything: a level is required and must be
// patient, study or series, at least one name is given, a name is a topic,
// and a name is not on both sides. Each is exit 2 and no job exists after.
func TestTopicChangeRefusesBeforeAnyRequest(t *testing.T) {
	r := topicSearchRig(t)
	for name, args := range map[string][]string{
		"no level":      {"topic", "change", "lab1", "--add", "a"},
		"bad level":     {"topic", "change", "lab1", "--level", "instance", "--add", "a"},
		"no name":       {"topic", "change", "lab1", "--level", "series"},
		"upper case":    {"topic", "change", "lab1", "--level", "series", "--add", "Upper"},
		"both sides":    {"topic", "change", "lab1", "--level", "series", "--add", "a,b", "--remove", "b"},
		"twice":         {"topic", "change", "lab1", "--level", "series", "--add", "a,a"},
		"no tenant":     {"topic", "change", "--level", "series", "--add", "a"},
		"extra argment": {"topic", "change", "lab1", "lab2", "--level", "series", "--add", "a"},
	} {
		if res := r.run(args...); res.code != 2 {
			t.Errorf("%s: nopacs %v: %+v, want exit 2", name, args, res)
		}
	}
	if jobs := mustOut(r, "job", "list", "lab1"); strings.Contains(jobs, "topics") {
		t.Errorf("a refused change made a job: %s", jobs)
	}
	for _, req := range r.fake.SeenRequests() {
		if strings.HasSuffix(req.URL, "/ChangeTopicsBySearch") {
			t.Errorf("a refused change reached the server: %s", req.URL)
		}
	}
}

// TestTopicChangePreviewConfirmAndJob guards the whole flow of "topic
// change": --preview prints the rows found and the first of them and changes
// nothing; without --yes a pipe is refused (exit 2) and so is a wrong name
// typed on a terminal, changing nothing; confirmed, it makes a job of kind
// topics_batch, prints its id and how to follow it, the rows hold the names
// (a row already full is left and counted), "job show" names the kind and its
// names, and a second change while the first has not ended is refused with
// exit 5.
func TestTopicChangePreviewConfirmAndJob(t *testing.T) {
	r := topicSearchRig(t)
	full := make([]string, 32)
	for i := range full {
		full[i] = fmt.Sprintf("held-%02d", i)
	}
	r.fake.SeedTopics("lab1", "pat-01/stu-02/ser-01", full...)
	r.fake.SeedTopics("lab1", "pat-01/stu-01/ser-02", "to-check")
	args := []string{"topic", "change", "lab1", "--level", "series", "--query", `Modality == "MR"`, "--add", "to-check,batch-3", "--remove", "old"}

	prev := mustOut(r, append(args, "--preview")...)
	for _, want := range []string{"Rows found:", "3", "pat-01/stu-01/ser-01", "pat-01/stu-02/ser-01", "Modality == \"MR\"", "to-check, batch-3", "old"} {
		if !strings.Contains(prev, want) {
			t.Errorf("the preview lacks %q: %s", want, prev)
		}
	}
	if got := r.fake.TopicsOf("lab1", "pat-01/stu-01/ser-01"); len(got) != 0 {
		t.Fatalf("the preview put %v on a row", got)
	}

	if res := r.run(args...); res.code != 2 || !strings.Contains(res.stderr, "nothing was changed") {
		t.Errorf("without --yes on a pipe: %+v, want exit 2 saying nothing was changed", res)
	}
	if res := typed(r.env, "lab2\n", args...); res.code != 2 || !strings.Contains(res.stderr, "nothing was changed") ||
		!strings.Contains(res.stdout, "Rows found:") {
		t.Errorf("a wrong name typed: %+v, want the preview shown and exit 2", res)
	}
	if jobs := mustOut(r, "job", "list", "lab1"); strings.Contains(jobs, "topics") {
		t.Fatalf("a refused confirmation made a job: %s", jobs)
	}

	res := typed(r.env, "lab1\n", args...)
	if res.code != 0 || !strings.Contains(res.stdout, "topics job job_1 is queued: 3 series rows of lab1") || !strings.Contains(res.stdout, "nopacs job show lab1 job_1") {
		t.Fatalf("the confirmed change: %+v", res)
	}
	if got := r.fake.TopicsOf("lab1", "pat-01/stu-01/ser-01"); !slices.Equal(got, []string{"batch-3", "to-check"}) {
		t.Errorf("the first series holds %v, want batch-3 and to-check", got)
	}
	if got := r.fake.TopicsOf("lab1", "pat-01/stu-01/ser-02"); !slices.Equal(got, []string{"batch-3", "to-check"}) {
		t.Errorf("the series that held to-check holds %v, want batch-3 added to it", got)
	}
	if got := r.fake.TopicsOf("lab1", "pat-01/stu-02/ser-01"); len(got) != 32 {
		t.Errorf("the full series holds %d names, want it left at 32", len(got))
	}
	job := mustOut(r, "job", "show", "lab1", "job_1")
	for _, want := range []string{"Changes topics of:", "series rows", "Adds:", "to-check, batch-3", "Removes:", "old", "Left full"} {
		if !strings.Contains(job, want) {
			t.Errorf("job show lacks %q: %s", want, job)
		}
	}
	if list := mustOut(r, "job", "list", "lab1"); !strings.Contains(list, "topics series") {
		t.Errorf("job list lacks the kind: %s", list)
	}

	if res := r.run(append(args, "--yes")...); res.code != 5 {
		t.Errorf("a second change while one runs: %+v, want exit 5", res)
	}
}

// TestTopicChangeYesJSONWait guards --yes, --json and --wait of "topic
// change": --yes sends the change with no question, --json answers the
// server's response with the job, a search that finds no row changes nothing,
// and --wait follows the job to its end with its exit code.
func TestTopicChangeYesJSONWait(t *testing.T) {
	r := topicSearchRig(t)
	js := mustOut(r, "topic", "change", "lab1", "--level", "study", "--add", "recent", "--yes", "--json")
	for _, want := range []string{`"rows": "2"`, `"topicsBatch"`, `"level": "study"`, `"recent"`} {
		if !strings.Contains(js, want) {
			t.Errorf("--json lacks %q: %s", want, js)
		}
	}
	if got := r.fake.TopicsOf("lab1", "pat-01/stu-02"); !slices.Equal(got, []string{"recent"}) {
		t.Errorf("the study holds %v, want recent", got)
	}
	r.must("job", "cancel", "lab1", "job_1")

	r.fake.SetSearchRows(nil, nil, nil)
	if out := mustOut(r, "topic", "change", "lab1", "--level", "series", "--add", "x", "--yes"); !strings.Contains(out, "nothing changed: the search finds no row") {
		t.Errorf("a search with no row printed %q", out)
	}
	r.fake.SetSearchRows(nil, nil, []*v1.Series{{PatientLabel: "pat-01", StudyLabel: "stu-01", Label: "ser-01"}})
	finishLater(t, r, "job_2", v1.JobState_JOB_STATE_DONE)
	res := r.run("topic", "change", "lab1", "--level", "series", "--add", "x", "--yes", "--wait")
	if res.code != 0 || field(res.stdout, "State") != "done" || !strings.Contains(res.stdout, "Changes topics of") {
		t.Errorf("--wait: %+v, want the job followed to done", res)
	}
}

// TestSearchShowsTopics guards the topics a search lists: the table has a
// TOPICS column with each row's names ("-" for none), and the JSON rows carry
// the topics field.
func TestSearchShowsTopics(t *testing.T) {
	r := topicSearchRig(t)
	r.fake.SeedTopics("lab1", "pat-01/stu-01/ser-01", "to-check", "batch-3")
	out := mustOut(r, "search", "lab1")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if !strings.Contains(lines[0], "TOPICS") || !strings.Contains(lines[1], "batch-3, to-check") || !strings.HasSuffix(strings.TrimSpace(lines[2]), "-") {
		t.Errorf("the table is %q, want a TOPICS column: names on the first series, a dash on the second", out)
	}
	if st := mustOut(r, "search", "lab1", "--level", "study"); !strings.Contains(st, "TOPICS") {
		t.Errorf("the study table lacks TOPICS: %s", st)
	}
	if js := mustOut(r, "search", "lab1", "--json"); !strings.Contains(js, `"topics": [`) || !strings.Contains(js, `"to-check"`) {
		t.Errorf("the JSON rows lack the topics: %s", js)
	}
}
