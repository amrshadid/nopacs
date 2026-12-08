// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// TestRouteFileCarriesAnArchiveRulesDefacing guards the defacing mode a rule
// set file names for an archive rule: create sends it, the table shows it
// ("follows" for a rule that names none), and export writes it back for a
// later create. Without the column and the field a rule's mode is neither
// seen nor kept by the command line.
func TestRouteFileCarriesAnArchiveRulesDefacing(t *testing.T) {
	r := newRig(t)
	r.must("tenant", "create", "lab1")
	r.must("storage", "add", "lab1", "main", "--type", "dir", "--root", "fast")
	r.must("receiver", "add", "lab1", "scanner1", "--storage", "main", "--port", "11112", "--aet", "NOPACS", "--any-caller")
	dir := t.TempDir()
	rules := writeFile(t, dir, "rules.json", `{"archiveRules":[{"name":"heads","when":"Modality == \"MR\"","storage":"main","deface":"DEFACE_MODE_REQUIRED"},`+
		`{"name":"rest","storage":"main"}]}`)
	res := r.run("route", "create", "lab1", "scanner1", rules, "--activate")
	if res.code != 0 || !strings.Contains(res.stdout, "DEFACE") || !strings.Contains(res.stdout, "required") || !strings.Contains(res.stdout, "follows") {
		t.Fatalf("create:\n%+v", res)
	}
	file := dir + "/export.json"
	r.must("route", "export", "lab1", "scanner1", "--out", file)
	if text := readText(t, file); !strings.Contains(text, "DEFACE_MODE_REQUIRED") {
		t.Errorf("export:\n%q", text)
	}
}

// TestSeriesDefacedIsInTheArchivedStepLine guards the line a followed feed
// prints for a reception's step: the archived step says how many series were
// defaced, and no count is added when none were or on another step.
func TestSeriesDefacedIsInTheArchivedStepLine(t *testing.T) {
	step := &v1.ReceptionStepReached{Reception: "rc-1", Receiver: "scanner1", PatientLabel: "p1", StudyLabel: "s1",
		Step: v1.ReceptionStep_RECEPTION_STEP_ARCHIVED, SeriesDefaced: 2}
	e := &v1.Event{Payload: &v1.Event_ReceptionStep{ReceptionStep: step}}
	if got, want := output.EventSummary(e), "reception rc-1 of receiver scanner1 (p1/s1) is archived, 2 series defaced"; got != want {
		t.Errorf("the line is %q, want %q", got, want)
	}
	step.SeriesDefaced = 0
	if got, want := output.EventSummary(e), "reception rc-1 of receiver scanner1 (p1/s1) is archived"; got != want {
		t.Errorf("the line is %q, want %q", got, want)
	}
}
