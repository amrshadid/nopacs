// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// The numbers a naming rule's counters give (tenant.NamingCounters), on the
// counter tables of migrations/tenant/0001_baseline.sql: package sqlkit's
// one implementation, run here in postgres's transactions.

var _ tenant.NamingCounters = (*Tenant)(nil)

// ReserveVisit implements tenant.NamingCounters.
func (t *Tenant) ReserveVisit(ctx context.Context, patientLabel, studyUID string) (int64, error) {
	return t.sending().ReserveVisit(ctx, patientLabel, studyUID)
}

// ReserveRun implements tenant.NamingCounters.
func (t *Tenant) ReserveRun(ctx context.Context, studyUID, base, seriesUID string) (int64, error) {
	return t.sending().ReserveRun(ctx, studyUID, base, seriesUID)
}

// ReservedRun implements tenant.NamingCounters.
func (t *Tenant) ReservedRun(ctx context.Context, seriesUID string) (tenant.SeriesRun, error) {
	return t.sending().ReservedRun(ctx, seriesUID)
}
