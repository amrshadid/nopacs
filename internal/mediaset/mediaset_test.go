// SPDX-License-Identifier: Apache-2.0

package mediaset_test

import (
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/mediaset"
)

// TestFileIDsAreNumberedInTheOrderMetAndRestored guards PS3.10 8.2 and 8.5:
// each File ID has five components of at most eight characters of A-Z, 0-9
// and "_"; patients, studies, series and instances are numbered from 1 under
// their parents in the order met; an instance met again keeps its ID; and
// numbers kept and restored are never given twice.
func TestFileIDsAreNumberedInTheOrderMetAndRestored(t *testing.T) {
	ids := mediaset.NewIDs()
	first, fresh := ids.Assign([4]string{"p1", "s1", "r1", "i1"})
	second, _ := ids.Assign([4]string{"p1", "s1", "r1", "i2"})
	third, _ := ids.Assign([4]string{"p2", "s1", "r1", "i1"})
	again, fresh2 := ids.Assign([4]string{"p1", "s1", "r1", "i1"})
	if !fresh || fresh2 || first != again || first != "DICOM/P0000001/S0000001/R0000001/I0000001" ||
		second != "DICOM/P0000001/S0000001/R0000001/I0000002" || third != "DICOM/P0000002/S0000001/R0000001/I0000001" {
		t.Fatalf("IDs: %q %q %q %q", first, second, third, again)
	}
	for _, id := range []string{first, second, third} {
		for _, c := range strings.Split(id, "/") {
			if len(c) > 8 || strings.Trim(c, "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_") != "" {
				t.Errorf("component %q of %q is not a File ID component", c, id)
			}
		}
	}

	kept := ids.List()
	next := mediaset.NewIDs()
	if err := next.Restore(kept); err != nil {
		t.Fatal(err)
	}
	if id, fresh := next.Assign([4]string{"p1", "s1", "r1", "i3"}); !fresh || id != "DICOM/P0000001/S0000001/R0000001/I0000003" {
		t.Errorf("a number given twice after a restore: %q", id)
	}
	if err := mediaset.NewIDs().Restore([]mediaset.Entry{{Ref: "a/b/c/d", FileID: "DICOM/x"}}); err == nil {
		t.Errorf("a File ID of another layout was restored")
	}
}

// TestFileSetIDAndUIDsAreStable guards PS3.10 8.4 (a File-set ID of at most 16
// characters of A-Z, 0-9 and "_") and a DICOMDIR that is the same bytes when
// made twice (its UID is under the 2.25 root, PS3.5 B.2, from a seed).
func TestFileSetIDAndUIDsAreStable(t *testing.T) {
	if got := mediaset.FileSetID("lab-1 study (very long name indeed)"); got != "LAB_1_STUDY__VER" {
		t.Errorf("FileSetID = %q", got)
	}
	if got := mediaset.FileSetID("---"); got != "NOPACS" {
		t.Errorf("FileSetID of nothing = %q", got)
	}
	a, b := mediaset.UIDOf("pkg_0001"), mediaset.UIDOf("pkg_0002")
	if a == b || a != mediaset.UIDOf("pkg_0001") || !strings.HasPrefix(a, "2.25.") || len(a) > 64 {
		t.Errorf("UIDs: %q %q", a, b)
	}
}

// TestIndexRefusesAHeaderWithoutUIDs guards the records' keys (PS3.3 F.5): an
// instance whose header lacks the UIDs a record needs is refused and the index
// is unchanged.
func TestIndexRefusesAHeaderWithoutUIDs(t *testing.T) {
	ds, err := mediaset.HeaderFromJSON([]byte(`{"00100020":{"vr":"LO","Value":["P1"]}}`), mediaset.SyntaxExplicitLE)
	if err != nil {
		t.Fatal(err)
	}
	x := mediaset.NewIndex("LAB", mediaset.UIDOf("x"))
	if err := x.Add([]string{"DICOM", "P0000001", "S0000001", "R0000001", "I0000001"}, ds); err == nil || x.Len() != 0 {
		t.Errorf("a header without UIDs: %v, %d indexed", err, x.Len())
	}
}
