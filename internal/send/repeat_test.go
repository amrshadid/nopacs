// SPDX-License-Identifier: Apache-2.0

package send

import (
	"context"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestARepeatOfARevisionTheJobSentIsAWarning guards a replaced instance sent
// again after a restart to a peer that kept the revision it was first given:
// the job's own record names the revision it sent, so the peer's Duplicate
// SOP Instance answer (PS3.7 Annex C, 0111H) is a repeat of that send and
// counts as a warning, not a refusal that ends the job partial. A revision
// the record does not name, or a first revision, is judged as before.
func TestARepeatOfARevisionTheJobSentIsAWarning(t *testing.T) {
	f := newFixture(t)
	files := generated(t, 3, 256)
	uids := sortedUIDs(t, files)
	f.archive("stu-1", seriesFiles{"mr", files})
	i := slices.IndexFunc(files, func(b []byte) bool { return uidOf(t, b) == uids[1] })
	f.replace("mr", uids[1], changed(files[i]))
	f.addDIMSE("peer", startPeer(t, &dimsePeer{}))
	job := f.createJob("peer", "stu-1")
	j := f.waitJob(f.start(f.config()), job.ID, 30*time.Second, ended)
	if j.State != tenant.JobDone {
		t.Fatalf("the first run ended %s %+v, want done", j.State, j.Counts)
	}

	// The restarted unit reads the job's record when the peer answers 0111.
	u := &unitRun{p: f.p, job: j, ctx: context.Background(), log: slog.New(slog.DiscardHandler)}
	dup := func(rev int) result { return judgeDuplicate(warned(statusDuplicate), rev, true) }
	rev := tenant.MinReplacedRevision
	got := u.judgeRepeat(dup(rev), uids[1], rev)
	if got.kind != resultWarned || got.status != statusDuplicate || got.detail != detailHeldByPeer {
		t.Errorf("the repeat of the revision the job sent: %+v, want a warning with 0111 and %q", got, detailHeldByPeer)
	}
	if got := u.judgeRepeat(dup(rev+1), uids[1], rev+1); got.kind != resultRefused || got.detail != detailHeldEarlier {
		t.Errorf("another revision than the job sent: %+v, want it refused", got)
	}
	if got := u.judgeRepeat(dup(rev), uids[0], rev); got.kind != resultRefused {
		t.Errorf("an instance the job never sent replaced: %+v, want it refused", got)
	}
}

// TestARetryRepeatOfARevisionTheEndedJobSentIsAWarning guards the chain of a
// retry: the job a retry sends again recorded the revision it sent, so the
// retry's resend of that instance to a peer that answers Duplicate SOP
// Instance (PS3.7 Annex C, 0111H) is a warning, not a refusal. A job of
// another sender ends the chain.
func TestARetryRepeatOfARevisionTheEndedJobSentIsAWarning(t *testing.T) {
	f := newFixture(t)
	files := generated(t, 3, 256)
	uids := sortedUIDs(t, files)
	f.archive("stu-1", seriesFiles{"mr", files})
	i := slices.IndexFunc(files, func(b []byte) bool { return uidOf(t, b) == uids[1] })
	f.replace("mr", uids[1], changed(files[i]))
	f.addDIMSE("peer", startPeer(t, &dimsePeer{}))
	job := f.createJob("peer", "stu-1")
	j := f.waitJob(f.start(f.config()), job.ID, 30*time.Second, ended)
	if j.State != tenant.JobDone {
		t.Fatalf("the first run ended %s %+v, want done", j.State, j.Counts)
	}
	rev := tenant.MinReplacedRevision
	dup := judgeDuplicate(warned(statusDuplicate), rev, true)
	retry := j
	retry.ID, retry.RetryOf = "retry-not-run", j.ID
	u := &unitRun{p: f.p, job: retry, ctx: context.Background(), log: slog.New(slog.DiscardHandler)}
	if got := u.judgeRepeat(dup, uids[1], rev); got.kind != resultWarned || got.detail != detailHeldByPeer {
		t.Errorf("the retry's repeat of the revision the ended job sent: %+v, want a warning with %q", got, detailHeldByPeer)
	}
	other := retry
	other.Sender = "another"
	u = &unitRun{p: f.p, job: other, ctx: context.Background(), log: slog.New(slog.DiscardHandler)}
	if got := u.judgeRepeat(dup, uids[1], rev); got.kind != resultRefused {
		t.Errorf("a retry of a job of another sender: %+v, want it refused", got)
	}
}
