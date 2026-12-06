// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

// removedMovers are the letters that once moved a cursor or a choice (vim's
// keys). No widget reads them as movement any more: the arrows are the one
// way to move, so a letter means only what its own screen says.
var removedMovers = []string{"j", "k", "h", "l"}

// arrowRig is a rig whose context a widget can be driven with directly.
func arrowRig(t *testing.T) (*rig, *ctx) {
	t.Helper()
	r := newRig(t, 100, 30, nil)
	return r, r.m.c
}

// threeActions are actions in two groups, none on a letter that moves.
func threeActions() []action {
	nop := func(*ctx, screen, any) tea.Cmd { return nil }
	return []action{
		{key: "a", help: "one", group: "First", do: nop},
		{key: "e", help: "two", group: "First", do: nop},
		{key: "d", help: "three", group: "Second", do: nop},
	}
}

// TestArrowsMoveTheMenuAndLettersDoNot guards the home menu: up and down move
// the cursor, and j, k, h and l leave it where it is.
func TestArrowsMoveTheMenuAndLettersDoNot(t *testing.T) {
	_, c := arrowRig(t)
	nop := func(*ctx) tea.Cmd { return nil }
	var s screen = menuScreen{items: []menuItem{{label: "A", open: nop}, {label: "B", open: nop}, {label: "C", open: nop}}}
	s, _ = s.update(c, keyMsg("down"))
	s, _ = s.update(c, keyMsg("down"))
	if got := s.(menuScreen).cursor; got != 2 {
		t.Fatalf("after two downs the cursor is %d, want 2", got)
	}
	s, _ = s.update(c, keyMsg("up"))
	if got := s.(menuScreen).cursor; got != 1 {
		t.Fatalf("after up the cursor is %d, want 1", got)
	}
	for _, l := range removedMovers {
		s, _ = s.update(c, keyMsg(l))
		if got := s.(menuScreen).cursor; got != 1 {
			t.Errorf("the letter %q moved the menu's cursor to %d", l, got)
		}
	}
}

// TestArrowsMoveTheListAndLettersDoNot guards every list: up and down move
// the cursor from row to row, and j, k, h and l do not.
func TestArrowsMoveTheListAndLettersDoNot(t *testing.T) {
	_, c := arrowRig(t)
	var s screen = listScreen{loaded: true, rows: []row{{cells: []string{"x"}}, {cells: []string{"y"}}, {cells: []string{"z"}}}}
	s, _ = s.update(c, keyMsg("down"))
	if got := s.(listScreen).cursor; got != 1 {
		t.Fatalf("after down the cursor is %d, want 1", got)
	}
	s, _ = s.update(c, keyMsg("up"))
	if got := s.(listScreen).cursor; got != 0 {
		t.Fatalf("after up the cursor is %d, want 0", got)
	}
	s, _ = s.update(c, keyMsg("down"))
	for _, l := range removedMovers {
		s, _ = s.update(c, keyMsg(l))
		if got := s.(listScreen).cursor; got != 1 {
			t.Errorf("the letter %q moved the list's cursor to %d", l, got)
		}
	}
}

// TestArrowsScrollTheDetailAndLettersDoNot guards a detail screen without
// actions: down scrolls it and up scrolls back, and j and k do not.
func TestArrowsScrollTheDetailAndLettersDoNot(t *testing.T) {
	_, c := arrowRig(t)
	lines := make([]string, 200)
	for i := range lines {
		lines[i] = "line"
	}
	var s screen = detailScreen{body: func(*ctx, any) []string { return lines }}
	s, _ = s.update(c, keyMsg("down"))
	s, _ = s.update(c, keyMsg("down"))
	if got := s.(detailScreen).scroll; got != 2 {
		t.Fatalf("after two downs the scroll is %d, want 2", got)
	}
	s, _ = s.update(c, keyMsg("up"))
	if got := s.(detailScreen).scroll; got != 1 {
		t.Fatalf("after up the scroll is %d, want 1", got)
	}
	for _, l := range removedMovers {
		s, _ = s.update(c, keyMsg(l))
		if got := s.(detailScreen).scroll; got != 1 {
			t.Errorf("the letter %q scrolled the detail to %d", l, got)
		}
	}
}

// TestArrowsMoveBetweenTheButtonsOfADetail guards the buttons of a detail
// screen (its actions): up and down move the selection from one to the next,
// and j and k do not.
func TestArrowsMoveBetweenTheButtonsOfADetail(t *testing.T) {
	_, c := arrowRig(t)
	var s screen = detailScreen{actions: threeActions(), arrowsOnly: true}
	s, _ = s.update(c, keyMsg("down"))
	if got := s.(detailScreen).sel; got != 1 {
		t.Fatalf("after down the selection is %d, want 1", got)
	}
	s, _ = s.update(c, keyMsg("up"))
	if got := s.(detailScreen).sel; got != 0 {
		t.Fatalf("after up the selection is %d, want 0", got)
	}
	for _, l := range removedMovers {
		s, _ = s.update(c, keyMsg(l))
		if got := s.(detailScreen).sel; got != 0 {
			t.Errorf("the letter %q moved the selection to %d", l, got)
		}
	}
}

// TestArrowsMoveBetweenTheGroupsOfADetail guards the groups of a detail
// screen, the tabs of its actions: right moves to the first action of the next
// group and left back, and h and l do not.
func TestArrowsMoveBetweenTheGroupsOfADetail(t *testing.T) {
	_, c := arrowRig(t)
	var s screen = detailScreen{actions: threeActions(), arrowsOnly: true}
	s, _ = s.update(c, keyMsg("right"))
	if got := s.(detailScreen).sel; got != 2 {
		t.Fatalf("after right the selection is %d, want 2 (the second group)", got)
	}
	for _, l := range removedMovers {
		s, _ = s.update(c, keyMsg(l))
		if got := s.(detailScreen).sel; got != 2 {
			t.Errorf("the letter %q moved the selection to %d", l, got)
		}
	}
	s, _ = s.update(c, keyMsg("left"))
	if got := s.(detailScreen).sel; got != 0 {
		t.Fatalf("after left the selection is %d, want 0 (the first group)", got)
	}
}

// TestArrowsMoveBetweenTheFieldsOfAFormAndLettersTypeOrDoNothing guards the
// form: up and down move between fields; a letter typed into a text field
// still types; on a choice field a letter changes nothing.
func TestArrowsMoveBetweenTheFieldsOfAFormAndLettersTypeOrDoNothing(t *testing.T) {
	_, c := arrowRig(t)
	var s screen = formScreen{heading: "F", fields: []formField{
		{label: "Name"},
		{label: "Pick", choices: []string{"one", "two", "three"}},
	}}
	for _, l := range removedMovers {
		s, _ = s.update(c, keyMsg(l))
	}
	if got := s.(formScreen).value(0); got != "jkhl" {
		t.Fatalf("the text field holds %q, want the letters typed: jkhl", got)
	}
	s, _ = s.update(c, keyMsg("down"))
	if got := s.(formScreen).focus; got != 1 {
		t.Fatalf("after down the focus is %d, want 1", got)
	}
	for _, l := range removedMovers {
		s, _ = s.update(c, keyMsg(l))
		if got := s.(formScreen).value(1); got != "one" {
			t.Errorf("the letter %q changed the choice to %q", l, got)
		}
	}
	s, _ = s.update(c, keyMsg("up"))
	if got := s.(formScreen).focus; got != 0 {
		t.Errorf("after up the focus is %d, want 0", got)
	}
}

// TestArrowsMoveTheYesNoChoiceAndLettersDoNot guards a yes/no field and a
// field of several marks: left and right move between the choices, and h and
// l do not.
func TestArrowsMoveTheYesNoChoiceAndLettersDoNot(t *testing.T) {
	_, c := arrowRig(t)
	var s screen = formScreen{heading: "F", fields: []formField{{label: "Sure", choices: []string{"no", "yes"}}}}
	s, _ = s.update(c, keyMsg("right"))
	if got := s.(formScreen).value(0); got != "yes" {
		t.Fatalf("after right the choice is %q, want yes", got)
	}
	for _, l := range removedMovers {
		s, _ = s.update(c, keyMsg(l))
		if got := s.(formScreen).value(0); got != "yes" {
			t.Errorf("the letter %q changed the choice to %q", l, got)
		}
	}
	s, _ = s.update(c, keyMsg("left"))
	if got := s.(formScreen).value(0); got != "no" {
		t.Fatalf("after left the choice is %q, want no", got)
	}

	var m screen = formScreen{heading: "F", fields: []formField{{label: "Many", multi: true, choices: []string{"a", "b", "c"}, picked: make([]bool, 3)}}}
	m, _ = m.update(c, keyMsg("right"))
	if got := m.(formScreen).fields[0].sel; got != 1 {
		t.Fatalf("after right the cursor of the marks is %d, want 1", got)
	}
	for _, l := range removedMovers {
		m, _ = m.update(c, keyMsg(l))
		if got := m.(formScreen).fields[0].sel; got != 1 {
			t.Errorf("the letter %q moved the marks' cursor to %d", l, got)
		}
	}
}

// TestNoHintNamesAMovementLetter guards the drawn keys: no key line names j,
// k, h or l as a way to move.
func TestNoHintNamesAMovementLetter(t *testing.T) {
	for _, s := range []screen{menuScreen{}, listScreen{}, detailScreen{}, formScreen{}} {
		for _, k := range s.keys() {
			for part := range strings.SplitSeq(k.key, "/") {
				if part == "j" || part == "k" {
					t.Errorf("%T names %q as a key (%q)", s, part, k.what)
				}
			}
		}
	}
}
