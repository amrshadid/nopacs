// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/driver/sqlkit"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The catalog's reads (tenant.CatalogReads): the statements and every
// decision of the reads are sqlkit's, shared with every SQL driver; this
// file gives them SQLite's parameters, times and lists of ids, and runs
// them on the read pool.

// catalogSQL writes the catalog's reads with SQLite's parameters and
// times; a list of ids is one JSON array (json_each), each id a lookup of
// a primary key.
var catalogSQL = sqlkit.CatalogSQL{
	Param: func(int) string { return "?" },
	Time:  func(t time.Time) any { return micros(t) },
	InIDs: func(column, p string) string { return column + " IN (SELECT value FROM json_each(" + p + "))" },
	IDs:   func(ids []int64) (any, error) { return sqlkit.JSONText(ids) },
}

// catalogRunner runs the catalog's statements on a tenant's read pool.
type catalogRunner struct{ t *Tenant }

// Rows implements sqlkit.CatalogRunner.
func (r catalogRunner) Rows(ctx context.Context, message string, q sqlkit.CatalogRead, scan func(sqlkit.Row) error) error {
	_, err := readRows(ctx, r.t, message, q.SQL, q.Args, func(row interface{ Scan(...any) error }) (struct{}, error) { return struct{}{}, scan(row) })
	return err
}

// One implements sqlkit.CatalogRunner.
func (r catalogRunner) One(ctx context.Context, what, message string, q sqlkit.CatalogRead, scan func(sqlkit.Row) error) error {
	_, err := readOne(ctx, r.t, what, message, q.SQL, q.Args, func(row interface{ Scan(...any) error }) (struct{}, error) { return struct{}{}, scan(row) })
	return err
}

// Totals implements sqlkit.CatalogRunner.
func (r catalogRunner) Totals(ctx context.Context) (tenant.CatalogCounts, error) {
	return r.t.CatalogTotals(ctx)
}

// Binding implements sqlkit.CatalogRunner.
func (r catalogRunner) Binding(parts ...string) string { return r.t.binding(parts...) }

// catalog returns the catalog's reads on this tenant: a time column holds
// microseconds since 1970.
func (t *Tenant) catalog() sqlkit.CatalogReader[int64] {
	return sqlkit.CatalogReader[int64]{SQL: catalogSQL, Run: catalogRunner{t}, Time: fromMicros}
}

// CatalogPatient implements tenant.PatientReads.
func (t *Tenant) CatalogPatient(ctx context.Context, patientLabel string) (tenant.CatalogPatient, error) {
	return t.catalog().CatalogPatient(ctx, patientLabel)
}

// ListPatients implements tenant.PatientReads.
func (t *Tenant) ListPatients(ctx context.Context, f tenant.PatientFilter, page master.Page) (tenant.CatalogPage[tenant.CatalogPatient], error) {
	return t.catalog().ListPatients(ctx, f, page)
}

// CatalogStudy implements tenant.StudyReads.
func (t *Tenant) CatalogStudy(ctx context.Context, patientLabel, studyLabel string) (tenant.CatalogStudy, error) {
	return t.catalog().CatalogStudy(ctx, patientLabel, studyLabel)
}

// ListStudies implements tenant.StudyReads.
func (t *Tenant) ListStudies(ctx context.Context, f tenant.StudyFilter, page master.Page) (tenant.CatalogPage[tenant.CatalogStudy], error) {
	return t.catalog().ListStudies(ctx, f, page)
}

// CatalogSeries implements tenant.SeriesReads.
func (t *Tenant) CatalogSeries(ctx context.Context, p label.Path) (tenant.CatalogSeries, error) {
	return t.catalog().CatalogSeries(ctx, p)
}

// ListSeries implements tenant.SeriesReads.
func (t *Tenant) ListSeries(ctx context.Context, f tenant.SeriesFilter, page master.Page) (tenant.CatalogPage[tenant.CatalogSeries], error) {
	return t.catalog().ListSeries(ctx, f, page)
}

// ListHeldInstances implements tenant.InstanceReads.
func (t *Tenant) ListHeldInstances(ctx context.Context, p label.Path, page master.Page) ([]tenant.SeriesInstance, string, error) {
	return t.catalog().ListHeldInstances(ctx, p, page)
}

// LargestInstance implements tenant.InstanceSizes.
func (t *Tenant) LargestInstance(ctx context.Context) (int64, error) {
	return t.catalog().LargestInstance(ctx)
}

// StorageSeriesCount implements tenant.StorageSeriesReads.
func (t *Tenant) StorageSeriesCount(ctx context.Context, storage string) (int64, error) {
	return t.catalog().StorageSeriesCount(ctx, storage)
}

// HeldInstance implements tenant.InstanceReads.
func (t *Tenant) HeldInstance(ctx context.Context, p label.Path, uid string) (tenant.SeriesInstance, error) {
	return t.catalog().HeldInstance(ctx, p, uid)
}

// ResolveCatalogID implements tenant.CatalogIDReads.
func (t *Tenant) ResolveCatalogID(ctx context.Context, id string) (tenant.CatalogRef, error) {
	return t.catalog().ResolveCatalogID(ctx, id)
}

// ListHiddenStudies implements tenant.HiddenReads.
func (t *Tenant) ListHiddenStudies(ctx context.Context, patientLabel string) ([]tenant.CatalogStudy, error) {
	return t.sending().ListHiddenStudies(ctx, patientLabel)
}

// ListHiddenSeries implements tenant.HiddenReads.
func (t *Tenant) ListHiddenSeries(ctx context.Context, patientLabel, studyLabel string) ([]tenant.CatalogSeries, error) {
	return t.sending().ListHiddenSeries(ctx, patientLabel, studyLabel)
}

// CatalogPatientsByID implements tenant.PatientReads.
func (t *Tenant) CatalogPatientsByID(ctx context.Context, ids []string) ([]tenant.CatalogPatient, error) {
	return t.catalog().CatalogPatientsByID(ctx, ids)
}

// PatientsWithoutOriginals implements tenant.PatientReads.
func (t *Tenant) PatientsWithoutOriginals(ctx context.Context, ids []string) (map[string]bool, error) {
	return t.catalog().PatientsWithoutOriginals(ctx, ids)
}

// CatalogStudiesByID implements tenant.StudyReads.
func (t *Tenant) CatalogStudiesByID(ctx context.Context, ids []string) ([]tenant.CatalogStudy, error) {
	return t.catalog().CatalogStudiesByID(ctx, ids)
}

// CatalogStudyDescriptions implements tenant.StudyReads.
func (t *Tenant) CatalogStudyDescriptions(ctx context.Context, ids []string) (map[string]tenant.StudyDescription, error) {
	return t.catalog().CatalogStudyDescriptions(ctx, ids)
}

// CatalogSeriesAttributes implements tenant.SeriesReads.
func (t *Tenant) CatalogSeriesAttributes(ctx context.Context, ids []string) (map[string]tenant.SeriesAttributes, error) {
	return t.catalog().CatalogSeriesAttributes(ctx, ids)
}
