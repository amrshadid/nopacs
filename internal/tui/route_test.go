// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// routeSetup is tenant t000 with a receiver and two versions of its rule sets,
// the first running, and what the fake answers to an explanation, a dry run and
// the hit counts.
func routeSetup(f *fakeserver.Server) {
	addTenants(f, 1)
	f.CreateStorage("t000", &v1.Storage{Name: "main"})
	f.CreateReceiver("t000", &v1.Receiver{Name: "scanner1", Storage: "main", Type: &v1.Receiver_Dimse{Dimse: &v1.DimseReceiver{AeTitle: "ARCHIVE", Port: 11112}}})
	f.SetRouteAnswers(
		&v1.ExplainRouteResponse{Version: 2,
			Decision: &v1.RouteDecision{ArchiveRule: "lab-c", Storage: "main", ForwardRules: []string{"to-pacs"}},
			Rules: []*v1.RuleResult{
				{Phase: v1.RulePhase_RULE_PHASE_ARCHIVE, Rule: "lab-c", Truth: v1.RouteTruth_ROUTE_TRUTH_TRUE,
					DecidedBy: &v1.DecidingComparison{Comparison: "PatientName = ?", Tag: "0010,0010", Vr: "PN", Present: true, Truth: v1.RouteTruth_ROUTE_TRUTH_TRUE, Values: []string{"Doe^Jane"}}},
				{Phase: v1.RulePhase_RULE_PHASE_FORWARD, Rule: "to-pacs", Truth: v1.RouteTruth_ROUTE_TRUTH_TRUE},
			}},
		&v1.DryRunRoutesResponse{Version: 2, Same: 1, Changed: 1, Studies: []*v1.DryRunStudy{
			{PatientLabel: "pat-a", StudyLabel: "stu-1", RecordedVersion: 1, RecordedArchiveRule: "lab-a", ArchiveRule: "lab-a", Outcome: v1.DryRunOutcome_DRY_RUN_OUTCOME_SAME},
			{PatientLabel: "pat-b", StudyLabel: "stu-1", RecordedVersion: 1, RecordedArchiveRule: "lab-a", ArchiveRule: "lab-c", Outcome: v1.DryRunOutcome_DRY_RUN_OUTCOME_CHANGED},
		}},
		[]*v1.RouteHit{{Version: 1, Phase: v1.RulePhase_RULE_PHASE_ARCHIVE, Rule: "lab-a", Receptions: 12, LastTime: timestamp(-3)},
			{Version: 1, Phase: v1.RulePhase_RULE_PHASE_ARCHIVE, Receptions: 4, LastTime: timestamp(-1)}})
}

// makeRuleSets writes two versions through the API as the command line does:
// the program does not create them.
func makeRuleSets(t *testing.T, r *rig) {
	t.Helper()
	for i, rule := range []string{"lab-a", "lab-c"} {
		if _, err := r.m.c.client.Routes.CreateRuleSet(context.Background(), &v1.CreateRuleSetRequest{Tenant: "t000", Receiver: "scanner1", Activate: i == 0,
			RuleSet: &v1.RuleSet{ArchiveRules: []*v1.ArchiveRule{{Name: rule, Storage: "main", When: "Modality = \"MR\""}}, Comment: "version " + rule}}); err != nil {
			t.Fatalf("making a rule set: %v", err)
		}
	}
}

// openRuleSets opens the rule set versions of the receiver of tenant t000.
func openRuleSets(r *rig) {
	r.key("enter", "enter", "r", "enter", "v")
	r.expect("Rule sets of scanner1")
}

// TestRuleSetVersionsAreListedViewedAndActivated guards a receiver's rule sets:
// the versions are listed newest first with the running one marked; a version
// opens on its rules; activating asks for the receiver's name typed and moves the mark;
// and running none is a choice of its own.
func TestRuleSetVersionsAreListedViewedAndActivated(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, routeSetup)
		makeRuleSets(t, r)
		openRuleSets(r)
		r.expect("VERSION", "yes", "new from file, makes a version from a JSON file")
		if w >= 100 {
			r.expect("version lab-c", "version lab-a")
		}
		r.key("enter")
		r.expect("Rule set scanner1@2", "─ Version ")
		r.expectWhole("─ Archive rules ", "lab-c", "Modality", "to main")
		r.expectRow("Running", "no")
		r.expectRow("Archive rule 1", "lab-c")
		r.key("esc")

		// Version 2 is under the cursor: activating asks for the receiver's name typed.
		// Activating leads through the dry run: what the version would decide
		// is read before the name is asked for.
		activations := r.calls("ActivateRuleSet")
		r.key("g")
		r.expect("Try rule set 2 of scanner1")
		r.key("enter")
		r.expect("Dry run of scanner1@2", "run it on the receiver")
		r.key("r")
		r.expect("Run rule set 2 on scanner1", "Type the name", "Tried on the latest")
		r.typeText("2")
		r.key("enter")
		r.expect("not done: type scanner1 exactly")
		if r.calls("ActivateRuleSet") != activations {
			t.Fatalf("an activation was sent with the receiver's name typed wrong")
		}
		r.key("ctrl+u")
		r.typeText("scanner1")
		r.key("enter")
		if r.calls("ActivateRuleSet") != activations+1 {
			t.Fatalf("the activation was not sent")
		}
		r.expect("Rule sets of scanner1", "receiver scanner1 runs rule set version 2")

		// None: version 0.
		r.key("z")
		r.expect("Run no rule set on scanner1")
		r.typeText("scanner1")
		r.key("enter")
		r.expect("receiver scanner1 runs no rule set")
	})
}

// TestExplainHidesValuesUnlessAskedAndSaysWhichSourceIsGiven guards the
// explanation of a rule set: the values each comparison saw are drawn only when
// they are asked for and then say they are audited; one source is needed, an
// instance or a file; a file is read and sent.
func TestExplainHidesValuesUnlessAskedAndSaysWhichSourceIsGiven(t *testing.T) {
	r := newRig(t, 140, 40, func(f *fakeserver.Server) {
		routeSetup(f)
		addCatalogPath(f, "t000", "pat-a", "stu-1", "ser-1")
	})
	makeRuleSets(t, r)
	openRuleSets(r)
	r.key("x")
	r.expect("Explain rule set 2 of scanner1")
	explains := r.calls("ExplainRoute")
	// Neither source, then both.
	r.submit()
	r.expect("give an instance or a file, one of the two")
	r.chooseCatalog("Instance", "pat-a/stu-1/ser-1")
	r.put("File", "/tmp/not-needed")
	r.submit()
	r.expect("give an instance or a file, one of the two")
	if r.calls("ExplainRoute") != explains {
		t.Fatalf("an explanation was asked for with no source or two")
	}
	// Values hidden by default.
	r.focus("File")
	r.key("ctrl+u")
	r.submit()
	r.expect("Explanation by scanner1@2", "─ Decision ")
	r.expectWhole("─ Rules ", "true, decided by PatientName = ? (tag 0010,0010, VR PN, present)")
	r.expectRow("Decision", "archive rule lab-c to main")
	r.expectRow("Forward rules", "to-pacs")
	r.expectRow("archive lab-c", "true, decided by")
	r.expectRow("Values", "hidden")
	r.refuse("Doe^Jane")
	if got := r.fake.LastExplain(); got.GetShowValues() || got.GetInstance().GetSeriesLabel() != "ser-1" || got.GetVersion() != 2 {
		t.Errorf("the explanation asked: %v", got)
	}

	// Values asked for: drawn, and the screen says they were recorded.
	r.key("esc", "x")
	r.chooseCatalog("Instance", "pat-a/stu-1/ser-1")
	r.focus("Show values")
	r.key("right")
	r.submit()
	r.expect("saw Doe^Jane", "shown, and recorded in the audit log")
	if !r.fake.LastExplain().GetShowValues() {
		t.Errorf("the values were not asked for")
	}

	// A file is read by the program and sent as the receiver would receive it.
	file := filepath.Join(t.TempDir(), "x.dcm")
	if err := os.WriteFile(file, []byte("DICM"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.key("esc", "x")
	r.put("File", file)
	r.put("Calling AE", "SCANNER1")
	r.submit()
	r.expect("Explanation by scanner1@2")
	if got := r.fake.LastExplain(); string(got.GetFile()) != "DICM" || got.GetCallingAeTitle() != "SCANNER1" {
		t.Errorf("the explanation asked: %v", got)
	}
	// A file that is not there says so.
	r.key("esc", "x")
	r.put("File", filepath.Join(t.TempDir(), "absent.dcm"))
	r.submit()
	r.expect("cannot read")
}

// TestExplainShowingValuesIsRefusedToAMaskedKey guards the audited choice: a
// masked key is offered no yes, and a server that refuses a masked caller's
// request for values says why on the form.
func TestExplainShowingValuesIsRefusedToAMaskedKey(t *testing.T) {
	setup := func(f *fakeserver.Server) {
		routeSetup(f)
		addCatalogPath(f, "t000", "pat-a", "stu-1", "ser-1")
	}
	r := newKeyRig(t, 140, 40, []keyGrant{{tenant: "t000", role: v1.Role_ROLE_OPERATOR}}, maskedKeySetup(setup))
	makeRuleSets(t, r)
	r.key("enter", "enter", "r", "enter", "v", "x")
	r.expect("Explain rule set 2 of scanner1", "[no]")
	r.focus("Show values")
	r.key("right")
	r.expect("[no]")
	r.refuse("[yes]")

	// A caller the server knows to be masked, though the screen did not: refused.
	r = newRig(t, 140, 40, setup)
	makeRuleSets(t, r)
	openRuleSets(r)
	r.fake.SetCallerMasked(true)
	r.key("x")
	r.chooseCatalog("Instance", "pat-a/stu-1/ser-1")
	r.focus("Show values")
	r.key("right")
	r.submit()
	r.expect("a masked key is never answered an original value", "Explain rule set 2 of scanner1")
	r.refuse("saw Doe^Jane")
}

// TestDryRunAndHitsShowWhatTheyCount guards the two reads of a rule set: a dry
// run shows each study beside the rules that routed it and its totals, a bound
// outside 1 to 1000 refused on the form, and the hits list the receptions each rule
// routed, "(default)" for none.
func TestDryRunAndHitsShowWhatTheyCount(t *testing.T) {
	r := newRig(t, 140, 40, routeSetup)
	makeRuleSets(t, r)
	openRuleSets(r)
	r.key("r")
	r.expect("Try rule set 2 of scanner1", "Studies")
	dry := r.calls("DryRunRoutes")
	r.key("ctrl+u")
	r.typeText("5000")
	r.key("enter")
	r.expect("studies is a whole number from 1 to 1000")
	if r.calls("DryRunRoutes") != dry {
		t.Fatalf("a dry run was asked for with a bound out of range")
	}
	r.key("ctrl+u")
	r.typeText("100")
	r.key("enter")
	r.expect("Dry run of scanner1@2", "─ Result ", "─ Studies ", "would go by rule lab-c")
	r.expectRow("Result", "1 the same, 1 changed, 0 unknown")
	r.expectRow("pat-a/stu-1", "same; went by rule lab-a of version 1")
	r.expectRow("pat-b/stu-1", "changed")
	r.key("esc", "h")
	r.expect("Route hits of scanner1@2", "lab-a", "12", "(default)", "4")
}

// TestRuleWordsSayWhereAStudyWent guards the words of a dry run for the rule
// that routed a study: a rule with its version, and, with none, the
// receiver's own storage and why (no rule set yet, or no rule of the version
// chose it), never a dash and an at sign.
func TestRuleWordsSayWhereAStudyWent(t *testing.T) {
	for _, c := range []struct {
		rule    string
		version int32
		want    string
	}{
		{"lab-a", 2, "rule lab-a of version 2"},
		{"", 0, "the receiver's own storage (no rule set yet)"},
		{"", 3, "no rule of version 3: the receiver's own storage"},
	} {
		if got := ruleWords(c.rule, c.version); got != c.want {
			t.Errorf("ruleWords(%q, %d) = %q, want %q", c.rule, c.version, got, c.want)
		}
	}
}

// TestRoutingKeysFollowTheRole guards the keys of the rule sets: a reader reads the
// versions and the hits only, an operator also explains and tries them, an admin
// also activates; and the server's own refusal of an operator's activation is
// shown on the form.
func TestRoutingKeysFollowTheRole(t *testing.T) {
	open := func(role v1.Role) *rig {
		r := newKeyRig(t, 140, 40, []keyGrant{{tenant: "t000", role: role}}, routeSetup)
		makeRuleSets(t, r)
		r.key("enter", "enter", "r", "enter", "v")
		r.expect("Rule sets of scanner1")
		helpOf(r, "Rule sets of scanner1")
		return r
	}
	r := open(v1.Role_ROLE_READER)
	r.expect("hits")
	r.refuse("explain", "dry run", "activate", "run none")
	r = open(v1.Role_ROLE_OPERATOR)
	r.expect("hits", "explain", "dry run")
	r.refuse("activate", "run none")
	r = open(v1.Role_ROLE_ADMIN)
	r.expect("hits", "explain", "dry run", "activate", "run none")
}
