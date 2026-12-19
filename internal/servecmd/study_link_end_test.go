// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// sweptLinks stands in for a tenant's study links: it answers what each batch
// removes, and keeps the time and bound each was asked with.
type sweptLinks struct {
	tenant.StudyLinks
	batches []int
	before  []time.Time
	limits  []int
	err     error
}

// DeleteStudyLinksEndedBefore answers the next batch.
func (s *sweptLinks) DeleteStudyLinksEndedBefore(_ context.Context, before time.Time, limit int) (int, error) {
	s.before, s.limits = append(s.before, before), append(s.limits, limit)
	if s.err != nil {
		return 0, s.err
	}
	n := s.batches[0]
	s.batches = s.batches[1:]
	return n, nil
}

// TestSweepStudyLinksRemovesWhatEndedADayAgo guards the sweep of ended study
// links: it asks for the links that ended before a day ago, so a refused
// request still finds which link it was for that long, in batches of the
// port's bound until a batch is short, counts what went, and reports a
// failure.
func TestSweepStudyLinksRemovesWhatEndedADayAgo(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	p := &sweptLinks{batches: []int{tenant.MaxStudyLinkSweep, 7}}
	got, err := sweepStudyLinks(context.Background(), p, now)
	if err != nil || got != tenant.MaxStudyLinkSweep+7 {
		t.Fatalf("swept %d, %v; want %d", got, err, tenant.MaxStudyLinkSweep+7)
	}
	for i := range p.before {
		if !p.before[i].Equal(now.Add(-24*time.Hour)) || p.limits[i] != tenant.MaxStudyLinkSweep {
			t.Errorf("batch %d asked for before %v with limit %d", i, p.before[i], p.limits[i])
		}
	}
	if got, err := sweepStudyLinks(context.Background(), &sweptLinks{err: errors.New("the database does not answer")}, now); err == nil || got != 0 {
		t.Errorf("a failing sweep: %d, %v", got, err)
	}
}

// expiringDB stands in for a tenant's database with no package to work on: it
// counts how often the expired study links are told, and answers how many.
type expiringDB struct {
	tenantDB
	told, asked int
	at          time.Time
}

// EndExpiredPackages answers none.
func (*expiringDB) EndExpiredPackages(context.Context, time.Time, int) (int, error) { return 0, nil }

// PackagesPreparing answers none.
func (*expiringDB) PackagesPreparing(context.Context, time.Time, int) ([]string, error) {
	return nil, nil
}

// PackagesWithPreparedBytes answers none.
func (*expiringDB) PackagesWithPreparedBytes(context.Context, time.Time, int) ([]tenant.PreparedCopy, error) {
	return nil, nil
}

// EndExpiredStudyLinks counts, and answers what the test set.
func (d *expiringDB) EndExpiredStudyLinks(_ context.Context, now time.Time, _ int) (int, error) {
	d.asked++
	d.at = now
	return d.told, nil
}

// TestTheServerTellsExpiredStudyLinks guards the pass that tells the study
// links that expired: it runs with the packages' pass at the server's clock,
// counts as work so the next pass follows soon, and writes nothing while the
// tenant is moved.
func TestTheServerTellsExpiredStudyLinks(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	w := &tenantWork{now: func() time.Time { return now }}
	w.transfers.Store(&transferDeps{})
	db, fence := &expiringDB{told: 2}, &refusingFence{}
	p := &tenantPackages{w: w, name: "lab", st: fencedDB{tenantDB: db, fence: fence.check}}
	if more, err := p.once(context.Background()); err != nil || !more || db.asked != 1 || !db.at.Equal(now) {
		t.Errorf("a pass with two expired: more %v, %v; asked %d times at %v", more, err, db.asked, db.at)
	}
	db.told = 0
	if more, err := p.once(context.Background()); err != nil || more {
		t.Errorf("a pass with none: more %v, %v", more, err)
	}
	fence.refuse.Store(true)
	if _, err := p.st.EndExpiredStudyLinks(context.Background(), now, 1); fault.KindOf(err) != fault.Precondition || db.asked != 2 {
		t.Errorf("while the tenant is moved: %v after %d, want the fence's refusal", err, db.asked)
	}
}
