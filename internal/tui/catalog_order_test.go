// SPDX-License-Identifier: Apache-2.0

package tui

import "testing"

// TestCatalogListsChangeOrderWithS guards the s key on the patient and study
// lists: it steps through the orders the server answers (newest, name, and for
// studies the study date), asks again from the first row, says which order it took,
// and the command under the table gets the matching --order flag.
func TestCatalogListsChangeOrderWithS(t *testing.T) {
	forSizes2(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, addLab)
		r.key("1", "enter", "c")
		r.expect("Patients of lab1", "$ nopacs catalog patients lab1")
		r.refuse("--order")
		before := r.calls("ListPatients")
		r.key("s")
		r.expect("sorted by name", "$ nopacs catalog patients lab1 --order label")
		if r.calls("ListPatients") != before+1 {
			t.Errorf("s asked the server %d times, want once", r.calls("ListPatients")-before)
		}
		r.key("s")
		r.expect("sorted newest first")
		r.refuse("--order")

		r.key("enter")
		r.expect("Studies of pat-")
		r.key("s", "s")
		r.expect("sorted by study date, latest first", "--order study-date")
	})
}
