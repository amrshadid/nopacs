package cli_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestPatientAndStudyShow guards "patient show" and "study show": each
// names its row's counts, size and times, the study its UID and
// modalities; --json is the answer; a label that does not exist is exit 4
// and one that is not a label is refused before anything is sent.
func TestPatientAndStudyShow(t *testing.T) {
	r := newArchiveRig(t)
	seedArchive(r)
	res := r.run("patient", "show", "lab1", "pat-a")
	if res.code != 0 || !strings.Contains(res.stdout, "Patient:   pat-a\n") || !strings.Contains(res.stdout, "Studies:   2\n") ||
		!strings.Contains(res.stdout, "Instances: 4\n") || !strings.Contains(res.stdout, "Size:      4.0 KiB\n") {
		t.Errorf("patient show: %+v", res)
	}
	if doc := document(t, r.run("patient", "show", "lab1", "pat-a", "--json")); doc["patient"].(map[string]any)["studyCount"] != "2" {
		t.Errorf("patient show --json: %v", doc)
	}
	res = r.run("study", "show", "lab1", "pat-a/stu-1")
	if res.code != 0 || !strings.Contains(res.stdout, "Study date:           20240105\n") || !strings.Contains(res.stdout, "Modalities:           CT, MR\n") ||
		!strings.Contains(res.stdout, "Series:               2\n") || !strings.Contains(res.stdout, "Receiver:             scanner1\n") {
		t.Errorf("study show: %+v", res)
	}
	if res := r.run("patient", "show", "lab1", "pat-z"); res.code != 4 {
		t.Errorf("a patient that does not exist: %+v, want exit 4", res)
	}
	if res := r.run("study", "show", "lab1", "pat-a/stu-9"); res.code != 4 {
		t.Errorf("a study that does not exist: %+v, want exit 4", res)
	}
	before := r.fake.Requests()
	for _, args := range [][]string{{"patient", "show", "lab1", "sub a"}, {"study", "show", "lab1", "pat-a"}, {"study", "show", "lab1", "pat-a/stu-1/ser-1"}} {
		if res := r.run(args...); res.code != 2 {
			t.Errorf("%v: %+v, want exit 2", args, res)
		}
	}
	if r.fake.Requests() != before {
		t.Errorf("a refused reference sent %d requests", r.fake.Requests()-before)
	}
}

// TestSeriesShowOneInstance guards "series show --instance": the series' row and
// the header of that instance alone, as text and as JSON, and an instance
// the series does not hold answered with exit 4.
func TestSeriesShowOneInstance(t *testing.T) {
	r := newArchiveRig(t)
	seedArchive(r)
	res := r.run("series", "show", "lab1", "pat-a/stu-1/ser-1", "--instance", "1.2.3.1.2")
	if res.code != 0 || !strings.Contains(res.stdout, "Instance 1.2.3.1.2 (transfer syntax") || strings.Contains(res.stdout, "Instance 1.2.3.1.1 ") ||
		!strings.Contains(res.stdout, "Series UID:") {
		t.Errorf("--instance: %+v", res)
	}
	doc := document(t, r.run("series", "show", "lab1", "pat-a/stu-1/ser-1", "--instance", "1.2.3.1.1", "--json"))
	if ins := doc["instances"].([]any); len(ins) != 1 || ins[0].(map[string]any)["instanceId"] != "1.2.3.1.1" {
		t.Errorf("--instance --json: %v", doc)
	}
	// The fake answers one instance's header with the same flags as a series'
	// listing does: a header left out as too large, its size, and bulk data
	// left out.
	big := inst("1.2.3.9.1", 10)
	big.TooLarge, big.BulkOmitted = true, true
	r.fake.AddSeries("lab1", &v1.Series{PatientLabel: "pat-e", StudyLabel: "stu-1", Label: "ser-1", InstanceCount: 1, ArchiveTime: timestamppb.New(fixedNow)}, big)
	one := document(t, r.run("series", "show", "lab1", "pat-e/stu-1/ser-1", "--instance", "1.2.3.9.1", "--json"))["instances"].([]any)[0].(map[string]any)
	if one["jsonTooLarge"] != true || one["bulkDataOmitted"] != true || one["dicomJson"] != nil {
		t.Errorf("--instance of a header too large: %v", one)
	}
	if res := r.run("series", "show", "lab1", "pat-a/stu-1/ser-1", "--instance", "9.9.9"); res.code != 4 {
		t.Errorf("an instance the series does not hold: %+v, want exit 4", res)
	}
	if res := r.run("series", "show", "lab1", "pat-a/stu-1/ser-1", "--instance", ""); res.code != 2 {
		t.Errorf("an empty --instance: %+v, want exit 2", res)
	}
}

// TestProfileBases guards "profile bases": every base by name, whether a
// document may name it, and what it does or why it is not available.
func TestProfileBases(t *testing.T) {
	r := newRig(t)
	res := r.run("profile", "bases")
	if res.code != 0 || !strings.Contains(res.stdout, "NAME") || !strings.Contains(res.stdout, "annex-e/basic:") || !strings.Contains(res.stdout, "AVAILABLE") {
		t.Errorf("profile bases: %+v", res)
	}
	if doc := document(t, r.run("profile", "bases", "--json")); len(doc["bases"].([]any)) == 0 {
		t.Errorf("profile bases --json: %v", doc)
	}
	if res := r.run("profile", "bases", "lab1"); res.code != 2 {
		t.Errorf("profile bases with an argument: %+v, want exit 2", res)
	}
}

// writeBag writes a manifest-sha256.txt in a new directory, one line per
// path and checksum, and returns the directory.
func writeBag(t *testing.T, lines map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	var b strings.Builder
	for path, sum := range lines {
		b.WriteString(sum + "  " + path + "\n")
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest-sha256.txt"), []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// TestDatasetCheck guards "dataset check" over a bag's manifest: a file
// whose checksum the tenant still serves is present, one whose bytes differ
// is changed, one the tenant holds no record of is missing; the command
// exits 1 when any is not present, names each, and with --json writes every
// file; a line that is not of the bag's layout is refused before anything
// is sent.
func TestDatasetCheck(t *testing.T) {
	r := newArchiveRig(t)
	seedArchive(r)
	sumOf := func(id string, n int) string {
		data := make([]byte, n)
		for i := range data {
			data[i] = byte((i*7 + len(id) + int(id[len(id)-3])) & 0xff) //nolint:gosec // G115: masked to a byte.
		}
		s := sha256.Sum256(data)
		return hex.EncodeToString(s[:])
	}
	whole := writeBag(t, map[string]string{
		"data/pat-a/stu-1/ser-1/1.2.3.1.1.dcm": sumOf("1.2.3.1.1", 700),
		"data/pat-a/stu-1/ser-1/1.2.3.1.2.dcm": sumOf("1.2.3.1.2", 1300),
	})
	res := r.run("dataset", "check", "lab1", whole)
	if res.code != 0 || !strings.Contains(res.stdout, "2 present, 0 changed, 0 missing, of 2 files") {
		t.Errorf("a whole bag: %+v", res)
	}
	if seen := r.fake.SeenRequests(); !strings.HasSuffix(seen[len(seen)-1].URL, "/ResolveInstances") {
		t.Errorf("the last request was %s, want ResolveInstances", seen[len(seen)-1].URL)
	}
	mixed := writeBag(t, map[string]string{
		"data/pat-a/stu-1/ser-1/1.2.3.1.1.dcm": sumOf("1.2.3.1.1", 700),
		"data/pat-a/stu-1/ser-1/1.2.3.1.2.dcm": strings.Repeat("0", 64),
		"data/pat-a/stu-1/ser-1/7.7.7.dcm":     strings.Repeat("1", 64),
	})
	res = r.run("dataset", "check", "lab1", filepath.Join(mixed, "manifest-sha256.txt"))
	if res.code != 1 || !strings.Contains(res.stdout, "1 present, 1 changed, 1 missing, of 3 files") ||
		!strings.Contains(res.stdout, "changed  data/pat-a/stu-1/ser-1/1.2.3.1.2.dcm") || !strings.Contains(res.stdout, "missing  data/pat-a/stu-1/ser-1/7.7.7.dcm") ||
		strings.Contains(res.stdout, "present  ") || !strings.Contains(res.stderr, "2 of 3 files are not as the manifest has them") {
		t.Errorf("a bag with a changed and a missing file: %+v", res)
	}
	// With --json the document is written whole and the exit is still 1.
	res = r.run("dataset", "check", "lab1", mixed, "--json")
	var doc map[string]any
	if err := json.Unmarshal([]byte(res.stdout), &doc); err != nil || res.code != 1 {
		t.Fatalf("--json: exit %d, %v: %q", res.code, err, res.stdout)
	}
	if files := doc["files"].([]any); len(files) != 3 || doc["changed"] != float64(1) || doc["missing"] != float64(1) {
		t.Errorf("--json: %v", doc)
	}
	before := r.fake.Requests()
	for name, lines := range map[string]map[string]string{
		"not under data/":   {"other/pat-a/stu-1/ser-1/1.dcm": strings.Repeat("a", 64)},
		"a short checksum":  {"data/pat-a/stu-1/ser-1/1.dcm": "abc"},
		"a path too short":  {"data/pat-a/1.dcm": strings.Repeat("a", 64)},
		"not a .dcm file":   {"data/pat-a/stu-1/ser-1/1.txt": strings.Repeat("a", 64)},
		"a part not label":  {"data/sub a/stu-1/ser-1/1.dcm": strings.Repeat("a", 64)},
		"a climb out of it": {"data/../stu-1/ser-1/1.dcm": strings.Repeat("a", 64)},
	} {
		if res := r.run("dataset", "check", "lab1", writeBag(t, lines)); res.code != 2 {
			t.Errorf("%s: %+v, want exit 2", name, res)
		}
	}
	if res := r.run("dataset", "check", "lab1", filepath.Join(t.TempDir(), "none")); res.code != 2 {
		t.Errorf("no manifest: %+v, want exit 2", res)
	}
	if r.fake.Requests() != before {
		t.Errorf("a refused manifest sent %d requests", r.fake.Requests()-before)
	}
}

// TestWatchRetentionDue guards the line "watch" writes for a retention_due
// event: the study's labels and the rule, and --type takes the type.
func TestWatchRetentionDue(t *testing.T) {
	r := jobRig(t)
	r.fake.QueueEvent("lab1", &v1.Event{Cursor: "d1", Time: timestamppb.New(fixedNow), Type: v1.EventType_EVENT_TYPE_RETENTION_DUE,
		Payload: &v1.Event_RetentionDue{RetentionDue: &v1.RetentionDue{PatientLabel: "pat-01", StudyLabel: "stu-01", Rule: "trial7"}}})
	res := r.run("tenant", "watch", "lab1", "--type", "retention-due", "--count", "1")
	if res.code != 0 || !strings.Contains(res.stdout, "retention-due") || !strings.Contains(res.stdout, "study pat-01/stu-01 is due under retention rule trial7") {
		t.Errorf("watch of a retention_due event: %+v", res)
	}
}

// TestReceptionRetryWait guards "reception retry --wait": the new reception
// is followed by its steps until it ends, done exiting 0 and failed exiting
// 1, with the final reception written.
func TestReceptionRetryWait(t *testing.T) {
	for _, c := range []struct {
		end  v1.ReceptionStep
		code int
	}{{v1.ReceptionStep_RECEPTION_STEP_DONE, 0}, {v1.ReceptionStep_RECEPTION_STEP_FAILED, 1}} {
		r := newArchiveRig(t)
		seedReceptions(r)
		r.fake.QueueEvent("lab1", &v1.Event{Cursor: "e1", Time: timestamppb.New(fixedNow), Type: v1.EventType_EVENT_TYPE_RECEPTION_STEP,
			Payload: &v1.Event_ReceptionStep{ReceptionStep: &v1.ReceptionStepReached{Reception: "someone-else", Step: v1.ReceptionStep_RECEPTION_STEP_FAILED}}})
		r.fake.QueueEvent("lab1", &v1.Event{Cursor: "e2", Time: timestamppb.New(fixedNow), Type: v1.EventType_EVENT_TYPE_RECEPTION_STEP,
			Payload: &v1.Event_ReceptionStep{ReceptionStep: &v1.ReceptionStepReached{Reception: "rcp-failed-retry", Step: c.end}}})
		res := r.run("reception", "retry", "lab1", "rcp-failed", "--wait")
		if res.code != c.code || !strings.Contains(res.stdout, "reception rcp-failed-retry is complete") ||
			!strings.Contains(res.stdout, "reception rcp-failed-retry is "+strings.ToLower(strings.TrimPrefix(c.end.String(), "RECEPTION_STEP_"))) ||
			strings.Contains(res.stdout, "someone-else") || !strings.Contains(res.stdout, "Retry of:") {
			t.Errorf("retry --wait ending %v: %+v, want exit %d", c.end, res, c.code)
		}
	}
}
