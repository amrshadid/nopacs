// SPDX-License-Identifier: Apache-2.0

package deidjob

import (
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The bounds of a batch of a re-run's revisions published as one
// correction: as many instances as one write of a unit's progress holds,
// so a batch is never recorded in two, and as many bytes of new files as
// the largest file a unit reads, so the files waiting stay within a few
// times a unit's own memory.
const (
	MaxRevisionBatch      = MaxBatch
	MaxRevisionBatchBytes = 64 << 20
)

// pendingRevision is a revision judged and queued for the unit's next
// batch, with the tallies' prefix its answer is recorded under.
type pendingRevision struct {
	r      Revision
	prefix string
}

// queued is a verdict held back until the revisions queued before or with
// it are published: it is recorded only after, so a restart never finds an
// instance recorded as revised that was not. pending is the index in the
// batch of its own revision, -1 for none; judged says the unit judged it
// (unitRun.record).
type queued struct {
	in      tenant.SeriesInstance
	v       verdict
	pending int
	judged  bool
}

// batchFull reports whether the revisions queued reach a batch's bounds.
func (rr *rerunState) batchFull() bool {
	return len(rr.pending) >= MaxRevisionBatch || rr.pendingBytes >= MaxRevisionBatchBytes
}

// dropPending forgets the revisions queued, unpublished, when the unit
// ends before their batch: nothing of them was recorded, so the next
// attempt judges them again.
func (rr *rerunState) dropPending() {
	if rr != nil {
		rr.pending, rr.pendingBytes = nil, 0
	}
}

// publishPending publishes the revisions queued, as one batch, and one by
// one (each a batch of one) when the batch is refused, answers each in its
// verdict, then records the verdicts held back, in the stream's order. A
// batch of one is an edit of some of the series' instances as the larger
// batch is, so it is not held off by the series' earlier batches. ok is
// false when the unit must end, as out says: a Reviser's temporary error,
// or a write of the progress that failed.
func (u *unitRun) publishPending(j *judge, held []queued, rec *recorder) (outcome, bool) {
	rr := j.rr
	pend := rr.pending
	rr.dropPending()
	answers := make([]error, len(pend))
	revs := make([]Revision, len(pend))
	for i, p := range pend {
		revs[i] = p.r
	}
	err := rr.batcher.ReviseSeries(u.ctx, revs)
	switch {
	case err == nil:
	case temporary(u.ctx, err):
		return u.failure(err, reasonDatabase), false
	case len(revs) == 1:
		answers[0] = err
	default:
		u.log.Info("deid jobs: a batch of revisions was refused; its instances are published one by one", "reason", err.Error())
		for i := range revs {
			answers[i] = rr.batcher.ReviseSeries(u.ctx, revs[i:i+1])
			if answers[i] != nil && temporary(u.ctx, answers[i]) {
				return u.failure(answers[i], reasonDatabase), false
			}
		}
	}
	for _, q := range held {
		if q.pending >= 0 {
			if err := answer(u.ctx, answers[q.pending], pend[q.pending].prefix, &q.v); err != nil {
				return u.failure(err, reasonDatabase), false
			}
		}
		if out, stop := u.record(rec, q.in, q.v, q.judged); stop {
			return out, false
		}
	}
	return outcome{}, true
}
