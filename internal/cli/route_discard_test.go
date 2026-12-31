// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"strconv"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// discardRules is a rule set file that drops localizers.
const discardRules = `{"discardRules":[{"name":"no-localizers","when":"ImageType[2] == \"LOCALIZER\"","reason":"scout images are not read"}]}`

// discardTrial is a dry run of it: seven instances of one study, of which two
// would have been dropped and one cannot be known.
func discardTrial() *v1.DryRunRoutesResponse {
	return &v1.DryRunRoutesResponse{Version: 1, Changed: 1, Instances: 7, DroppedInstances: 2, UnknownInstances: 1,
		DiscardRules: []*v1.DryRunDiscard{{Rule: "no-localizers", Instances: 2, Studies: 1, UnknownInstances: 1}},
		Studies: []*v1.DryRunStudy{{PatientLabel: "pat-1", StudyLabel: "stu-1", Outcome: v1.DryRunOutcome_DRY_RUN_OUTCOME_CHANGED,
			Instances: 7, DroppedInstances: 2, UnknownInstances: 1}}}
}

// TestActivatingDiscardRulesAsksFirst guards the question before a receiver
// starts to drop files: activating a version with discard rules shows what
// they would have dropped of the latest studies and has the receiver's name
// typed; another name, or no terminal, activates nothing, and from a file
// without a terminal no version is even made; --yes activates without asking.
// A version without discard rules is activated as before.
func TestActivatingDiscardRulesAsksFirst(t *testing.T) {
	r := newArchiveRig(t)
	r.fake.SetRouteAnswers(nil, discardTrial(), nil)
	file := writeFile(t, t.TempDir(), "rules.json", discardRules)
	made := func(creates, activations int) {
		t.Helper()
		c, a := r.fake.RouteChanges()
		if len(c) != creates || len(a) != activations {
			t.Fatalf("%d versions made and %d activations, want %d and %d", len(c), len(a), creates, activations)
		}
	}

	if res := r.run("route", "create", "lab1", "scanner1", file, "--activate"); res.code != 2 || !strings.Contains(res.stderr, "--yes") {
		t.Errorf("from a script without --yes: %+v", res)
	}
	made(0, 0)

	res := typed(r.env, "scanner2\n", "route", "create", "lab1", "scanner1", file, "--activate")
	if res.code != 2 || !strings.Contains(res.stderr, "nothing was activated") {
		t.Errorf("another name typed: %+v", res)
	}
	for _, want := range []string{"Version 1 is made, not running", "no-localizers", "2 of 7 instances would have been dropped", "For 1 it cannot be known",
		"drops for good every file"} {
		if !strings.Contains(res.stderr, want) {
			t.Errorf("the question lacks %q:\n%s", want, res.stderr)
		}
	}
	made(1, 0)

	if res := r.run("route", "activate", "lab1", "scanner1", "1"); res.code != 2 {
		t.Errorf("activate from a script without --yes: %+v", res)
	}
	made(1, 0)
	if res := typed(r.env, "scanner1\n", "route", "activate", "lab1", "scanner1", "1"); res.code != 0 || !strings.Contains(res.stderr, "WOULD DROP") {
		t.Errorf("the name typed: %+v", res)
	}
	made(1, 1)
	if res := r.run("route", "create", "lab1", "scanner1", file, "--activate", "--yes"); res.code != 0 || strings.Contains(res.stderr, "WOULD DROP") {
		t.Errorf("--yes: %+v", res)
	}
	if c, _ := r.fake.RouteChanges(); !c[1].GetActivate() {
		t.Error("--yes made the version without activating it in the same change")
	}

	plain := writeFile(t, t.TempDir(), "rules.json", `{"archiveRules":[{"name":"ct","storage":"main"}]}`)
	if res := r.run("route", "create", "lab1", "scanner1", plain, "--activate"); res.code != 0 {
		t.Errorf("a version without discard rules: %+v", res)
	}
}

// TestDiscardRulesAreShownAndExported guards that the command line shows a
// rule set's discard rules with their condition and reason, counts them in
// the list, writes them back in an export (one that left them out would make
// an edited version that drops nothing), and sees a changed reason as another
// version under --exists-ok.
func TestDiscardRulesAreShownAndExported(t *testing.T) {
	r := newArchiveRig(t)
	dir := t.TempDir()
	res := r.run("route", "create", "lab1", "scanner1", writeFile(t, dir, "rules.json", discardRules))
	for _, want := range []string{"Discard rules", "no-localizers", `ImageType[2] == "LOCALIZER"`, "scout images are not read"} {
		if !strings.Contains(res.stdout, want) {
			t.Errorf("the rule set lacks %q:\n%+v", want, res)
		}
	}
	if list := r.run("route", "list", "lab1", "scanner1"); !strings.Contains(list.stdout, "DISCARD") {
		t.Errorf("list: %+v", list)
	}
	out := r.run("route", "export", "lab1", "scanner1", "--version", "1")
	for _, want := range []string{"discardRules", "no-localizers", "scout images are not read"} {
		if !strings.Contains(out.stdout, want) {
			t.Errorf("the export lacks %q:\n%+v", want, out)
		}
	}
	other := writeFile(t, dir, "other.json", strings.Replace(discardRules, "are not read", "are not kept", 1))
	r.must("route", "create", "lab1", "scanner1", writeFile(t, dir, "same.json", discardRules), "--exists-ok")
	r.must("route", "create", "lab1", "scanner1", other, "--exists-ok")
	if c, _ := r.fake.RouteChanges(); len(c) != 2 {
		t.Errorf("%d versions made, want 2: the same rules make none and another reason one", len(c))
	}
}

// TestDiscardsInExplainDryRunAndHits guards what the reading commands say of
// discard rules: explain that a file is dropped, by which rule, and which
// rules keep it because they cannot be judged; dry-run the instances each
// rule would drop; hits the files dropped and those not judged, with a
// masked key's counts said withheld and never 0; and --study asks for one
// study by its labels.
func TestDiscardsInExplainDryRunAndHits(t *testing.T) {
	r := newArchiveRig(t)
	hits := []*v1.RouteHit{
		{Version: 1, Phase: v1.RulePhase_RULE_PHASE_ARCHIVE, Rule: "ct", Receptions: 41, Series: 42},
		{Version: 1, Phase: v1.RulePhase_RULE_PHASE_DISCARD, Rule: "no-localizers", Files: 71, Bytes: 2048, Studies: 31, UnjudgedFiles: 11},
		{Version: 1, Phase: v1.RulePhase_RULE_PHASE_DISCARD, Rule: "masked", CountsWithheld: true},
	}
	r.fake.SetRouteAnswers(&v1.ExplainRouteResponse{Version: 1, Decision: &v1.RouteDecision{DiscardRule: "no-localizers"},
		Rules: []*v1.RuleResult{{Phase: v1.RulePhase_RULE_PHASE_DISCARD, Rule: "no-localizers", Truth: v1.RouteTruth_ROUTE_TRUTH_TRUE}}}, discardTrial(), hits)
	if res := r.run("route", "explain", "lab1", "scanner1", "--instance", "p/s/r"); !strings.Contains(res.stdout, "dropped by discard rule no-localizers") ||
		strings.Contains(res.stdout, "receiver's storage") {
		t.Errorf("explain of a dropped file: %+v", res)
	}
	r.fake.SetRouteAnswers(&v1.ExplainRouteResponse{Version: 1, Decision: &v1.RouteDecision{Storage: "main", DiscardUnknown: []string{"no-localizers"}}},
		discardTrial(), hits)
	if res := r.run("route", "explain", "lab1", "scanner1", "--instance", "p/s/r"); !strings.Contains(res.stdout, "cannot be judged over it, so they keep it: no-localizers") {
		t.Errorf("explain of a file a rule cannot be judged over: %+v", res)
	}
	if res := r.run("route", "dry-run", "lab1", "scanner1"); !strings.Contains(res.stdout, "2 of 7 instances dropped") || !strings.Contains(res.stdout, "WOULD DROP") {
		t.Errorf("dry-run: %+v", res)
	}
	res := r.run("route", "hits", "lab1", "scanner1", "--study", "pat-1/stu-1")
	lines := strings.Split(res.stdout, "\n")
	if len(lines) < 4 || !strings.Contains(lines[1], "41") || !strings.Contains(lines[2], "71") || !strings.Contains(lines[2], "11") ||
		strings.Count(lines[3], output.Withheld) != 4 {
		t.Errorf("hits: %+v", res)
	}
	if q := r.fake.LastRouteHits(); q.GetPatientLabel() != "pat-1" || q.GetStudyLabel() != "stu-1" {
		t.Errorf("hits asked %v", q)
	}
	if res := r.run("route", "hits", "lab1", "scanner1", "--study", "pat-1"); res.code != 2 {
		t.Errorf("a patient given as --study: %+v", res)
	}
}

// TestAnAssistantDoesNotActivateDiscardRules guards that the assistant's
// tools never make and activate a version with discard rules in one step: a
// confirmed change skips the command's own question, so nobody would have
// seen what the rules drop. Made without activating it is allowed, and a
// version without discard rules is taken as before.
func TestAnAssistantDoesNotActivateDiscardRules(t *testing.T) {
	r := changeRig(t)
	m := startMCP(t, r.env)
	call := func(doc, flags string) string {
		return `{"action":"route create","args":["lab1","scanner1"],"flags":{` + flags + `},"document":` + strconv.Quote(doc) + `}`
	}
	if text, isErr := m.tool("manage_routes", call(discardRules, `"activate":true`)); !isErr || !strings.Contains(text, "the person activates it") {
		t.Errorf("activating discard rules: %v %s", isErr, text)
	}
	if p := m.toolDoc("manage_routes", call(discardRules, ``)); p["confirmToken"] == nil {
		t.Errorf("making them without activating: %v", p)
	}
	if p := m.toolDoc("manage_routes", call(`{"archiveRules":[{"name":"ct","storage":"main"}]}`, `"activate":true`)); p["confirmToken"] == nil {
		t.Errorf("activating a version without discard rules: %v", p)
	}
	if code := m.close(); code != 0 {
		t.Errorf("exit %d", code)
	}
}

// TestDroppedFilesInAFollowedFeed guards the lines a followed feed prints of
// files dropped: the rule, the counts and its reason, and a completed
// procedure step's study with its dropped files apart from its quarantined
// ones, which they would otherwise be counted as.
func TestDroppedFilesInAFollowedFeed(t *testing.T) {
	e := &v1.Event{Payload: &v1.Event_FilesDropped{FilesDropped: &v1.FilesDropped{Receiver: "scanner1", RuleSet: 3, Rule: "no-localizers",
		Reason: "scout images are not read", Files: 2, Bytes: 2048, Studies: 1}}}
	if got := output.EventSummary(e); !strings.Contains(got, "scanner1@3/no-localizers dropped 2 files of 1 studies") || !strings.Contains(got, "not read") {
		t.Errorf("the line is %q", got)
	}
	done := &v1.Event{Payload: &v1.Event_StudyCompleted{StudyCompleted: &v1.StudyCompleted{Expected: 7, Archived: 5, Dropped: 2}}}
	if got := output.EventSummary(done); !strings.Contains(got, "5 of 7 archived, 0 quarantined, 2 dropped by a discard rule") {
		t.Errorf("the line is %q", got)
	}
}
