// SPDX-License-Identifier: Apache-2.0

package profile

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestTheReportTextWarning guards who is warned that typed report text
// stays: a version with the Clean Structured Content Option without the
// basic profile, in its warnings and first among its notes, though it also
// has more warnings of its rules; not one built on the basic profile, not
// one without the option, and not one whose own rules take the text or the
// report out of every file.
func TestTheReportTextWarning(t *testing.T) {
	option, basic := AnnexE("clean-structured-content"), AnnexE("basic")
	rl := func(name, keyword string, a *v1.ProfileAction, when ...*v1.ProfileCondition) *v1.ProfileRule {
		return &v1.ProfileRule{Name: name, Reason: "a test", Selector: &v1.ProfileSelector{Kind: &v1.ProfileSelector_Keyword{Keyword: keyword}}, Action: a, When: when}
	}
	removes := &v1.ProfileAction{Kind: &v1.ProfileAction_Remove{Remove: &v1.RemoveAction{}}}
	empties := &v1.ProfileAction{Kind: &v1.ProfileAction_Empty{Empty: &v1.EmptyAction{}}}
	cleans := &v1.ProfileAction{Kind: &v1.ProfileAction_Clean{Clean: &v1.CleanAction{}}}
	onSR := &v1.ProfileCondition{Subject: v1.ConditionSubject_CONDITION_SUBJECT_MODALITY, Test: &v1.ProfileCondition_Equals{Equals: "SR"}}
	for _, c := range []struct {
		name    string
		bases   []string
		rules   []*v1.ProfileRule
		unnamed v1.UnnamedElements
		warned  bool
	}{
		{name: "the option alone", bases: []string{option}, warned: true},
		{name: "with another option", bases: []string{option, AnnexE("clean-descriptors")}, warned: true},
		{name: "with the basic profile", bases: []string{basic, option}},
		{name: "the basic profile alone", bases: []string{basic}},
		{name: "another option alone", bases: []string{AnnexE("clean-descriptors")}},
		{name: "text emptied", bases: []string{option}, rules: []*v1.ProfileRule{rl("t", "TextValue", empties)}},
		{name: "text removed", bases: []string{option}, rules: []*v1.ProfileRule{rl("t", "TextValue", removes)}},
		{name: "report removed", bases: []string{option}, rules: []*v1.ProfileRule{rl("c", "ContentSequence", removes)}},
		{name: "unnamed removed", bases: []string{option}, unnamed: v1.UnnamedElements_UNNAMED_ELEMENTS_REMOVE},
		{name: "text cleaned", bases: []string{option}, rules: []*v1.ProfileRule{rl("t", "TextValue", cleans)}, warned: true},
		{name: "text removed from some files", bases: []string{option}, rules: []*v1.ProfileRule{rl("t", "TextValue", removes, onSR)}, warned: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, problems := Expand(&v1.ProfileDocument{Bases: c.bases, Rules: c.rules, Unnamed: c.unnamed}, Shipped())
			if problems != nil {
				t.Fatal(problems)
			}
			ws, err := Warnings(e)
			if err != nil {
				t.Fatal(err)
			}
			got := len(ws) > 0 && ws[0].Code == CodeKeepsReportText
			if got != c.warned {
				t.Errorf("warned %v, want %v: %v", got, c.warned, ws)
			}
			notes := DescribeNotes(e)
			if noted := strings.HasPrefix(notes[0], "Warning: the text typed into a structured report stays"); noted != c.warned {
				t.Errorf("first note %q, want the warning %v", notes[0], c.warned)
			}
		})
	}
}
