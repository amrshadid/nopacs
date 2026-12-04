// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"
)

// TestEditChangesKeepLeadingSpaces guards the program's reading of an edit's
// fields as the command line reads its flags: each piece between semicolons
// is one change, a tag is trimmed, and a value loses its trailing spaces but
// keeps its leading ones, which are content in a text value (PS3.5 6.2); a
// refusal names the program's field.
func TestEditChangesKeepLeadingSpaces(t *testing.T) {
	got, err := editChanges(" SeriesDescription =  T1 axial  ; StudyID=7;", " StationName ")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].GetAttribute() != "SeriesDescription" || got[0].GetValue() != "  T1 axial" ||
		got[1].GetValue() != "7" || got[2].GetAttribute() != "StationName" || !got[2].GetRemove() {
		t.Errorf("changes %v", got)
	}
	if _, err := editChanges("SeriesDescription", ""); err == nil || !strings.Contains(err.Error(), `Set "SeriesDescription" is not Tag=Value`) {
		t.Errorf("a set without a value: %v", err)
	}
}
