// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// sweptPackages stands in for a tenant's packages: it answers what each
// batch removes, and keeps the time and bound each was asked with.
type sweptPackages struct {
	tenant.Packages
	batches []int
	before  []time.Time
	limits  []int
	err     error
}

// DeletePackagesEndedBefore answers the next batch.
func (s *sweptPackages) DeletePackagesEndedBefore(_ context.Context, before time.Time, limit int) (int, error) {
	s.before, s.limits = append(s.before, before), append(s.limits, limit)
	if s.err != nil {
		return 0, s.err
	}
	n := s.batches[0]
	s.batches = s.batches[1:]
	return n, nil
}

// TestSweepPackagesRemovesWhatEndedADayAgo guards the sweep of ended download
// packages: it asks for the packages that ended before a day ago, in batches
// of the port's bound until a batch is short, counts what went, and reports
// a failure with what was removed before it.
func TestSweepPackagesRemovesWhatEndedADayAgo(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	p := &sweptPackages{batches: []int{tenant.MaxPackageSweep, tenant.MaxPackageSweep, 7}}
	got, err := sweepPackages(context.Background(), p, now)
	if err != nil || got != 2*tenant.MaxPackageSweep+7 {
		t.Fatalf("swept %d, %v; want %d", got, err, 2*tenant.MaxPackageSweep+7)
	}
	for i := range p.before {
		if !p.before[i].Equal(now.Add(-24*time.Hour)) || p.limits[i] != tenant.MaxPackageSweep {
			t.Errorf("batch %d asked for before %v with limit %d", i, p.before[i], p.limits[i])
		}
	}
	failing := &sweptPackages{err: errors.New("the database does not answer")}
	if got, err := sweepPackages(context.Background(), failing, now); err == nil || got != 0 {
		t.Errorf("a failing sweep: %d, %v", got, err)
	}
}
