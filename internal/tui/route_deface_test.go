// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestRuleFormChoosesAnArchiveRulesDefacing guards the rule form's Deface
// field: it starts at what the rule holds, a rule that follows is not drawn
// with a mode, and a mode picked is kept in the rule and drawn in the editor's
// line. Without the field a rule edited here would lose the mode it was
// written with.
func TestRuleFormChoosesAnArchiveRulesDefacing(t *testing.T) {
	r := newRig(t, 140, 40, editorSetup)
	if _, err := r.m.c.client.Routes.CreateRuleSet(t.Context(), &v1.CreateRuleSetRequest{Tenant: "t000", Receiver: "scanner1",
		RuleSet: &v1.RuleSet{ArchiveRules: []*v1.ArchiveRule{
			{Name: "heads", Storage: "main", When: `Modality = "MR"`, Deface: v1.DefaceMode_DEFACE_MODE_ON},
			{Name: "rest", Storage: "main"},
		}}}); err != nil {
		t.Fatal(err)
	}
	openRuleSets(r)
	r.key("v")
	r.expect("1 heads", "deface on")
	r.refuse("2 rest  when every study  to main, deface")

	r.key("e")
	r.expect("Change rule 1 of scanner1")
	if got := r.formOnTop().valueOf(lblDeface); got != "on" {
		t.Fatalf("the form holds deface %q, want on", got)
	}
	r.pick(lblDeface, "required")
	keepRule(r)
	r.expect("1 heads", "deface required")
}
