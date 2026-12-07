// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// TestEventTypesExplainEachRowWhereItIsChosen guards the screen that marks a
// webhook's event types: the count against the limit and what "every type"
// means are said at the top, and for the row under the cursor (a preset, the
// choice of every type, a group, a type) the line under the list says what
// marking it does and when it fires, at 80 by 24 and at 200 by 50.
func TestEventTypesExplainEachRowWhereItIsChosen(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, addPeers)
		r.key("1", "enter", "W", "a")
		r.focus(lblHookTypes)
		r.key("enter")
		scr, ok := r.m.top().(eventTypesScreen)
		if !ok {
			t.Fatalf("the screen on top is %T, not the event types", r.m.top())
		}
		r.expectJoined("every type is delivered (none is marked, and there is no limit)", "Space marks the row under the cursor")
		for i, row := range scr.rows {
			r.m.stack[len(r.m.stack)-1] = withCursor(r.m.top().(eventTypesScreen), i)
			want := scr.eventRowAbout(row)
			flat := strings.Join(strings.Fields(r.screen()), " ")
			if want == "" || !strings.Contains(flat, strings.Join(strings.Fields(want), " ")) {
				t.Fatalf("row %d (kind %d %q): the line under the list is not on the screen\nwant %q\n%s", i, row.kind, row.word, want, r.screen())
			}
		}
		// A group says it marks its types now and not those added later; the
		// preset says it replaces what is marked.
		for _, want := range []string{"Marking the group marks its", "not added to a webhook made before it", "It replaces what is marked now", "types added to the archive later too"} {
			found := false
			for _, row := range scr.rows {
				found = found || strings.Contains(scr.eventRowAbout(row), want)
			}
			if !found {
				t.Errorf("no row says %q", want)
			}
		}
		r.key("down")
		r.key("space")
		r.expectJoined("types marked (a webhook names at most 16)")
	})
}

// withCursor is the screen with the cursor on a row.
func withCursor(s eventTypesScreen, i int) eventTypesScreen {
	s.cursor = i
	return s
}

// TestEveryGroupAndPresetIsExplained guards the lists the screen is made
// from: each group and each preset, of a tenant's webhook and of the
// installation's, has the sentence that says when it fires.
func TestEveryGroupAndPresetIsExplained(t *testing.T) {
	for _, inst := range []bool{false, true} {
		for _, g := range eventGroupsFor(inst) {
			if strings.TrimSpace(groupAbout[g.name]) == "" {
				t.Errorf("the group %q is not explained", g.name)
			}
		}
		for _, p := range eventPresetsFor(inst) {
			if strings.TrimSpace(presetAbout[p.name]) == "" {
				t.Errorf("the preset %q is not explained", p.name)
			}
		}
	}
}

// TestSelectionSaysWhatItHoldsAndWhatNext guards the screen of marked rows: it
// says how many references are selected, that a plan counts them exactly, and
// what each key of the tab menu does with them, each only for a caller who
// has it; and it says what marks are when nothing is.
func TestSelectionSaysWhatItHoldsAndWhatNext(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, func(f *fakeserver.Server) { addLab(f) })
		r.key("1", "enter")
		r.key("c")
		r.key("enter")
		r.key("space")
		r.key("V")
		if _, ok := r.m.top().(listScreen); !ok {
			t.Fatalf("the screen on top is %T", r.m.top())
		}
		r.expectJoined("1 reference selected", "A plan lists the archive and counts the files exactly",
			"Next, tab opens the actions: download it to a folder; send it to a sender; copy or move it to another tenant; delete it as a batch",
			"show what they will do before you confirm")
	})
}

// TestDryRunResultShowsBothWaysToRunAtTheSmallestSize guards the result of a
// dry run: at 80 by 24 and at 200 by 50 the explanation, the counts and both
// actions (run it, force it) are on the screen, so the way to go on is never
// below the fold.
func TestDryRunResultShowsBothWaysToRunAtTheSmallestSize(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, routeSetup)
		makeRuleSets(t, r)
		openRuleSets(r)
		r.key("r")
		r.key("enter")
		r.expectJoined("Dry run of scanner1@2", "What next", "1 the same, 1 changed, 0 unknown",
			"run it on the receiver", "force it past an untried profile version")
	})
}

// TestActivateOfAListedVersionLeadsToItsDryRun guards the list of rule sets:
// its activate key opens the dry run of that version, and asks the server to
// run nothing until the result's own action is chosen.
func TestActivateOfAListedVersionLeadsToItsDryRun(t *testing.T) {
	r := newRig(t, 100, 30, routeSetup)
	makeRuleSets(t, r)
	openRuleSets(r)
	before := r.calls("ActivateRuleSet")
	r.key("g")
	r.expect("Try rule set 2 of scanner1")
	if r.calls("ActivateRuleSet") != before {
		t.Fatal("activate ran the version before it was tried")
	}
}
