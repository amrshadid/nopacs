// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"context"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
)

// ReasonRelabeled is the reason a lookup by labels a committed relabel
// moved carries, as the API contract names it (access.proto, "not found"):
// a client that holds the old labels is told where the data is now, rather
// than that it is gone. fault's table of reasons holds the word.
const ReasonRelabeled = fault.ReasonRelabeled

// MaxRelabelSteps bounds how many relabels one lookup follows, one after
// another (a patient relabeled, then relabeled again).
const MaxRelabelSteps = 64

// Relabeled is where the relabels of a tenant moved a patient, a study or
// a series named by labels it no longer has.
type Relabeled struct {
	// Correction is the id of the last relabel followed.
	Correction string
	// To is the labels the data has now, at the depth asked: a patient's
	// alone, a study's with its patient's, or all three for a series.
	To label.Path
}

// RelabelPointers answers where data asked for by old labels is now.
type RelabelPointers interface {
	// RelabeledTo answers where the committed relabels of the tenant (in
	// the state committed, purging or purged; never one prepared or
	// abandoned) moved the labels p, which name a patient (Study and
	// Series empty), a study (Series empty) or a series. Labels are compared
	// exactly, as every lookup by label is. Each relabel that moved p is a
	// start, newest first, and is followed forward through the relabels
	// committed after it, one after another; the first chain whose end the
	// catalog holds now answers, Correction the last relabel of it. At most
	// MaxRelabelSteps relabels are followed in all. It answers false, and
	// the zero Relabeled, when no relabel moved p, or when no chain ends on
	// anything the catalog holds now (a delete hid the data since): there
	// is then nothing to point to, and the caller answers a bare not found.
	// p's labels that are not valid are Invalid.
	RelabeledTo(ctx context.Context, p label.Path) (Relabeled, bool, error)
}

// ValidateRelabelLookup returns an Invalid error unless p names a patient,
// a study or a series by valid labels: a patient label, then a study
// label only with it, then a series label only with both.
func ValidateRelabelLookup(p label.Path) error {
	if !label.Valid(p.Patient) {
		return invalid("a patient label passes the label rule")
	}
	if p.Study != "" && !label.Valid(p.Study) {
		return invalid("a study label passes the label rule")
	}
	if p.Series != "" && (p.Study == "" || !label.Valid(p.Series)) {
		return invalid("a series label passes the label rule and comes with a study label")
	}
	return nil
}

// relabelDepth returns how many levels p names: 1 for a patient, 2 for a study,
// 3 for a series.
func relabelDepth(p label.Path) int {
	switch {
	case p.Series != "":
		return 3
	case p.Study != "":
		return 2
	}
	return 1
}

// RelabelMoves reports whether a relabel at level ("patient", "study" or
// "series") whose old labels are old moves the labels p, and returns p as it
// leaves them: the label at level replaced with to. A relabel of a patient
// moves every study and series under it; one of a study, the study and
// its series; one of a series, the series alone.
func RelabelMoves(level string, old label.Path, to string, p label.Path) (label.Path, bool) {
	depth := relabelDepth(p)
	switch level {
	case "patient":
		if old.Patient == p.Patient {
			p.Patient = to
			return p, true
		}
	case "study":
		if depth >= 2 && old.Patient == p.Patient && old.Study == p.Study {
			p.Study = to
			return p, true
		}
	case "series":
		if depth == 3 && old == p {
			p.Series = to
			return p, true
		}
	}
	return p, false
}
