// SPDX-License-Identifier: Apache-2.0

package auditmsg

import (
	"strings"
	"testing"
)

// TestABatchedReadNamesEachRowItRead guards the message of a batched read,
// which names no one patient or study in its object: a Query (110112) message
// (PS3.15 A.5.3.10) with a participant object for every id the entry holds,
// in one detail or over numbered ones, and none for a value that was no id.
func TestABatchedReadNamesEachRowItRead(t *testing.T) {
	c := New(Options{InstallationID: "inst-1"})
	for method, level := range map[string]string{"BatchGetPatients": "patient-id", "BatchGetStudies": "study-id"} {
		for name, details := range map[string][]string{
			"one detail":       {"ids", "x_one,x_two,invalid,x_three", "count", "4"},
			"numbered details": {"ids_1", "x_one,x_two", "ids_2", "invalid,x_three", "count", "4"},
		} {
			out := string(convert(t, c, entry("/nopacs.v1.CatalogService/"+method, detail(details...))))
			if !strings.Contains(out, "110112") {
				t.Errorf("%s, %s: not a Query message: %s", method, name, out)
			}
			for _, id := range []string{"x_one", "x_two", "x_three"} {
				if !strings.Contains(out, `ParticipantObjectID="`+id+`"`) {
					t.Errorf("%s, %s: no participant object %s: %s", method, name, id, out)
				}
			}
			if got := strings.Count(out, level); got != 3 || strings.Contains(out, `ParticipantObjectID="invalid"`) {
				t.Errorf("%s, %s: %d objects of type %s, want 3 and none for invalid: %s", method, name, got, level, out)
			}
		}
	}
}
