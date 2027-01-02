// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The tenant's prepared patients and studies (tenant.Prepared), on the tables
// of migrations/tenant/0026_prepared_studies.sql: package sqlkit's one
// implementation.

// CreatePreparedPatient implements tenant.Prepared.
func (t *Tenant) CreatePreparedPatient(ctx context.Context, p tenant.NewPreparedPatient, audit master.AuditEntry, guard tenant.Guard) (tenant.PreparedPatient, error) {
	return t.sending().CreatePreparedPatient(ctx, p, audit, guard)
}

// CreatePreparedStudy implements tenant.Prepared.
func (t *Tenant) CreatePreparedStudy(ctx context.Context, s tenant.NewPreparedStudy, audit master.AuditEntry, guard tenant.Guard) (tenant.PreparedStudy, error) {
	return t.sending().CreatePreparedStudy(ctx, s, audit, guard)
}

// PreparedPatient implements tenant.Prepared.
func (t *Tenant) PreparedPatient(ctx context.Context, id string) (tenant.PreparedPatient, error) {
	return t.sending().PreparedPatient(ctx, id)
}

// PreparedStudy implements tenant.Prepared.
func (t *Tenant) PreparedStudy(ctx context.Context, id string) (tenant.PreparedStudy, error) {
	return t.sending().PreparedStudy(ctx, id)
}

// PreparedPatientNow implements tenant.Prepared.
func (t *Tenant) PreparedPatientNow(ctx context.Context, id string) (tenant.PreparedPatientNow, error) {
	return t.sending().PreparedPatientNow(ctx, id)
}

// PreparedPatientIdentity implements tenant.Prepared.
func (t *Tenant) PreparedPatientIdentity(ctx context.Context, id string) (string, bool, error) {
	return t.sending().PreparedPatientIdentity(ctx, id)
}

// StudyIDTaken implements tenant.Prepared.
func (t *Tenant) StudyIDTaken(ctx context.Context, id string) (bool, error) {
	return t.sending().StudyIDTaken(ctx, id)
}

// ListPreparedPatients implements tenant.Prepared.
func (t *Tenant) ListPreparedPatients(ctx context.Context, f tenant.PreparedFilter, page master.Page) ([]tenant.PreparedPatient, string, error) {
	return t.sending().ListPreparedPatients(ctx, f, page)
}

// ListPreparedStudies implements tenant.Prepared.
func (t *Tenant) ListPreparedStudies(ctx context.Context, f tenant.PreparedFilter, page master.Page) ([]tenant.PreparedStudy, string, error) {
	return t.sending().ListPreparedStudies(ctx, f, page)
}

// WaitingPreparedStudies implements tenant.Prepared.
func (t *Tenant) WaitingPreparedStudies(ctx context.Context, joinKey string, now time.Time) ([]tenant.PreparedStudy, error) {
	return t.sending().WaitingPreparedStudies(ctx, joinKey, now)
}

// WaitingPreparedPatient implements tenant.Prepared.
func (t *Tenant) WaitingPreparedPatient(ctx context.Context, patientLabel string, now time.Time) (tenant.PreparedPatient, bool, error) {
	return t.sending().WaitingPreparedPatient(ctx, patientLabel, now)
}

// WaitingPreparedStudyOf implements tenant.Prepared.
func (t *Tenant) WaitingPreparedStudyOf(ctx context.Context, patientLabel, studyLabel string, now time.Time) (tenant.PreparedStudy, bool, error) {
	return t.sending().WaitingPreparedStudyOf(ctx, patientLabel, studyLabel, now)
}

// BindPreparedStudy implements tenant.Prepared.
func (t *Tenant) BindPreparedStudy(ctx context.Context, id string, uid tenant.PreparedUID, minted tenant.MintedUID, now time.Time, audit master.AuditEntry, guard tenant.Guard) (tenant.PreparedStudy, error) {
	return t.sending().BindPreparedStudy(ctx, id, uid, minted, now, audit, guard)
}

// GiveStudyLabels implements tenant.Prepared.
func (t *Tenant) GiveStudyLabels(ctx context.Context, s tenant.NewPreparedStudy, remapped bool, minted tenant.MintedUID, audit master.AuditEntry, guard tenant.Guard) error {
	return t.sending().GiveStudyLabels(ctx, s, remapped, minted, audit, guard)
}

// UpdatePreparedPatient implements tenant.Prepared.
func (t *Tenant) UpdatePreparedPatient(ctx context.Context, c tenant.PreparedChange, audit master.AuditEntry, guard tenant.Guard) (tenant.PreparedPatient, error) {
	return t.sending().UpdatePreparedPatient(ctx, c, audit, guard)
}

// UpdatePreparedStudy implements tenant.Prepared.
func (t *Tenant) UpdatePreparedStudy(ctx context.Context, c tenant.PreparedChange, audit master.AuditEntry, guard tenant.Guard) (tenant.PreparedStudy, error) {
	return t.sending().UpdatePreparedStudy(ctx, c, audit, guard)
}

// RemovePreparedPatient implements tenant.Prepared.
func (t *Tenant) RemovePreparedPatient(ctx context.Context, id string, audit master.AuditEntry, guard tenant.Guard) (tenant.PreparedPatient, error) {
	return t.sending().RemovePreparedPatient(ctx, id, audit, guard)
}

// RemovePreparedStudy implements tenant.Prepared.
func (t *Tenant) RemovePreparedStudy(ctx context.Context, id string, audit master.AuditEntry, guard tenant.Guard) (tenant.PreparedStudy, error) {
	return t.sending().RemovePreparedStudy(ctx, id, audit, guard)
}

// OldestWaitingPreparedStudy implements tenant.Prepared.
func (t *Tenant) OldestWaitingPreparedStudy(ctx context.Context) (time.Time, bool, error) {
	return t.sending().OldestWaitingPreparedStudy(ctx)
}

// EndPreparedStudies implements tenant.Prepared.
func (t *Tenant) EndPreparedStudies(ctx context.Context, archived []tenant.ArchivedElsewhere, now time.Time, audit tenant.PreparedAudit) (int, error) {
	return t.sending().EndPreparedStudies(ctx, archived, now, audit)
}

// ReconcilePrepared implements tenant.Prepared.
func (t *Tenant) ReconcilePrepared(ctx context.Context, now time.Time, limit int, audit tenant.PreparedAudit) (int, error) {
	return t.sending().ReconcilePrepared(ctx, now, limit, audit)
}

// RemoveExpiredPrepared implements tenant.Prepared.
func (t *Tenant) RemoveExpiredPrepared(ctx context.Context, now time.Time, limit int, audit tenant.PreparedAudit) (int, error) {
	return t.sending().RemoveExpiredPrepared(ctx, now, limit, audit)
}

// RemovePurgedPrepared implements tenant.Prepared.
func (t *Tenant) RemovePurgedPrepared(ctx context.Context, after string, now time.Time, limit int, audit tenant.PreparedAudit) (int, string, error) {
	return t.sending().RemovePurgedPrepared(ctx, after, now, limit, audit)
}
