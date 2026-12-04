// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The tenant's batch sends and send job pauses (tenant.SendBatches), on
// the tables of migrations/tenant/0001_baseline.sql: package sqlkit's one
// implementation, run here in Postgres's transactions.

var _ tenant.SendBatches = (*Tenant)(nil)

// CreateSendJobs implements tenant.SendBatches.
func (t *Tenant) CreateSendJobs(ctx context.Context, jobs []tenant.NewJob, audit master.AuditEntry, guard tenant.Guard) ([]tenant.Job, error) {
	return t.sending().CreateSendJobs(ctx, jobs, audit, guard)
}

// PauseSendJob implements tenant.SendBatches.
func (t *Tenant) PauseSendJob(ctx context.Context, id string, paused bool, now time.Time, audit master.AuditEntry, guard tenant.Guard) (tenant.Job, error) {
	return t.sending().PauseSendJob(ctx, id, paused, now, audit, guard)
}
