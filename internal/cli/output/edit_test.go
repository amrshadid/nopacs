// SPDX-License-Identifier: Apache-2.0

package output

import (
	"strings"
	"testing"
)

// TestEditChanges guards the one reading of a header edit's changes, which
// the command line and the program share: sets first, in order, tags
// trimmed, a value trimmed of its trailing spaces only (leading spaces are
// content in a text value, PS3.5 6.2), and each malformed change refused
// with what was wrong, named as the caller names the list.
func TestEditChanges(t *testing.T) {
	got, err := EditChanges([]string{" SeriesDescription =  T1 axial  ", "StudyID=7"}, []string{" StationName"}, "--set", "--remove")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"SeriesDescription=  T1 axial", "StudyID=7", "-StationName"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i, c := range got {
		s := c.GetAttribute() + "=" + c.GetValue()
		if c.GetRemove() {
			s = "-" + c.GetAttribute()
		}
		if s != want[i] {
			t.Errorf("change %d = %q, want %q", i, s, want[i])
		}
	}
	for _, c := range []struct {
		set, remove []string
		want        string
	}{
		{[]string{"SeriesDescription"}, nil, `--set "SeriesDescription" is not Tag=Value`},
		{[]string{" =x"}, nil, "is not Tag=Value"},
		{nil, []string{"  "}, "--remove names no attribute"},
		{nil, nil, "name what to change: --set Tag=Value to set, or --remove Tag to remove"},
	} {
		if _, err := EditChanges(c.set, c.remove, "--set", "--remove"); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("EditChanges(%q, %q) = %v, want %q", c.set, c.remove, err, c.want)
		}
	}
}
