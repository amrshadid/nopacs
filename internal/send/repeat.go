// SPDX-License-Identifier: Apache-2.0

package send

import (
	"context"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// revisionPages bounds the pages of the job's record of sent revisions a
// unit reads: a job that replaced more instances than this holds the
// refusal of a repeat, which is the safe answer.
const revisionPages = 50

// judgeRepeat returns res, an instance's result judged by duplicateResult,
// as a warning when the peer's copy is known to be this revision: the job's
// own record, or that of a job it retries, says an earlier attempt already
// sent this revision of the instance to its sender, so the
// peer's Duplicate SOP Instance answer (PS3.7 Annex C, 0111H) is the repeat
// of that send and not a copy of another revision. The record holds the
// replaced revisions and the first revision of an instance ever corrected
// (tenant.JobProgress.Revisions), the two that duplicateResult refuses. Any
// other result, and a revision the record does not name, is returned as it
// is.
func (u *unitRun) judgeRepeat(res result, uid string, rev int) result {
	if res.kind != resultRefused || res.status != statusDuplicate || rev < 1 {
		return res
	}
	if u.sentRevision(uid) != rev {
		return res
	}
	judged := warned(statusDuplicate)
	judged.detail = detailHeldByPeer
	judged.sopClass, judged.syntax, judged.transcodedTo = res.sopClass, res.syntax, res.transcodedTo
	return judged
}

// sentRevision returns the revision of the instance uid the job has
// recorded as sent, or zero. The record is read once per unit, through
// the tenant port; one that cannot be read counts as empty and is logged.
func (u *unitRun) sentRevision(uid string) int {
	if !u.sentRead {
		u.sentRead = true
		u.sentRevisions = u.readSentRevisions()
	}
	return u.sentRevisions[uid]
}

// retryChain is the most jobs back from the running one whose records of
// sent revisions a unit reads.
const retryChain = 10

// readSentRevisions reads the record of the revisions the job sent
// (tenant.JobRevisions.ListSentRevisions) and those of the jobs it
// retries, walking RetryOf at most retryChain jobs back and stopping at a job that is not there or whose sender differs: a
// revision the peer of another sender was given says nothing of this one.
// The running job's record wins over an older one.
func (u *unitRun) readSentRevisions() map[string]int {
	got := map[string]int{}
	job := u.job
	for i := 0; ; i++ {
		for uid, rev := range u.readJobRevisions(job.ID) {
			if _, seen := got[uid]; !seen {
				got[uid] = rev
			}
		}
		if i == retryChain || job.RetryOf == "" {
			return got
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(u.ctx), opTimeout)
		prev, err := u.p.Job(ctx, job.RetryOf)
		cancel()
		if err != nil {
			if fault.KindOf(err) != fault.NotFound {
				u.log.Warn("sender: the job a retry sends again could not be read", "reason", fault.Message(err))
			}
			return got
		}
		if prev.Sender != job.Sender {
			return got
		}
		job = prev
	}
}

// readJobRevisions reads one job's record of the revisions it sent.
func (u *unitRun) readJobRevisions(id string) map[string]int {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(u.ctx), opTimeout)
	defer cancel()
	got := map[string]int{}
	page := master.Page{Limit: 1000}
	for i := 0; i < revisionPages; i++ {
		items, next, err := u.p.ListSentRevisions(ctx, id, page)
		if err != nil {
			u.log.Warn("sender: the revisions the job sent could not be read", "reason", fault.Message(err))
			return got
		}
		for _, it := range items {
			got[it.SOPInstanceUID] = it.Revision
		}
		if next == "" {
			return got
		}
		page.Cursor = next
	}
	return got
}
