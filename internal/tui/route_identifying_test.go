// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"os"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// plainNamedRuleSet is a rule set whose archive rule labels its patients by
// the Patient ID as received: refused at a receiver that archives as
// received unless a person keeps it.
const plainNamedRuleSet = `{"archiveRules":[{"name":"lab-id","storage":"main","naming":{"patient":"sub-{PatientID}","study":"stu-{#StudyInstanceUID}","series":"ser-{#SeriesInstanceUID}"}}]}`

// TestRuleSetFromAFileAsksBeforeIdentifyingLabels guards the making of a
// version whose archive rule would put a value naming a person into labels
// as received: the server's refusal is shown, a question asks first with
// --allow-identifying-labels in its command line, no sends nothing, and yes
// sends the version again with the allow and lands on it.
func TestRuleSetFromAFileAsksBeforeIdentifyingLabels(t *testing.T) {
	r := newRig(t, 140, 40, routeSetup)
	makeRuleSets(t, r)
	openRuleSets(r)
	r.key("n")
	r.expect("Make a rule set version for scanner1 from a file")
	r.typeText(ruleSetFile(t, plainNamedRuleSet))
	r.key("enter", "enter")
	r.expect("save anyway", "PatientID", "Labels are never withheld", "--allow-identifying-labels")
	creates, _ := r.fake.RouteChanges()
	if n := len(creates); n != 3 || creates[2].GetAllowIdentifyingLabels() {
		t.Fatalf("the first request: %d creations, the last %v", n, creates[n-1])
	}
	r.submit()
	if creates, _ = r.fake.RouteChanges(); len(creates) != 3 {
		t.Fatalf("a no sent the version again: %d creations", len(creates))
	}
	r.key("enter")
	r.expect("save anyway")
	r.pick(lblKeepIdentifying, "yes")
	r.submit()
	r.expect("Rule set scanner1@3 is made, not running")
	creates, _ = r.fake.RouteChanges()
	// The second refusal, asked again, is the fourth; the yes the fifth.
	if len(creates) != 5 || creates[3].GetAllowIdentifyingLabels() || !creates[4].GetAllowIdentifyingLabels() {
		t.Errorf("the yes sent %d creations, the last %v", len(creates), creates[len(creates)-1])
	}
}

// TestAYesSendsTheRulesTheQuestionWasAbout guards the yes to the question on
// identifying labels when the file changes between the question and the
// answer: the version is made from the rules first read, the ones the person
// was asked about, never from the file read again, which could name a value
// they did not see.
func TestAYesSendsTheRulesTheQuestionWasAbout(t *testing.T) {
	r := newRig(t, 140, 40, routeSetup)
	makeRuleSets(t, r)
	openRuleSets(r)
	r.key("n")
	r.expect("Make a rule set version for scanner1 from a file")
	path := ruleSetFile(t, plainNamedRuleSet)
	r.typeText(path)
	r.key("enter", "enter")
	r.expect("save anyway", "PatientID")
	changed := strings.Replace(plainNamedRuleSet, `"name":"lab-id"`, `"name":"lab-name"`, 1)
	changed = strings.Replace(changed, "sub-{PatientID}", "sub-{PatientName}", 1)
	if err := os.WriteFile(path, []byte(changed), 0o600); err != nil {
		t.Fatal(err)
	}
	r.pick(lblKeepIdentifying, "yes")
	r.submit()
	r.expect("Rule set scanner1@3 is made, not running")
	creates, _ := r.fake.RouteChanges()
	last := creates[len(creates)-1]
	rules := last.GetRuleSet().GetArchiveRules()
	if !last.GetAllowIdentifyingLabels() || len(rules) != 1 || rules[0].GetName() != "lab-id" || rules[0].GetNaming().GetPatient() != "sub-{PatientID}" {
		t.Errorf("the yes sent %v, want the rule lab-id with sub-{PatientID} the question named, allowed", last)
	}
}

// TestActivatingARuleSetAsksBeforeIdentifyingLabels guards running a stored
// version (going back to one included) whose archive rule would put a value
// naming a person into labels as received: the refusal leads to the same
// question, and only its yes sends the activation with the allow.
func TestActivatingARuleSetAsksBeforeIdentifyingLabels(t *testing.T) {
	r := newRig(t, 140, 40, routeSetup)
	makeRuleSets(t, r)
	if _, err := r.m.c.client.Routes.CreateRuleSet(t.Context(), &v1.CreateRuleSetRequest{Tenant: "t000", Receiver: "scanner1", AllowIdentifyingLabels: true,
		RuleSet: &v1.RuleSet{ArchiveRules: []*v1.ArchiveRule{{Name: "lab-id", Storage: "main",
			Naming: &v1.NamingRule{Patient: "sub-{PatientID}", Study: "stu-{#StudyInstanceUID}", Series: "ser-{#SeriesInstanceUID}"}}}}}); err != nil {
		t.Fatal(err)
	}
	openRuleSets(r)
	r.fake.SetRouteAnswers(nil, &v1.DryRunRoutesResponse{Version: 3, Same: 1}, nil)
	r.key("g")
	r.expect("Try rule set 3 of scanner1")
	r.key("enter")
	r.expect("Dry run of scanner1@3")
	r.key("r")
	r.expect("Run rule set 3 on scanner1")
	r.typeText("scanner1")
	r.key("enter")
	r.expect("save anyway", "PatientID", "nopacs route activate t000 scanner1 3 --allow-identifying-labels")
	_, acts := r.fake.RouteChanges()
	if len(acts) != 1 || acts[0].GetAllowIdentifyingLabels() {
		t.Fatalf("the first activation: %v", acts)
	}
	r.pick(lblKeepIdentifying, "yes")
	r.submit()
	r.expect("receiver scanner1 runs rule set version 3")
	if _, acts = r.fake.RouteChanges(); len(acts) != 2 || !acts[1].GetAllowIdentifyingLabels() || acts[1].GetVersion() != 3 {
		t.Errorf("the yes sent %v", acts)
	}
}
