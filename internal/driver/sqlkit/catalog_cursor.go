// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"strconv"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The catalog lists' cursors: the key of the last row a page answered,
// bound to the list, its filter, its order and the tenant (Binding). A
// cursor carries a checksum, not a secret, so anyone who knows what it is
// bound to can write one; its key is therefore checked against the filter
// before it reaches a statement (patientKeyFits, studyKeyFits,
// seriesKeyFits), and one that does not fit is refused as any other bad
// page token is.

// CatalogKey is the key of one catalog row, read with it, from which the
// cursor after it is made.
type CatalogKey struct {
	// ID is the row's id in its table.
	ID int64
	// Created is when the row was first archived; Updated, when it last
	// changed (the key of a list of the studies changed since a time).
	Created, Updated time.Time
	// PatientFolded, StudyFolded and Folded are the folded labels of its
	// patient, its study and its own, down to its level.
	PatientFolded, StudyFolded, Folded string
	// StudyDate is a study's study date; DescriptionFolded a series'
	// folded series description.
	StudyDate, DescriptionFolded string
}

// The levels of the catalog a list answers, which say how many folded
// labels its key holds.
const (
	levelPatients = 1
	levelStudies  = 2
	levelSeries   = 3
)

// patientFilterParts returns what a patient list's cursor is bound to: its
// order and every field of its filter.
func patientFilterParts(f tenant.PatientFilter) []string {
	return []string{ListCatalogPatients, f.Order.String(), f.LabelPrefix, MicrosText(f.Range.Start), MicrosText(f.Range.End)}
}

// studyFilterParts returns what a study list's cursor is bound to.
func studyFilterParts(f tenant.StudyFilter) []string {
	return []string{ListCatalogStudies, f.Order.String(), f.PatientLabel, f.LabelPrefix, f.StudyDateStart, f.StudyDateEnd,
		f.Modality, f.Receiver, MicrosText(f.Range.Start), MicrosText(f.Range.End), strconv.Itoa(int(f.Originals)),
		MicrosText(f.ChangedSince)}
}

// orderChanged is the order of a study list with ChangedSince: by update
// time, latest first, then by id. It is not one a caller asks for, so it
// lives here and not in the tenant package; studyOrder says when a list has it.
const orderChanged tenant.CatalogOrder = -1

// studyOrder returns the order a study list is read and its cursor keyed in.
func studyOrder(f tenant.StudyFilter) tenant.CatalogOrder {
	if !f.ChangedSince.IsZero() {
		return orderChanged
	}
	return f.Order
}

// seriesFilterParts returns what a series list's cursor is bound to.
func seriesFilterParts(f tenant.SeriesFilter) []string {
	return []string{ListCatalogSeries, f.Order.String(), f.PatientLabel, f.StudyLabel, f.LabelPrefix, f.Modality,
		f.DescriptionPrefix, f.Receiver, MicrosText(f.Range.Start), MicrosText(f.Range.End), strconv.Itoa(int(f.Originals)),
		strconv.FormatBool(f.WithoutDefacing)}
}

// keyFields returns the fields of a cursor after k in a list of level and
// order: the order's key, then the id where the key is not unique.
func keyFields(order tenant.CatalogOrder, level int, k CatalogKey) []string {
	id := strconv.FormatInt(k.ID, 10)
	switch order {
	case tenant.OrderLabel:
		switch level {
		case levelPatients:
			return []string{k.Folded}
		case levelStudies:
			return []string{k.PatientFolded, k.Folded}
		}
		return []string{k.PatientFolded, k.StudyFolded, k.Folded}
	case tenant.OrderStudyDate:
		return []string{k.StudyDate, id}
	case tenant.OrderVisit:
		return []string{k.StudyDate, strconv.FormatInt(k.Created.UnixMicro(), 10), id}
	case tenant.OrderSeriesDescription:
		return []string{k.DescriptionFolded, id}
	case orderChanged:
		return []string{strconv.FormatInt(k.Updated.UnixMicro(), 10), id}
	}
	return []string{strconv.FormatInt(k.Created.UnixMicro(), 10), id}
}

// catalogCursor returns the cursor after the row of key k of a catalog
// list of level, bound to binding.
func catalogCursor(list, binding string, order tenant.CatalogOrder, level int, k CatalogKey) string {
	return EncodeCursor(list, binding, keyFields(order, level, k)...)
}

// catalogAfter checks page and decodes its cursor, made by catalogCursor
// for the same list, binding, order and level, or returns nil for the
// first page. A cursor whose key fits returns false is refused as a bad
// page token.
func catalogAfter(page master.Page, list, binding string, order tenant.CatalogOrder, level int, fits func(CatalogKey) bool) (*CatalogKey, error) {
	if err := page.Validate(); err != nil {
		return nil, err
	}
	if page.Cursor == "" {
		return nil, nil
	}
	n := len(keyFields(order, level, CatalogKey{}))
	f, err := DecodeCursor(page.Cursor, list, binding, n)
	if err != nil {
		return nil, err
	}
	var k CatalogKey
	switch order {
	case tenant.OrderLabel:
		switch level {
		case levelPatients:
			k.Folded = f[0]
		case levelStudies:
			k.PatientFolded, k.Folded = f[0], f[1]
		default:
			k.PatientFolded, k.StudyFolded, k.Folded = f[0], f[1], f[2]
		}
	case tenant.OrderStudyDate:
		k.StudyDate = f[0]
	case tenant.OrderVisit:
		at, err := DecodeCursorInt(f[1])
		if err != nil {
			return nil, err
		}
		k.StudyDate, k.Created = f[0], time.UnixMicro(at).UTC()
		if k.ID, err = DecodeCursorInt(f[2]); err != nil {
			return nil, err
		}
	case tenant.OrderSeriesDescription:
		k.DescriptionFolded = f[0]
	case orderChanged:
		at, err := DecodeCursorInt(f[0])
		if err != nil {
			return nil, err
		}
		k.Updated = time.UnixMicro(at).UTC()
	default:
		at, err := DecodeCursorInt(f[0])
		if err != nil {
			return nil, err
		}
		k.Created = time.UnixMicro(at).UTC()
	}
	if order != tenant.OrderLabel && order != tenant.OrderVisit {
		if k.ID, err = DecodeCursorInt(f[1]); err != nil {
			return nil, err
		}
	}
	if !fits(k) {
		return nil, errBadCursor()
	}
	return &k, nil
}

// The checks of a decoded key against its list's filter. A cursor a list
// made holds the key of a row it answered, which the filter kept, so it
// always fits; one that does not was written by someone else. Its key
// would otherwise reach the statement: a condition after it could keep
// rows outside the filter where the statement leaves a bound to the
// cursor (newest, prefix), and a text that is not UTF-8 or holds a NUL
// makes Postgres fail the statement, an error of the server rather than
// the caller's.

// foldedLabel reports whether s is a label as the catalog keeps it folded.
func foldedLabel(s string) bool { return label.Valid(s) && label.Fold(s) == s }

// foldedWithPrefix reports whether s is a folded label that starts with
// the folded form of prefix.
func foldedWithPrefix(s, prefix string) bool {
	return foldedLabel(s) && strings.HasPrefix(s, label.Fold(prefix))
}

// timeFits reports whether a newest-first key fits the time range: a
// positive id and a time inside the range, compared to the microsecond as
// the database holds it.
func timeFits(k CatalogKey, r tenant.TimeRange) bool {
	at := k.Created.UnixMicro()
	if k.ID <= 0 || at < catalogTimeStart.UnixMicro() || at >= catalogTimeEnd.UnixMicro() {
		return false
	}
	if !r.Start.IsZero() && at < r.Start.UnixMicro() {
		return false
	}
	return r.End.IsZero() || at < r.End.UnixMicro()
}

// patientKeyFits reports whether k is the key of a patient f keeps.
func patientKeyFits(f tenant.PatientFilter, k CatalogKey) bool {
	if f.Order == tenant.OrderLabel {
		return foldedWithPrefix(k.Folded, f.LabelPrefix)
	}
	return timeFits(k, f.Range)
}

// studyKeyFits reports whether k is the key of a study f keeps.
func studyKeyFits(f tenant.StudyFilter, k CatalogKey) bool {
	if studyOrder(f) == orderChanged {
		return timeFits(CatalogKey{ID: k.ID, Created: k.Updated}, tenant.TimeRange{Start: f.ChangedSince})
	}
	switch f.Order {
	case tenant.OrderLabel:
		if f.PatientLabel != "" {
			return k.PatientFolded == label.Fold(f.PatientLabel) && foldedWithPrefix(k.Folded, f.LabelPrefix)
		}
		return foldedLabel(k.PatientFolded) && foldedLabel(k.Folded)
	case tenant.OrderStudyDate:
		return k.ID > 0 && tenant.ValidStudyDate(k.StudyDate) && k.StudyDate >= f.StudyDateStart &&
			(f.StudyDateEnd == "" || k.StudyDate <= f.StudyDateEnd)
	case tenant.OrderVisit:
		return (k.StudyDate == "" || tenant.ValidStudyDate(k.StudyDate)) && timeFits(k, tenant.TimeRange{})
	}
	return timeFits(k, f.Range)
}

// seriesKeyFits reports whether k is the key of a series f keeps.
func seriesKeyFits(f tenant.SeriesFilter, k CatalogKey) bool {
	switch f.Order {
	case tenant.OrderLabel:
		switch {
		case f.StudyLabel != "":
			return k.PatientFolded == label.Fold(f.PatientLabel) && k.StudyFolded == label.Fold(f.StudyLabel) &&
				foldedWithPrefix(k.Folded, f.LabelPrefix)
		case f.PatientLabel != "":
			return k.PatientFolded == label.Fold(f.PatientLabel) && foldedLabel(k.StudyFolded) && foldedLabel(k.Folded)
		}
		return foldedLabel(k.PatientFolded) && foldedLabel(k.StudyFolded) && foldedLabel(k.Folded)
	case tenant.OrderSeriesDescription:
		return k.ID > 0 && tenant.IsFoldedDescription(k.DescriptionFolded) &&
			strings.HasPrefix(k.DescriptionFolded, tenant.FoldDescriptionPrefix(f.DescriptionPrefix))
	}
	return timeFits(k, f.Range)
}

// heldAfter checks page and decodes the cursor of a series' held instances,
// made for the same binding: the SOP Instance UID of the last instance
// answered, which must be a UID; or "" for the first page.
func heldAfter(page master.Page, binding string) (string, error) {
	if err := page.Validate(); err != nil {
		return "", err
	}
	if page.Cursor == "" {
		return "", nil
	}
	f, err := DecodeCursor(page.Cursor, ListHeldInstances, binding, 1)
	if err != nil {
		return "", err
	}
	if tenant.ValidateInstanceUID(f[0]) != nil {
		return "", errBadCursor()
	}
	return f[0], nil
}
