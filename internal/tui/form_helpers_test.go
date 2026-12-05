// SPDX-License-Identifier: Apache-2.0

package tui

// formOnTop is the form on top of the rig's stack, or a failure.
func (r *rig) formOnTop() formScreen {
	r.t.Helper()
	f, ok := r.m.top().(formScreen)
	if !ok {
		r.t.Fatalf("the screen on top is %T, not a form", r.m.top())
	}
	return f
}

// focus moves to the field with a label by tab, so a test of a form whose
// fields depend on the thing changed reads by name and not by position.
func (r *rig) focus(label string) {
	r.t.Helper()
	for range len(r.formOnTop().fields) + 1 {
		f := r.formOnTop()
		if f.fields[f.focus].label == label {
			return
		}
		r.key("tab")
	}
	r.t.Fatalf("the form has no field %q", label)
}

// put types text into the field with a label.
func (r *rig) put(label, text string) {
	r.t.Helper()
	r.focus(label)
	r.typeText(text)
}

// pick moves the choice of the field with a label to a word.
func (r *rig) pick(label, word string) {
	r.t.Helper()
	r.focus(label)
	for range len(r.formOnTop().fields[r.formOnTop().focus].choices) {
		f := r.formOnTop()
		if f.value(f.focus) == word {
			return
		}
		r.key("right")
	}
	r.t.Fatalf("the field %q offers no %q", label, word)
}

// submit sends the form: from its last field, enter.
func (r *rig) submit() {
	r.t.Helper()
	f := r.formOnTop()
	r.focus(f.fields[len(f.fields)-1].label)
	r.key("enter")
}

// mark marks a word of the multi-select field with a label, moving the cursor
// to it and pressing space.
func (r *rig) mark(label, word string) {
	r.t.Helper()
	r.focus(label)
	for range len(r.formOnTop().fields[r.formOnTop().focus].choices) {
		f := r.formOnTop()
		if fld := f.fields[f.focus]; fld.choices[fld.sel] == word {
			r.key("space")
			return
		}
		r.key("right")
	}
	r.t.Fatalf("the field %q offers no %q", label, word)
}
