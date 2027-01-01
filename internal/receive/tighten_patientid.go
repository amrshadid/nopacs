// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"slices"
	"strings"

	"github.com/amrshadid/nopacs/internal/deid/engine"
)

// onlyStaleLabel reports whether changes is the top-level Patient ID alone,
// changed for the value it still holds and not by a rule the newer version
// has (its path in leftHere), under a version after whose action there a
// reception writes the patient label.
func onlyStaleLabel(changes []Tightening, leftHere []string, olderAction string) bool {
	return labelWritingActions[olderAction] && len(changes) == 1 && changes[0].Path == patientIDPath && slices.Contains(leftHere, patientIDPath)
}

// withStaleLabel returns changes with the top-level Patient ID added when
// the archived file holds a patient label that is no longer the patient's:
// the older version's action there (olderAction) is one after which a
// reception writes the label (labelWritingActions), so the archived value
// (archivedID) is the label the patient had when the file was archived, and
// the newer version's run, with the label written as a reception under it
// writes it (labelPatientID), gives the current one (newID). That is the
// case of a patient relabeled after the file was archived. Without it a
// rewrite whose newer and older actions at Patient ID are the same keeps
// the old label there while a template writes the new one elsewhere (into
// Clinical Trial Subject ID, PS3.3 C.7.1.3), and the file disagrees with
// itself and with the catalog. The change copies the newer run's Patient
// ID into the file, so the label comes from labelPatientID alone.
//
// The change also keeps the archived value searched for in the new file
// and the labels (tightenNeedles): a value that is not exactly the current
// label is not known to be the archive's own (PS3.15 E.1 fails closed), so
// it is searched for as a reception under the newer version searches what
// it takes out. It is called only for a file with a change: one whose own
// version would take the archived value out has that change already
// (leftoversOf). changes is returned as it is
// when the file holds no Patient ID (both is false), or one archived empty
// or a dummy (TightenFile writes the label there itself, as it is no value
// to search for), when the newer run left none or another value, or when
// a change of Patient ID is already in it.
func withStaleLabel(changes []Tightening, newer []engine.Entry, olderAction, archivedID, newID string, both bool, patientLabel string,
	dummies []string) []Tightening {
	want := PatientIDOfLabel(patientLabel)
	if !both || want == "" || newID != want || archivedID == newID || archivedID == "" || slices.Contains(dummies, archivedID) ||
		!labelWritingActions[olderAction] {
		return changes
	}
	if slices.ContainsFunc(changes, func(c Tightening) bool { return c.Path == patientIDPath }) {
		return changes
	}
	at := slices.IndexFunc(newer, func(e engine.Entry) bool { return e.Path == patientIDPath })
	if at < 0 {
		return changes
	}
	c := Tightening{Path: patientIDPath, Tag: uint32(patientIDTag), Action: newer[at].Action}
	// Kept in the order the data set is walked, as TightenFile gives them:
	// a top-level element's path is its tag in hexadecimal, so the paths
	// sort as the tags do.
	i := slices.IndexFunc(changes, func(o Tightening) bool { return strings.Compare(o.Path, patientIDPath) > 0 })
	if i < 0 {
		i = len(changes)
	}
	return slices.Insert(changes, i, c)
}
