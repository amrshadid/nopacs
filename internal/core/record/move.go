// SPDX-License-Identifier: Apache-2.0

package record

import "github.com/amrshadid/nopacs/internal/core/label"

// KindMove files a study, with its series, under another patient that
// exists, or merges a whole patient into another (every study moved, the
// emptied patient hidden). Like a relabel it copies every object to its key
// under the new labels before its publish and keeps the old ones until its
// purge; unlike a relabel it is undone after its publish, until its purge.
const KindMove Kind = "move"

// CopiesObjects reports whether a correction of kind k copies every object
// of its series to keys under new labels before its publish, its old tree
// kept until its purge: a relabel and a move. Their copies are swept from
// every copy when they are not published, or taken back.
func (k Kind) CopiesObjects() bool { return k == KindRelabel || k == KindMove }

// Move says where a move files its studies.
type Move struct {
	// Level is LevelStudy for one study moved, LevelPatient for a whole
	// patient merged into another.
	Level string `json:"level"`
	// From and To are the patient's label before and the label of the
	// patient the studies are filed under after.
	From string `json:"from"`
	To   string `json:"to"`
}

// validMove checks a move: its series those of one study (or one patient
// for a merge), From their patient, To another patient's label, and nothing
// of another kind.
func (c Correction) validMove() error {
	m := c.Move
	if m == nil || c.Relabel != nil || c.Replace != nil || len(c.Edits) > 0 || len(c.Instances) > 0 || c.Level != "" {
		return bad("a move has its move and nothing of a relabel, a replace, an edit or a delete")
	}
	if m.Level != LevelPatient && m.Level != LevelStudy {
		return bad("a move's level is patient or study")
	}
	// Another patient: a label that differs only in case is the same one.
	if !label.Valid(m.From) || !label.Valid(m.To) || label.Fold(m.From) == label.Fold(m.To) {
		return bad("the studies are already under this patient: name another one")
	}
	if err := c.within(m.Level); err != nil {
		return err
	}
	if c.Series[0].Patient != m.From {
		return bad("a move's from is its series' patient")
	}
	return nil
}
