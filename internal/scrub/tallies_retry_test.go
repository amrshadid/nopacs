// SPDX-License-Identifier: Apache-2.0

package scrub

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// flakyFindings is a tenant's database whose first write of a finding fails
// as a database that did not answer, so the listing unit that made it is
// given back after it counted what it found and is worked again.
type flakyFindings struct {
	tenant.Pipeline
	failed atomic.Bool
	tried  atomic.Int64
}

// RecordScrubFinding fails the first call, then writes.
func (f *flakyFindings) RecordScrubFinding(ctx context.Context, rec tenant.ScrubFindingRecord) (tenant.ScrubFinding, bool, error) {
	f.tried.Add(1)
	if f.failed.CompareAndSwap(false, true) {
		return tenant.ScrubFinding{}, false, fault.New(fault.Unavailable, "the database does not answer")
	}
	return f.Pipeline.RecordScrubFinding(ctx, rec)
}

// TestARetriedListingUnitDoesNotCountTwice guards the tallies of a listing
// unit that is given back and worked again: the correction record with no
// row, and the record that does not verify, are each counted once in the job
// however many times its unit walked the storage.
func TestARetriedListingUnitDoesNotCountTwice(t *testing.T) {
	r := &corrRig{fixture: newFixture(t), clock: quickClock{start: time.Now()}, reads: map[string]int{}}
	r.keepUIDKey()
	r.archiveCorpus(studyCorpus...)
	flaky := &flakyFindings{Pipeline: r.p}
	cfg := r.config()
	cfg.Tenants = &oneTenant{p: flaky}
	cfg.Now = r.clock.Now
	r.sup = r.start(cfg)

	_, _ = r.ghostDeleted(func(c record.Correction) []byte { return encodeFor(t, c, fixtureTenantID, r.installationKeys) })
	j := r.scrubNow()
	if n := flaky.tried.Load(); n < 2 {
		t.Fatalf("the finding was written %d times, so the unit was never worked again", n)
	}
	if n := r.tallies(j.ID)[tenant.TallyCorrectionRecordOnly]; n != 1 {
		t.Errorf("the record with no row is tallied %d times after the unit was worked twice, want once", n)
	}
}
