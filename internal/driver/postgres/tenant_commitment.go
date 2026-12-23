// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The storage commitment requests the tenant's DIMSE receivers answer
// (tenant.Commitments), on the tables of migrations/tenant/0001_baseline.sql:
// package sqlkit's one implementation.

// StartCommitment implements tenant.Commitments.
func (t *Tenant) StartCommitment(ctx context.Context, s tenant.CommitmentStart, audit master.AuditEntry) (tenant.CommitmentRecord, error) {
	return t.sending().StartCommitment(ctx, s, audit)
}

// DecideCommitments implements tenant.Commitments.
func (t *Tenant) DecideCommitments(ctx context.Context, receiver, id string, force, onlyDue bool, now time.Time) ([]tenant.CommitmentRecord, error) {
	return t.sending().DecideCommitments(ctx, receiver, id, force, onlyDue, now)
}

// CommitmentReady implements tenant.Commitments.
func (t *Tenant) CommitmentReady(ctx context.Context, id string, protected bool, now time.Time) (bool, error) {
	return t.sending().CommitmentReady(ctx, id, protected, now)
}

// CommitmentMark implements tenant.Commitments.
func (t *Tenant) CommitmentMark(ctx context.Context) (string, error) {
	return t.sending().CommitmentMark(ctx)
}

// SweepCommitments implements tenant.Commitments.
func (t *Tenant) SweepCommitments(ctx context.Context, now time.Time) (int64, error) {
	return t.sending().SweepCommitments(ctx, now)
}

// DueCommitmentReports implements tenant.Commitments.
func (t *Tenant) DueCommitmentReports(ctx context.Context, receiver string, now time.Time, limit int) ([]tenant.CommitmentRecord, error) {
	return t.sending().DueCommitmentReports(ctx, receiver, now, limit)
}

// CommittedInstances implements tenant.Commitments.
func (t *Tenant) CommittedInstances(ctx context.Context, id string) ([]tenant.CommittedInstance, error) {
	return t.sending().CommittedInstances(ctx, id)
}

// FailCommitmentInstances implements tenant.Commitments.
func (t *Tenant) FailCommitmentInstances(ctx context.Context, id string, seqs []int, reason uint16) error {
	return t.sending().FailCommitmentInstances(ctx, id, seqs, reason)
}

// CommitmentReportFailed implements tenant.Commitments.
func (t *Tenant) CommitmentReportFailed(ctx context.Context, id string, next time.Time, lastError string) error {
	return t.sending().CommitmentReportFailed(ctx, id, next, lastError)
}

// EndCommitment implements tenant.Commitments.
func (t *Tenant) EndCommitment(ctx context.Context, e tenant.CommitmentEnd, audit master.AuditEntry) (tenant.CommitmentRecord, error) {
	return t.sending().EndCommitment(ctx, e, audit)
}

// Commitment implements tenant.Commitments.
func (t *Tenant) Commitment(ctx context.Context, id string) (tenant.CommitmentRecord, error) {
	return t.sending().Commitment(ctx, id)
}

// SeriesSOPClasses implements tenant.SeriesClasses.
func (t *Tenant) SeriesSOPClasses(ctx context.Context, series label.Path) (map[string]string, error) {
	return t.sending().SeriesSOPClasses(ctx, series)
}
