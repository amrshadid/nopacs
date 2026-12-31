// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The tenant's nodes and retrieve jobs (tenant.Nodes, tenant.Retrieves), on
// the tables of migrations/tenant/0001_baseline.sql: package sqlkit's one
// implementation, run here in SQLite's transactions.

// AddNode implements tenant.Nodes.
func (t *Tenant) AddNode(ctx context.Context, n tenant.Node, now time.Time, audit master.AuditEntry, guard tenant.Guard) (tenant.Node, error) {
	return t.sending().AddNode(ctx, n, now, audit, guard)
}

// Node implements tenant.Nodes.
func (t *Tenant) Node(ctx context.Context, name string) (tenant.Node, error) {
	return t.sending().Node(ctx, name)
}

// NodeCredential implements tenant.Nodes.
func (t *Tenant) NodeCredential(ctx context.Context, name string) ([]byte, error) {
	return t.sending().NodeCredential(ctx, name)
}

// ListNodes implements tenant.Nodes.
func (t *Tenant) ListNodes(ctx context.Context, page master.Page) ([]tenant.Node, string, error) {
	return t.sending().ListNodes(ctx, page)
}

// SetNode implements tenant.Nodes.
func (t *Tenant) SetNode(ctx context.Context, n tenant.Node, fields []tenant.NodeField, now time.Time, audit master.AuditEntry, guard tenant.Guard) (tenant.Node, error) {
	return t.sending().SetNode(ctx, n, fields, now, audit, guard)
}

// RemoveNode implements tenant.Nodes.
func (t *Tenant) RemoveNode(ctx context.Context, name string, audit master.AuditEntry, guard tenant.Guard) (tenant.Node, error) {
	return t.sending().RemoveNode(ctx, name, audit, guard)
}

// QueueRetrieve implements tenant.Retrieves.
func (t *Tenant) QueueRetrieve(ctx context.Context, q tenant.RetrieveQueue, audit master.AuditEntry, guard tenant.Guard) (tenant.Job, error) {
	return t.sending().QueueRetrieve(ctx, q, audit, guard)
}

// RetrieveJob implements tenant.Retrieves.
func (t *Tenant) RetrieveJob(ctx context.Context, id string) (tenant.RetrieveJob, error) {
	return t.sending().RetrieveJob(ctx, id)
}

// RetrieveJobsNotEnded implements tenant.Retrieves.
func (t *Tenant) RetrieveJobsNotEnded(ctx context.Context) ([]string, error) {
	return t.sending().RetrieveJobsNotEnded(ctx)
}

// RetrieveSelection implements tenant.Retrieves.
func (t *Tenant) RetrieveSelection(ctx context.Context, id string) ([]byte, error) {
	return t.sending().RetrieveSelection(ctx, id)
}

// RetrieveStudies implements tenant.Retrieves.
func (t *Tenant) RetrieveStudies(ctx context.Context, id string, after, limit int) ([]tenant.RetrieveStudy, error) {
	return t.sending().RetrieveStudies(ctx, id, after, limit)
}

// ListRetrieveStudies implements tenant.Retrieves.
func (t *Tenant) ListRetrieveStudies(ctx context.Context, id string, page master.Page) ([]tenant.RetrieveStudy, string, error) {
	return t.sending().ListRetrieveStudies(ctx, id, page)
}

// StartRetrieveStudy implements tenant.Retrieves.
func (t *Tenant) StartRetrieveStudy(ctx context.Context, id string, unit int, archivedUID string, now time.Time) error {
	return t.sending().StartRetrieveStudy(ctx, id, unit, archivedUID, now)
}

// RetrieveHold implements tenant.Retrieves.
func (t *Tenant) RetrieveHold(ctx context.Context, id string, now time.Time) (tenant.RetrieveHold, error) {
	return t.sending().RetrieveHold(ctx, id, now)
}

// RetrieveJobsHeld implements tenant.Retrieves.
func (t *Tenant) RetrieveJobsHeld(ctx context.Context, now time.Time) (int64, error) {
	return t.sending().RetrieveJobsHeld(ctx, now)
}

// DeferRetrieveStudy implements tenant.Retrieves.
func (t *Tenant) DeferRetrieveStudy(ctx context.Context, id string, unit int, retryAfter, now time.Time) error {
	return t.sending().DeferRetrieveStudy(ctx, id, unit, retryAfter, now)
}

// RecordRetrieveAnswer implements tenant.Retrieves.
func (t *Tenant) RecordRetrieveAnswer(ctx context.Context, a tenant.RetrieveAnswer) error {
	return t.sending().RecordRetrieveAnswer(ctx, a)
}

// FinishRetrieveStudy implements tenant.Retrieves.
func (t *Tenant) FinishRetrieveStudy(ctx context.Context, a tenant.RetrieveArrival) error {
	return t.sending().FinishRetrieveStudy(ctx, a)
}

// EndRetrieve implements tenant.Retrieves. The sealed selection it deletes
// leaves the write-ahead log with the change (forgetLog).
func (t *Tenant) EndRetrieve(ctx context.Context, id string, state tenant.JobState, reason string, now time.Time) (tenant.Job, error) {
	j, err := t.sending().EndRetrieve(ctx, id, state, reason, now)
	if err == nil {
		t.forgetLog(ctx)
	}
	return j, err
}
