package tui

// choose picks a word in the field with a label that is a picker: enter
// opens the list, the word typed narrows it, enter takes the row.
func (r *rig) choose(label, word string) {
	r.t.Helper()
	r.focus(label)
	r.key("enter")
	r.typeText(word)
	r.key("enter")
	if got := r.formOnTop().valueOf(label); got != word {
		r.t.Fatalf("the picker %q holds %q, want %q", label, got, word)
	}
}

// fillTransfer fills the transfer form: the source typed, the target tenant
// picked when one is given, and the reason typed.
func (r *rig) fillTransfer(source, to, reason string) {
	r.t.Helper()
	r.put(lblTransferSource, source)
	if to != "" {
		r.choose(lblTransferTo, to)
	}
	r.put("Reason", reason)
}
