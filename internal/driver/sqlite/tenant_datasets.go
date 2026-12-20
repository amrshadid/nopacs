// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"

	"github.com/amrshadid/nopacs/internal/driver/sqlkit"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The tenant's dataset snapshots (tenant.Datasets), on the tables of
// migrations/tenant/0017_datasets.sql: package sqlkit's one implementation,
// each made by the one writer, so it is of one moment.

// datasets returns the dataset snapshots' implementation on t.
func (t *Tenant) datasets() sqlkit.Datasets[int64] {
	return sqlkit.Datasets[int64]{
		Search: t.search(), Sending: t.sending(), Step: t.seams.datasetStep,
		InTexts: func(column, p string) string { return column + " IN (SELECT value FROM json_each(" + p + "))" },
		Texts:   func(v []string) (any, error) { return sqlkit.JSONText(v) },
	}
}

// CreateDataset implements tenant.Datasets.
func (t *Tenant) CreateDataset(ctx context.Context, d tenant.NewDataset, audit master.AuditEntry) (tenant.Dataset, error) {
	return t.datasets().CreateDataset(ctx, d, audit)
}

// Dataset implements tenant.Datasets.
func (t *Tenant) Dataset(ctx context.Context, id string) (tenant.Dataset, error) {
	return t.datasets().Dataset(ctx, id)
}

// ListDatasets implements tenant.Datasets.
func (t *Tenant) ListDatasets(ctx context.Context, page master.Page) ([]tenant.Dataset, string, error) {
	return t.datasets().ListDatasets(ctx, page)
}

// ListDatasetMembers implements tenant.Datasets.
func (t *Tenant) ListDatasetMembers(ctx context.Context, id string, masked bool, page master.Page) ([]tenant.DatasetMemberNow, string, error) {
	return t.datasets().ListDatasetMembers(ctx, id, masked, page)
}

// DatasetWithheld implements tenant.Datasets.
func (t *Tenant) DatasetWithheld(ctx context.Context, id string) (bool, error) {
	return t.datasets().DatasetWithheld(ctx, id)
}

// DeleteDataset implements tenant.Datasets.
func (t *Tenant) DeleteDataset(ctx context.Context, id string, audit master.AuditEntry) error {
	return t.datasets().DeleteDataset(ctx, id, audit)
}
