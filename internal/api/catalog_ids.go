// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"errors"
	"slices"

	"github.com/amrshadid/nopacs/internal/api/codes"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// A request names a patient, a study or a series by its labels or by its
// stable id (tenant.CatalogIDs), one or the other. byID turns an id into
// the labels it names now, read from the tenant's catalog, so every handler
// goes on by labels as before; the request's field says which it gives,
// and a correction is also handed the id, so it acts only on the row the
// id named (tenant.CorrectionPrepare.TargetID).

// byID returns the labels a request names: path itself when id is empty,
// else the labels the catalog gives the row of that id now, which must be
// of one of levels. An id and labels together are invalid (the two could
// name two rows), field naming the id's field. An id a merge absorbed
// answers not found with the reason MERGED and the surviving id, which
// tells nothing of the data: an id is never a value of it. The caller has
// passed the tenant's grant before it asks, so only a caller who may read
// the tenant is told.
func byID(ctx context.Context, r tenant.CatalogIDReads, field, id string, path label.Path, levels ...string) (label.Path, error) {
	if id == "" {
		return path, nil
	}
	if err := tenant.ValidateIDOrPath(id, path); err != nil {
		return path, fieldOf(field, err)
	}
	level, ok := tenant.CatalogIDLevel(id)
	if !ok {
		return path, fieldOf(field, tenant.ValidateCatalogID("", id))
	}
	if !slices.Contains(levels, level) {
		return path, fieldOf(field, fault.New(fault.Invalid, "the id names a "+level+"; this field names a "+levelWords(levels)))
	}
	ref, err := r.ResolveCatalogID(ctx, id)
	if err != nil {
		return path, mergedError(err)
	}
	return ref.Path, nil
}

// mergedError returns err with the reason MERGED and its facts when a
// merge absorbed the id it answers for, and as it is otherwise.
func mergedError(err error) error {
	var m *tenant.Merged
	if fault.KindOf(err) != fault.NotFound || !errors.As(err, &m) {
		return err
	}
	return codes.WithReason(err, tenant.ReasonMerged, map[string]string{"into_id": m.Into, "correction": m.Correction}, 0)
}

// levelWords names the levels a field takes, for a message.
func levelWords(levels []string) string {
	switch len(levels) {
	case 0:
		return "row"
	case 1:
		return levels[0]
	}
	out := ""
	for i, l := range levels {
		switch {
		case i == 0:
		case i == len(levels)-1:
			out += " or "
		default:
			out += ", "
		}
		out += l
	}
	return out
}

// The levels a field takes.
var (
	anyLevel     = []string{"patient", "study", "series"}
	patientLevel = []string{"patient"}
	studyLevel   = []string{"study"}
	seriesLevel  = []string{"series"}
)

// labelsOf returns labels at the depth they are given: a patient alone, a
// study with its patient, or all three.
func labelsOf(patient, study, series string) label.Path {
	return label.Path{Patient: patient, Study: study, Series: series}
}

// fillLabels sets a request's label fields from its id field, then clears
// the id, so the handler goes on by labels as for a request that gave them:
// the fields are the request's own (the caller clones a request it must not
// change), and study and series are nil for a request that has no such
// field. Nothing changes when the id is empty.
func fillLabels(ctx context.Context, r tenant.CatalogIDReads, field string, id, patient, study, series *string, levels ...string) error {
	if *id == "" {
		return nil
	}
	cur := label.Path{Patient: *patient}
	if study != nil {
		cur.Study = *study
	}
	if series != nil {
		cur.Series = *series
	}
	path, err := byID(ctx, r, field, *id, cur, levels...)
	if err != nil {
		return err
	}
	*patient = path.Patient
	if study != nil {
		*study = path.Study
	}
	if series != nil {
		*series = path.Series
	}
	*id = ""
	return nil
}
