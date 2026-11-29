package tui

import "testing"

// TestCatalogListsChangeOrderWithS guards the s key on the subject and session
// lists: it steps through the orders the server answers (newest, name, and for
// sessions study date), asks again from the first row, says which order it took,
// and the command under the table gets the matching --order flag.
func TestCatalogListsChangeOrderWithS(t *testing.T) {
	forSizes2(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, addLab)
		r.key("1", "enter", "c")
		r.expect("Subjects of lab1", "$ nopacs catalog subjects lab1")
		r.refuse("--order")
		before := r.calls("ListSubjects")
		r.key("s")
		r.expect("sorted by name", "$ nopacs catalog subjects lab1 --order label")
		if r.calls("ListSubjects") != before+1 {
			t.Errorf("s asked the server %d times, want once", r.calls("ListSubjects")-before)
		}
		r.key("s")
		r.expect("sorted newest first")
		r.refuse("--order")

		r.key("enter")
		r.expect("Sessions of sub-")
		r.key("s", "s")
		r.expect("sorted by study date, latest first", "--order study-date")
	})
}
