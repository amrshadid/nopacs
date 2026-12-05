// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The retrieves the tenant's DIMSE receivers answer
// (tenant.QueryRetrieveJobs), on the tables of
// migrations/tenant/0001_baseline.sql: package sqlkit's one implementation.

// StartQRJob implements tenant.QueryRetrieveJobs.
func (t *Tenant) StartQRJob(ctx context.Context, s tenant.QRJobStart) (tenant.Job, error) {
	return t.sending().StartQRJob(ctx, s)
}

// RecordQRJob implements tenant.QueryRetrieveJobs.
func (t *Tenant) RecordQRJob(ctx context.Context, p tenant.QRJobProgress) (tenant.Job, error) {
	return t.sending().RecordQRJob(ctx, p)
}

// EndQRJob implements tenant.QueryRetrieveJobs.
func (t *Tenant) EndQRJob(ctx context.Context, e tenant.QRJobEnd, audit master.AuditEntry) (tenant.Job, error) {
	return t.sending().EndQRJob(ctx, e, audit)
}

// FailQRJobs implements tenant.QueryRetrieveJobs.
func (t *Tenant) FailQRJobs(ctx context.Context, receiver, reason string, now time.Time, entry func(tenant.QRJob) master.AuditEntry) (int64, error) {
	return t.sending().FailQRJobs(ctx, receiver, reason, now, entry)
}

// QRJobReceivers implements tenant.QueryRetrieveJobs.
func (t *Tenant) QRJobReceivers(ctx context.Context) ([]string, error) {
	return t.sending().QRJobReceivers(ctx)
}

// QRJob implements tenant.QueryRetrieveJobs.
func (t *Tenant) QRJob(ctx context.Context, id string) (tenant.QRJob, error) {
	return t.sending().QRJob(ctx, id)
}
