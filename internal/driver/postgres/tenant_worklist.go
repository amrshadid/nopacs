// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The worklist's scheduled procedure steps (tenant.Worklists) and the
// performed procedure steps (tenant.MPPSRecords) the tenant's DIMSE
// receivers answer, on the tables of migrations/tenant/0001_baseline.sql:
// package sqlkit's one implementation.

// CreateWorklistStep implements tenant.Worklists.
func (t *Tenant) CreateWorklistStep(ctx context.Context, s tenant.WorklistStep, audit master.AuditEntry, guard tenant.Guard) (tenant.WorklistStep, error) {
	return t.sending().CreateWorklistStep(ctx, s, audit, guard)
}

// UpdateWorklistStep implements tenant.Worklists.
func (t *Tenant) UpdateWorklistStep(ctx context.Context, c tenant.WorklistStepChange, audit master.AuditEntry, guard tenant.Guard) (tenant.WorklistStep, error) {
	return t.sending().UpdateWorklistStep(ctx, c, audit, guard)
}

// SetWorklistStepStatus implements tenant.Worklists.
func (t *Tenant) SetWorklistStepStatus(ctx context.Context, c tenant.WorklistStatusChange, audit master.AuditEntry, guard tenant.Guard) (tenant.WorklistStep, error) {
	return t.sending().SetWorklistStepStatus(ctx, c, audit, guard)
}

// WorklistStep implements tenant.Worklists.
func (t *Tenant) WorklistStep(ctx context.Context, id string) (tenant.WorklistStep, error) {
	return t.sending().WorklistStep(ctx, id)
}

// ListWorklistSteps implements tenant.Worklists.
func (t *Tenant) ListWorklistSteps(ctx context.Context, status tenant.WorklistStepStatus, page master.Page) ([]tenant.WorklistStep, string, error) {
	return t.sending().ListWorklistSteps(ctx, status, page)
}

// WorklistCounts implements tenant.Worklists.
func (t *Tenant) WorklistCounts(ctx context.Context) (map[tenant.WorklistStepStatus]int64, error) {
	return t.sending().WorklistCounts(ctx)
}

// WorklistCandidates implements tenant.Worklists.
func (t *Tenant) WorklistCandidates(ctx context.Context, f tenant.WorklistPrefilter, fn func(tenant.WorklistStep) error) error {
	return t.sending().WorklistCandidates(ctx, f, fn)
}

// WorklistStepsByJoin implements tenant.Worklists.
func (t *Tenant) WorklistStepsByJoin(ctx context.Context, key string) ([]tenant.WorklistStep, error) {
	return t.sending().WorklistStepsByJoin(ctx, key)
}

// MarkWorklistArrived implements tenant.Worklists.
func (t *Tenant) MarkWorklistArrived(ctx context.Context, arrivals []tenant.WorklistArrival, now time.Time) error {
	return t.sending().MarkWorklistArrived(ctx, arrivals, now)
}

// RemoveWorklistSteps implements tenant.Worklists.
func (t *Tenant) RemoveWorklistSteps(ctx context.Context, now time.Time, limit int) (int, error) {
	return t.sending().RemoveWorklistSteps(ctx, now, limit)
}

// SettledReceptionsSince implements tenant.Worklists.
func (t *Tenant) SettledReceptionsSince(ctx context.Context, after tenant.SettledCursor, limit int) ([]string, tenant.SettledCursor, error) {
	return t.sending().SettledReceptionsSince(ctx, after, limit)
}

// CreateMPPS implements tenant.MPPSRecords.
func (t *Tenant) CreateMPPS(ctx context.Context, c tenant.MPPSCreate, audit master.AuditEntry) (tenant.MPPSRecord, error) {
	return t.sending().CreateMPPS(ctx, c, audit)
}

// SetMPPS implements tenant.MPPSRecords.
func (t *Tenant) SetMPPS(ctx context.Context, s tenant.MPPSSet, audit master.AuditEntry) (tenant.MPPSRecord, error) {
	return t.sending().SetMPPS(ctx, s, audit)
}

// MPPS implements tenant.MPPSRecords.
func (t *Tenant) MPPS(ctx context.Context, uid string) (tenant.MPPSRecord, error) {
	return t.sending().MPPS(ctx, uid)
}

// CompleteMPPS implements tenant.MPPSRecords.
func (t *Tenant) CompleteMPPS(ctx context.Context, receiver string, now time.Time) (int, error) {
	return t.sending().CompleteMPPS(ctx, receiver, now)
}

// RemoveMPPS implements tenant.MPPSRecords.
func (t *Tenant) RemoveMPPS(ctx context.Context, now time.Time, limit int) (int, error) {
	return t.sending().RemoveMPPS(ctx, now, limit)
}
