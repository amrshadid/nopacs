// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"context"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/master"
)

// The ports the catalog is read through, by level.

// PatientReads reads the catalog's patients.
type PatientReads interface {
	// CatalogPatient returns the patient with this label, compared
	// exactly, or NotFound: a label asked for in another case is not
	// found.
	CatalogPatient(ctx context.Context, patientLabel string) (CatalogPatient, error)
	// ListPatients returns a page of the patients the filter keeps, in its
	// order.
	ListPatients(ctx context.Context, filter PatientFilter, page master.Page) (CatalogPage[CatalogPatient], error)
	// CatalogPatientsByID returns the patients of these stable ids, in no
	// stated order, at most MaxCatalogBatch ids, each a patient's. An id no
	// row holds is left out: deleted, or absorbed by a merge (which
	// ResolveCatalogID answers NotFound too).
	CatalogPatientsByID(ctx context.Context, ids []string) ([]CatalogPatient, error)
	// PatientsWithoutOriginals returns, of these patients' ids, those that
	// exist and have no study holding a series archived as received, at most
	// MaxCatalogBatch ids.
	PatientsWithoutOriginals(ctx context.Context, ids []string) (map[string]bool, error)
}

// StudyReads reads the catalog's studies.
type StudyReads interface {
	// CatalogStudy returns the study with these labels, or NotFound.
	CatalogStudy(ctx context.Context, patientLabel, studyLabel string) (CatalogStudy, error)
	// ListStudies returns a page of the studies the filter keeps, in its
	// order. A patient the filter names that the tenant does not have is
	// NotFound.
	ListStudies(ctx context.Context, filter StudyFilter, page master.Page) (CatalogPage[CatalogStudy], error)
	// CatalogStudiesByID returns the studies of these stable ids, as
	// CatalogStudy answers each, in no stated order, at most
	// MaxCatalogBatch ids. An id no row holds is left out.
	CatalogStudiesByID(ctx context.Context, ids []string) ([]CatalogStudy, error)
	// CatalogStudyDescriptions returns the description of each study of
	// these ids that the catalog holds, by id, at most MaxCatalogBatch ids.
	CatalogStudyDescriptions(ctx context.Context, ids []string) (map[string]StudyDescription, error)
}

// SeriesReads reads the catalog's series.
type SeriesReads interface {
	// CatalogSeries returns the series with these labels, or NotFound.
	CatalogSeries(ctx context.Context, path label.Path) (CatalogSeries, error)
	// ListSeries returns a page of the series the filter keeps, in its
	// order. A patient or study the filter names that the tenant does
	// not have is NotFound.
	ListSeries(ctx context.Context, filter SeriesFilter, page master.Page) (CatalogPage[CatalogSeries], error)
	// CatalogSeriesAttributes returns the attributes of each series of
	// these ids that has a search row, by id, at most MaxCatalogBatch ids.
	CatalogSeriesAttributes(ctx context.Context, ids []string) (map[string]SeriesAttributes, error)
}

// InstanceReads reads the instances a series holds, by the series' labels.
type InstanceReads interface {
	// ListHeldInstances returns a page of the instances held in the series
	// with these labels, in order of SOP Instance UID, whichever reception
	// confirmed each; a claim not confirmed is never listed. A series the
	// tenant does not have is NotFound. The cursor is bound to the series'
	// labels and the tenant. Each instance carries the profile version
	// that de-identified it (SeriesInstance.Profile).
	ListHeldInstances(ctx context.Context, path label.Path, page master.Page) ([]SeriesInstance, string, error)
	// HeldInstance returns the instance held under the SOP Instance UID in
	// the series with these labels, or NotFound: a UID the tenant holds in
	// another series, or only claims, is not found.
	HeldInstance(ctx context.Context, path label.Path, sopInstanceUID string) (SeriesInstance, error)
}

// InstanceSizes reads the bounds of what the catalog's instances take on a
// storage.
type InstanceSizes interface {
	// LargestInstance returns the most bytes one instance the catalog
	// holds takes on its storage (its file's size, or the end of its
	// range in the object that holds it, whichever is larger), 0 for a
	// catalog that holds none. It reads every instance row: a caller reads
	// it seldom (a repair's check of its lease), never per request.
	LargestInstance(ctx context.Context) (int64, error)
}

// MaxHiddenRows bounds the studies or series one read of the rows a delete
// hides answers: a whole patient's delete hides every study of the patient,
// and a read answers the first this many by label, never an unbounded list.
const MaxHiddenRows = 10_000

// HiddenReads reads the catalog's rows a delete committed and not yet
// purged hides: no list of the catalog shows them, but a reader that sent a
// study on (a webhook, a FHIR server) learns from them which studies the
// delete took, with their stable ids, and whether they were archived as
// received. Labels compare folded (label.Fold); a patient or study no such
// delete hides answers an empty list, never NotFound.
type HiddenReads interface {
	// ListHiddenStudies lists the studies of the patient a delete not yet
	// purged hides (ID, PatientID, PatientLabel, Label, StudyUID,
	// StudyDate, AsReceived, Created), in order of label, at most
	// MaxHiddenRows.
	ListHiddenStudies(ctx context.Context, patientLabel string) ([]CatalogStudy, error)
	// ListHiddenSeries lists the series of the study such a delete hides
	// (ID, StudyID, PatientID, the labels, SeriesUID, AsReceived), in order
	// of label, at most MaxHiddenRows.
	ListHiddenSeries(ctx context.Context, patientLabel, studyLabel string) ([]CatalogSeries, error)
}

// CatalogReads is every read of the catalog, which PipelineParts embeds.
type CatalogReads interface {
	PatientReads
	StudyReads
	SeriesReads
	InstanceReads
	InstanceSizes
	CatalogIDReads
	HiddenReads
}
