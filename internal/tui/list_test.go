// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"
)

// columnStarts are the cells where a header's words begin after a run of two
// spaces or more: the columns of a table, as its header draws them.
func columnStarts(header string) []int {
	var out []int
	runes := []rune(header)
	for i := range runes {
		if runes[i] != ' ' && (i == 0 || i >= 2 && runes[i-1] == ' ' && runes[i-2] == ' ') {
			out = append(out, i)
		}
	}
	return out
}

// TestTableCellsStartAtTheLeft guards one rule of every table: a cell,
// numbers included, starts at the left of its column, as its header does,
// so the eye finds each column's values at one edge. A number padded on its
// left would leave the cell under its header blank.
func TestTableCellsStartAtTheLeft(t *testing.T) {
	if got := fitCell("12", 6); got != "12    " {
		t.Errorf("fitCell(12, 6) = %q, want the number at the left", got)
	}
	r := newRig(t, 160, 30, addLab)
	r.key("1", "enter", "c")
	r.expect("Patients of lab1", "pat-u7ltdkd4")
	for _, screen := range []string{"patients", "studies", "series"} {
		lines := r.lines()
		head := -1
		for i, l := range lines {
			if strings.Contains(l, "INSTANCES") || strings.Contains(l, "SERIES") {
				head = i
				break
			}
		}
		if head < 0 || head+1 >= len(lines) {
			t.Fatalf("%s: no table header found:\n%s", screen, r.screen())
		}
		// The cursor's marker stands in the gutter, left of every column.
		row := []rune(strings.Replace(lines[head+1], ">", " ", 1) + strings.Repeat(" ", 200))
		for _, at := range columnStarts(lines[head]) {
			if row[at] == ' ' {
				t.Errorf("%s: the cell under the header at column %d starts with a space:\n%s\n%s", screen, at, lines[head], lines[head+1])
			}
		}
		r.key("enter")
	}
}
