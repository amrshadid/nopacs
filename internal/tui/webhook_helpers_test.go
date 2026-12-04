// SPDX-License-Identifier: Apache-2.0

package tui

import "strings"

// moveToType moves the cursor of the event types screen on top to the row
// of a type, a group or a preset named by its word or its start.
func (r *rig) moveToType(word string) {
	r.t.Helper()
	for range 200 {
		s, ok := r.m.top().(eventTypesScreen)
		if !ok {
			r.t.Fatalf("the top screen is %T, want the event types", r.m.top())
		}
		row := s.rows[s.cursor]
		if row.kind == rowType && row.word == word {
			return
		}
		at := -1
		for i, o := range s.rows {
			if o.kind == rowType && o.word == word {
				at = i
			}
		}
		if at < 0 {
			r.t.Fatalf("the event types hold no %q", word)
		}
		if at > s.cursor {
			r.key("down")
		} else {
			r.key("up")
		}
	}
	r.t.Fatalf("the cursor did not reach %q", word)
}

// markTypes opens the event types of the webhook form on top, marks each
// type named, and comes back to the form.
func (r *rig) markTypes(words ...string) {
	r.t.Helper()
	r.focus(lblHookTypes)
	r.key("enter")
	for _, w := range words {
		r.moveToType(w)
		r.key("space")
	}
	r.key("enter")
}

// testAndAdd submits the webhook form, which makes the test delivery, and
// chooses the first item of the steps screen that follows: Add (or Save the
// change), which makes the one real request.
func (r *rig) testAndAdd() {
	r.t.Helper()
	f := r.formOnTop()
	last := f.fields[len(f.fields)-1]
	r.focus(last.label)
	// Enter on the event types opens them first, and again closes them; only
	// then does it send the form.
	if last.open != nil && !f.armed {
		r.key("enter", "enter")
	}
	r.key("enter")
	r.expect("nothing is saved yet")
	r.key("enter")
}

// pickPrefix moves the choice of the field with a label to the one whose
// words start with prefix: a choice worded with a date that changes by the
// day is found by its start.
func (r *rig) pickPrefix(label, prefix string) {
	r.t.Helper()
	r.focus(label)
	for range len(r.formOnTop().fields[r.formOnTop().focus].choices) {
		f := r.formOnTop()
		if strings.HasPrefix(f.value(f.focus), prefix) {
			return
		}
		r.key("right")
	}
	r.t.Fatalf("the field %q offers nothing that starts with %q", label, prefix)
}
