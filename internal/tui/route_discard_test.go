// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// localizers is a discard rule for localizer images.
func localizers() *v1.DiscardRule {
	return &v1.DiscardRule{Name: "no-localizers", When: `ImageType[2] == "LOCALIZER"`, Reason: "scout images are not read"}
}

// discardTrial is a dry run of version 1 with it: two of seven instances
// would have been dropped and one cannot be known.
func discardTrial() *v1.DryRunRoutesResponse {
	return &v1.DryRunRoutesResponse{Version: 1, Changed: 1, Instances: 7, DroppedInstances: 2, UnknownInstances: 1,
		DiscardRules: []*v1.DryRunDiscard{{Rule: "no-localizers", Instances: 2, Studies: 1, UnknownInstances: 1}},
		Studies: []*v1.DryRunStudy{{PatientLabel: "pat-a", StudyLabel: "stu-1", Outcome: v1.DryRunOutcome_DRY_RUN_OUTCOME_CHANGED,
			Instances: 7, DroppedInstances: 2, UnknownInstances: 1}}}
}

// TestRuleSetEditorKeepsAndEditsDiscardRules guards the discard rules of the
// editor: those of the version it starts from are listed before the archive
// rules and kept in the version made (left out, an edit of an archive rule
// would silently stop them); one is added with a match and a reason, both
// asked for, and there is no match for every file; one is moved among its own
// kind only, changed, removed and brought back.
func TestRuleSetEditorKeepsAndEditsDiscardRules(t *testing.T) {
	r := newRig(t, 200, 50, editorSetup)
	if _, err := r.m.c.client.Routes.CreateRuleSet(t.Context(), &v1.CreateRuleSetRequest{Tenant: "t000", Receiver: "scanner1",
		RuleSet: &v1.RuleSet{DiscardRules: []*v1.DiscardRule{localizers()}, ArchiveRules: []*v1.ArchiveRule{{Name: "lab-p", Storage: "main"}}}}); err != nil {
		t.Fatal(err)
	}
	openRuleSets(r)
	r.key("v")
	r.expect("Discard rules (1)", "no-localizers  drops a file when ImageType[2]", "because scout images are not read", "1 lab-p")
	if !r.before("no-localizers", "1 lab-p") {
		t.Fatalf("the discard rules are not drawn first:\n%s", r.screen())
	}

	r.key("x")
	r.expect("Add a discard rule to scanner1", "cannot be had back", lblDiscardReason)
	if f := r.formOnTop(); len(f.fields[f.index(lblArchMatch)].choices) != 2 {
		t.Fatalf("a discard rule's matches: %v", f.fields[f.index(lblArchMatch)].choices)
	}
	r.focus(lblArchName)
	r.key("ctrl+u")
	r.typeText("no-dose")
	r.choose(lblArchField, "Modality")
	r.pick(lblArchTest, "equals exactly")
	r.put(lblArchValue, "SR")
	r.focus(lblDiscardReason)
	r.key("enter")
	r.expect("say why such files are not kept")
	r.put(lblDiscardReason, "dose reports go elsewhere")
	r.key("enter")
	r.expect("Discard rules (2)", `2 no-dose  drops a file when Modality == "SR"  because dose reports go elsewhere`)

	// Moved up among the discard rules; down past the last it stays.
	r.key("]")
	r.expect(`2 no-dose`)
	r.key("[")
	r.expect("1 no-dose", "2 no-localizers")
	r.key("d")
	r.expect("removed discard rule 1 no-dose: u brings it back", "Discard rules (1)")
	r.key("u")
	r.expect("Discard rules (2)")
	r.key("down", "down", "e")
	r.expect("Change rule 1 of scanner1")
	if got := r.formOnTop().valueOf(lblArchName); got != "lab-p" {
		t.Fatalf("e on the archive rule changes %q", got)
	}
	r.key("esc")
	r.key("up", "e")
	r.expect("Change discard rule 2 of scanner1")
	r.focus(lblDiscardReason)
	r.key("ctrl+u")
	r.typeText("scouts go elsewhere")
	r.key("enter")
	r.expect("because scouts go elsewhere")

	r.key("m")
	r.key("enter")
	creates, _ := r.fake.RouteChanges()
	got := creates[len(creates)-1].GetRuleSet()
	if d := got.GetDiscardRules(); len(d) != 2 || d[0].GetName() != "no-dose" || d[0].GetWhen() != `Modality == "SR"` || d[0].GetReason() != "dose reports go elsewhere" ||
		d[1].GetWhen() != localizers().GetWhen() || d[1].GetReason() != "scouts go elsewhere" || len(got.GetArchiveRules()) != 1 {
		t.Fatalf("the version made: %v", got)
	}
}

// TestDiscardRulesAreSeenBeforeTheyRun guards the way to running a version
// that drops files: activating it, and forcing it, go through the dry run;
// its result and the question name how many instances the rules would have
// dropped, how many cannot be known, and that nothing brings a dropped file
// back. The hits list the files dropped and those not judged.
func TestDiscardRulesAreSeenBeforeTheyRun(t *testing.T) {
	r := newRig(t, 200, 50, routeSetup)
	if _, err := r.m.c.client.Routes.CreateRuleSet(t.Context(), &v1.CreateRuleSetRequest{Tenant: "t000", Receiver: "scanner1",
		RuleSet: &v1.RuleSet{DiscardRules: []*v1.DiscardRule{localizers()}}}); err != nil {
		t.Fatal(err)
	}
	r.fake.SetRouteAnswers(nil, discardTrial(), []*v1.RouteHit{{Version: 1, Phase: v1.RulePhase_RULE_PHASE_DISCARD, Rule: "no-localizers", Files: 71, Studies: 31,
		UnjudgedFiles: 11}})
	openRuleSets(r)
	r.expect("DISCARD")
	r.key("f")
	r.expect("Try rule set 1 of scanner1")
	r.refuse("Force rule set 1")
	r.key("esc")
	r.key("g")
	r.key("enter")
	r.expect("Dry run of scanner1@1", "2 of 7 instances would have been dropped", "rule no-localizers would drop 2 instances", "not known for 1", "2 of 7 instances dropped")
	r.key("r")
	r.expect("Run rule set 1 on scanner1", "2 of 7 instances would have been dropped", "cannot be had back", "Type the name")
	r.typeText("scanner1")
	r.key("enter")
	r.expect("receiver scanner1 runs rule set version 1")
	r.key("h")
	r.expect("DROPPED", "NOT JUDGED")
	r.expectRow("Dropped", "71")
	r.expectRow("Not judged", "11")
	r.key("esc")
	r.key("enter")
	r.expect("Discard rule 1", "drops a file when")
}

// TestExplanationSaysAFileIsDropped guards the explanation's decision for a
// file a discard rule drops, and for one kept because a rule cannot be judged
// over it.
func TestExplanationSaysAFileIsDropped(t *testing.T) {
	lines := func(d *v1.RouteDecision) string {
		var b strings.Builder
		for _, p := range explainLines(nil, explainMsg{res: &v1.ExplainRouteResponse{Version: 1, Decision: d}}) {
			b.WriteString(p.label + ": " + p.value + "\n")
		}
		return b.String()
	}
	if got := lines(&v1.RouteDecision{DiscardRule: "no-localizers"}); !strings.Contains(got, "Decision: dropped by discard rule no-localizers") {
		t.Errorf("a dropped file:\n%s", got)
	}
	if got := lines(&v1.RouteDecision{Storage: "main", DiscardUnknown: []string{"no-localizers"}}); !strings.Contains(got, "cannot be judged over it: no-localizers") {
		t.Errorf("a kept file:\n%s", got)
	}
}
