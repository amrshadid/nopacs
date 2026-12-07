// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// editorSetup is routeSetup with a second storage and a profile of two
// versions, the things a rule's pickers offer.
func editorSetup(f *fakeserver.Server) {
	routeSetup(f)
	f.CreateStorage("t000", &v1.Storage{Name: "archive2"})
	f.AddProfileVersion("t000", "research")
	f.AddProfileVersion("t000", "research")
}

// before says whether text a stands above text b on the screen drawn now.
func (r *rig) before(a, b string) bool {
	r.t.Helper()
	s := r.screen()
	i, j := strings.Index(s, a), strings.Index(s, b)
	if i < 0 || j < 0 {
		r.t.Fatalf("the screen holds %q at %d and %q at %d:\n%s", a, i, b, j, s)
	}
	return i < j
}

// addRule fills the archive rule form that is on top and keeps the rule: its
// name, the field and test of its match with the value, its storage and
// profile with the version.
func addRule(r *rig, name, field, test, value, storage, profile, version string) {
	r.t.Helper()
	r.focus(lblArchName)
	r.key("ctrl+u")
	r.typeText(name)
	r.choose(lblArchField, field)
	r.pick(lblArchTest, test)
	if value != "" {
		r.put(lblArchValue, value)
	}
	r.choose(lblArchStorage, storage)
	r.choose(lblArchProfile, profile)
	if version == "" {
		version = noRuleVersion
	}
	r.choose(lblArchVersion, version)
	r.key("enter")
}

// keepRule sends the archive rule form that is on top: its last field is a
// picker, which a first enter opens and a second takes, so the third sends.
func keepRule(r *rig) {
	r.t.Helper()
	r.focus(lblArchVersion)
	if !r.formOnTop().armed {
		r.key("enter", "enter")
	}
	r.key("enter")
}

// TestRuleSetEditorMakesTriesAndActivatesWithTheNameTyped guards the whole flow
// of a new rule set version without a JSON file: the rules of the version under
// the cursor are listed; a rule is added from pickers (a field, a test and a
// value, a storage, a profile and its version), moved up, and what happens to a
// study no rule chooses is changed; the version is made with a comment and sent
// as the receiver's next, never activated; its screen says it is not running
// and offers the dry run, the preview of what it would do to the latest
// studies; the result offers to run it, which asks for the receiver's name (a
// wrong name sends nothing), shows what the dry run found, and is refused by
// the server for a profile version not tried; forcing is its own choice with a
// reason, and only then does the receiver run the version.
func TestRuleSetEditorMakesTriesAndActivatesWithTheNameTyped(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, editorSetup)
		makeRuleSets(t, r)
		openRuleSets(r)
		creates, activations := r.fake.RouteChanges()
		baseCreates, baseActs := len(creates), len(activations)

		// Version 2, the newest, is under the cursor: its rules are the start.
		r.key("v")
		r.expect("Make a rule set version for scanner1", "started from version 2", "Archive rules, in order (1)",
			"1 lab-c", "when Modality = \"MR\"", "to main", "A study no rule chooses goes as the receiver says")

		// A rule from pickers: the condition is written from the match fields.
		r.key("a")
		r.expect("Add a rule to scanner1", lblArchName, lblArchMatch, lblArchField, lblArchTest, lblArchValue, lblArchWritten, lblArchStorage, lblArchProfile, lblArchVersion)
		addRule(r, "ct-archive", "Modality", "equals exactly", "CT", "archive2", "research", "2")
		r.expect("2 ct-archive", "when Modality == \"CT\"", "to archive2, profile research@2")

		// Moved up: the first rule that holds chooses, so the order is the priority.
		r.key("[")
		r.expect("moved: the first rule that holds chooses")
		if !r.before("1 ct-archive", "2 lab-c") {
			t.Fatalf("the rule was not moved up:\n%s", r.screen())
		}

		// A study no rule chooses is held as unrouted.
		r.key("o")
		r.expect("held as unrouted")

		// Made, with a comment: one creation, no activation, and the receiver
		// keeps its earlier version.
		r.key("m")
		r.expect("Make the version for scanner1", "Comment", "no study is routed differently yet")
		r.key("ctrl+u")
		r.typeText("CT to the second storage")
		r.key("enter")
		creates, activations = r.fake.RouteChanges()
		if len(creates) != baseCreates+1 || len(activations) != baseActs {
			t.Fatalf("%d creations and %d activations made", len(creates)-baseCreates, len(activations)-baseActs)
		}
		q := creates[len(creates)-1]
		rules := q.GetRuleSet().GetArchiveRules()
		if q.GetActivate() || q.GetForce() || q.GetRuleSet().GetComment() != "CT to the second storage" || !q.GetRuleSet().GetQuarantineUnmatched() || len(rules) != 2 ||
			rules[0].GetName() != "ct-archive" || rules[0].GetWhen() != `Modality == "CT"` || rules[0].GetStorage() != "archive2" ||
			rules[0].GetProfile().GetName() != "research" || rules[0].GetProfile().GetVersion() != 2 || rules[1].GetName() != "lab-c" {
			t.Fatalf("the version made: %v", q)
		}
		r.expect("Rule set scanner1@3 is made, not running", "What next", "try it on the latest studies", "the receiver keeps running the rules it runs now")
		if got := r.calls("ActivateRuleSet"); got != baseActs {
			t.Fatalf("making the version activated it")
		}

		// The dry run is the preview: its result offers to run the version.
		r.fake.SetRouteAnswers(nil, &v1.DryRunRoutesResponse{Version: 3, Same: 1, Changed: 1, Studies: []*v1.DryRunStudy{
			{PatientLabel: "pat-a", StudyLabel: "stu-1", RecordedVersion: 1, RecordedArchiveRule: "lab-a", ArchiveRule: "lab-a", Outcome: v1.DryRunOutcome_DRY_RUN_OUTCOME_SAME},
			{PatientLabel: "pat-b", StudyLabel: "stu-1", RecordedVersion: 1, RecordedArchiveRule: "lab-a", ArchiveRule: "ct-archive", Outcome: v1.DryRunOutcome_DRY_RUN_OUTCOME_CHANGED},
		}}, nil)
		r.key("t")
		r.expect("Try rule set 3 of scanner1", "Studies")
		r.key("enter")
		r.expect("Dry run of scanner1@3", "What next", "run it on the receiver")

		// A wrong name sends nothing; the question shows what the dry run found.
		r.key("r")
		r.expect("Run rule set 3 on scanner1", "Tried on the latest 2 studies: 1 the same, 1 changed, 0 unknown", "pat-b/stu-1 went by rule lab-a of version 1, would go by ct-archive", "Type the name")
		r.typeText("scanner")
		r.key("enter")
		r.expect("not done: type scanner1 exactly")
		if got := r.calls("ActivateRuleSet"); got != baseActs {
			t.Fatalf("an activation was sent with the receiver's name typed wrong")
		}
		// The right name: the server refuses the profile version not tried.
		r.key("ctrl+u")
		r.typeText("scanner1")
		r.key("enter")
		r.expect("Run rule set 3 on scanner1", "was not tried over")
		if _, got := r.fake.RouteChanges(); len(got) != baseActs+1 || got[baseActs].GetForce() {
			t.Fatalf("the plain activation asked: %v", got)
		}

		// Forced, as its own choice, with a reason.
		r.key("esc")
		r.key("f")
		r.expect("Force rule set 3 on scanner1", "Type the name", "Reason")
		r.typeText("scanner1")
		r.key("enter")
		r.typeText("the site accepts it")
		r.key("enter")
		_, got := r.fake.RouteChanges()
		if len(got) != baseActs+2 || got[baseActs+1].GetVersion() != 3 || !got[baseActs+1].GetForce() || got[baseActs+1].GetForceReason() != "the site accepts it" {
			t.Fatalf("the forced activation asked: %v", got)
		}
		r.expect("Rule sets of scanner1", "receiver scanner1 runs rule set version 3")
		r.expectRow("3", "yes")
	})
}

// TestRuleSetEditorAddsRemovesMovesAndUndoesRules guards the editing itself:
// a first version is built from no rules, a rule can match every study or be
// written out, a name that is badly formed or already used is refused before
// the rule is kept, a rule is changed with its profile version kept, moved,
// removed and brought back by undo, esc asks twice before it leaves changes,
// and a version nothing changed is not made.
func TestRuleSetEditorAddsRemovesMovesAndUndoesRules(t *testing.T) {
	r := newRig(t, 140, 40, editorSetup)
	if _, err := r.m.c.client.Routes.CreateRuleSet(t.Context(), &v1.CreateRuleSetRequest{Tenant: "t000", Receiver: "scanner1",
		RuleSet: &v1.RuleSet{ArchiveRules: []*v1.ArchiveRule{{Name: "lab-p", Storage: "main", When: `Modality = "MR"`, Profile: &v1.ProfileVersionRef{Name: "research", Version: 1}}}}}); err != nil {
		t.Fatal(err)
	}
	openRuleSets(r)
	r.key("v")
	r.expect("started from version 1", "1 lab-p", "profile research@1")

	// Nothing changed: no version would be made.
	r.key("m")
	r.expect("nothing changed: no version would be made")

	// Changing the rule keeps the profile version it named.
	r.key("e")
	r.expect("Change rule 1 of scanner1")
	f := r.formOnTop()
	if f.valueOf(lblArchProfile) != "research" || f.valueOf(lblArchVersion) != "1" || f.valueOf(lblArchStorage) != "main" || f.valueOf(lblArchMatch) != matchWritten ||
		f.valueOf(lblArchWritten) != `Modality = "MR"` {
		t.Fatalf("the form holds %q %q %q %q %q, want the rule's own", f.valueOf(lblArchProfile), f.valueOf(lblArchVersion), f.valueOf(lblArchStorage), f.valueOf(lblArchMatch), f.valueOf(lblArchWritten))
	}
	r.key("esc")

	// A badly formed name, a name already used, a match with no value: refused.
	r.key("a")
	r.focus(lblArchName)
	r.key("ctrl+u")
	r.typeText("Bad Name")
	r.choose(lblArchField, "Modality")
	r.put(lblArchValue, "CT")
	r.choose(lblArchStorage, "main")
	keepRule(r)
	r.expect("a rule's name is 1 to 63 of a-z, 0-9 and -")
	r.focus(lblArchName)
	r.key("ctrl+u")
	r.typeText("lab-p")
	keepRule(r)
	r.expect("another rule is named lab-p")
	r.focus(lblArchName)
	r.key("ctrl+u")
	r.typeText("every")
	r.pick(lblArchMatch, matchEveryStudy)
	keepRule(r)
	r.expect("every study", "to main")
	// Every study matches with no condition; its profile stays the receiver's.
	r.expect("2 every  when every study  to main")
	r.refuse("2 every  when every study  to main, profile")

	// A written condition.
	r.key("a")
	r.focus(lblArchName)
	r.key("ctrl+u")
	r.typeText("by-ae")
	r.pick(lblArchMatch, matchWritten)
	r.put(lblArchWritten, `calling_ae == "SITE_A"`)
	r.choose(lblArchStorage, "archive2")
	keepRule(r)
	r.expect("3 by-ae  when calling_ae == \"SITE_A\"  to archive2")

	// Moved down is stopped at the end; removed, then brought back by undo.
	r.key("]")
	r.key("d")
	r.expect("removed rule 3 by-ae: u brings it back", "Archive rules, in order (2)")
	r.refuse("by-ae  when")
	r.key("u")
	r.expect("undone", "Archive rules, in order (3)", "by-ae  when")

	// esc asks again before it leaves changes that are not made.
	r.key("esc")
	r.expect("the changes are not made into a version", "Archive rules")
	r.key("esc")
	r.expect("Rule sets of scanner1")
}

// TestRuleSetEditorBuildsTheFirstVersionFromNoRules guards a receiver with no
// rule set: the editor starts from no rules, says so, and the first version is
// made from the rules added to it.
func TestRuleSetEditorBuildsTheFirstVersionFromNoRules(t *testing.T) {
	r := newRig(t, 120, 30, editorSetup)
	openRuleSets(r)
	r.expect("no rule set yet", "make a version")
	r.refuse("hits", "explain", "dry run", "new version from this one")
	r.key("v")
	r.expect("started from no rules", "Archive rules, in order (0)", "no rule yet")
	r.key("a")
	addRule(r, "all", "Modality", "is present", "", "main", noRuleProfile, "")
	r.expect("1 all  when Modality present  to main")
	r.key("m")
	r.key("enter")
	creates, _ := r.fake.RouteChanges()
	if len(creates) != 1 || creates[0].GetRuleSet().GetArchiveRules()[0].GetWhen() != "Modality present" || creates[0].GetRuleSet().GetArchiveRules()[0].GetProfile() != nil ||
		creates[0].GetActivate() {
		t.Fatalf("the first version made: %v", creates)
	}
	r.expect("Rule set scanner1@1 is made, not running")
}

// TestRuleSetDryRunFromTheListOffersToRunItWithTheNameTyped guards the dry run
// opened from a version of the list: its result offers to run exactly the
// version the server tried, the receiver's name is typed to confirm, and a
// version run this way leaves the dry run, its form and the question behind.
func TestRuleSetDryRunFromTheListOffersToRunItWithTheNameTyped(t *testing.T) {
	r := newRig(t, 120, 30, routeSetup)
	makeRuleSets(t, r)
	r.fake.SetRouteAnswers(nil, &v1.DryRunRoutesResponse{Version: 2, Same: 2}, nil)
	openRuleSets(r)
	r.key("r")
	r.key("enter")
	r.expect("Dry run of scanner1@2", "run it on the receiver")
	acts := r.calls("ActivateRuleSet")
	r.key("r")
	r.typeText("wrong")
	r.key("enter")
	r.expect("not done: type scanner1 exactly")
	if r.calls("ActivateRuleSet") != acts {
		t.Fatalf("an activation was sent with the receiver's name typed wrong")
	}
	r.key("ctrl+u")
	r.typeText("scanner1")
	r.key("enter")
	_, got := r.fake.RouteChanges()
	if len(got) == 0 || got[len(got)-1].GetVersion() != 2 || got[len(got)-1].GetForce() {
		t.Fatalf("the activation asked: %v", got)
	}
	r.expect("Rule sets of scanner1", "receiver scanner1 runs rule set version 2")
}
