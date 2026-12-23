// SPDX-License-Identifier: Apache-2.0

package transfer

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// otherReceiver is a second receiver of the fake target, with a profile of
// its own, that held the instances before the transfer.
const otherReceiver = "lax"

// laxProfile is otherReceiver's profile.
var laxProfile = tenant.ProfileRef{Name: "lax", Version: 1}

// profileRig is what the fake target's catalog records of a file it took,
// as a reception would: the profile version that de-identified it, the one
// its routing chose, and the receiver of its reception.
type profileRig struct {
	// route is the profile version the target's routing chose in place of
	// the receiver's, zero for none.
	route tenant.ProfileRef
	// heldBefore records each file as one the target already held from
	// otherReceiver, under its profile: the target gives it the same UID
	// and checksum, so the transfer's copy is a duplicate of it.
	heldBefore bool
	// asReceived records no profile.
	asReceived bool
}

// recorded answers the profile version a file taken by rcv is recorded with,
// the one the routing chose for it, and its reception's receiver.
func (p profileRig) recorded(rcv tenant.Receiver) (tenant.ProfileRef, tenant.ProfileRef, string) {
	switch {
	case p.heldBefore:
		return laxProfile, tenant.ProfileRef{}, otherReceiver
	case !rcv.Deidentifies() || p.asReceived:
		return tenant.ProfileRef{}, p.route, rcv.Name
	case !p.route.IsZero():
		return p.route, p.route, rcv.Name
	}
	return rcv.Profile, tenant.ProfileRef{}, rcv.Name
}

// CarryTransferTopics records the names given to each row, each once, and
// answers the rows listed in gone as missing.
func (t *fakeTarget) CarryTransferTopics(_ context.Context, rows []tenant.TransferTopics, by string, now time.Time) ([]label.Path, error) {
	if err := tenant.ValidateTransferTopics(rows, by); err != nil {
		return nil, err
	}
	if err := master.ValidateTime("time", now); err != nil {
		return nil, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	var missing []label.Path
	for _, r := range rows {
		if t.gone[r.Path] {
			missing = append(missing, r.Path)
			continue
		}
		for _, n := range r.Names {
			if !slices.Contains(t.topics[r.Path], n) {
				t.topics[r.Path] = append(t.topics[r.Path], n)
			}
		}
		slices.Sort(t.topics[r.Path])
	}
	return missing, nil
}

// topicsOf answers the names the target was given for a row.
func (t *fakeTarget) topicsOf(p label.Path) []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string(nil), t.topics[p]...)
}

// TestTopicsTravelWithTheirRows guards that a transfer carries topics: the
// topics of the source's series, study and patient reach the rows of the
// target its confirmed instances landed in, each at its own level (a series'
// topic is not given to its study), and the source's rows keep theirs (a
// copy).
func TestTopicsTravelWithTheirRows(t *testing.T) {
	r := newRig(t, true)
	ser := label.Path{Patient: "pat-01", Study: "stu-1", Series: "ser-a"}
	for _, c := range []struct {
		p     label.Path
		names []string
	}{{ser, []string{"needs-review", "trial-x"}}, {label.Path{Patient: "pat-01", Study: "stu-1"}, []string{"cohort-b"}},
		{label.Path{Patient: "pat-01"}, []string{"consented"}}} {
		if _, err := r.src.p.ChangeTopics(r.src.ctx, tenant.TopicChange{Path: c.p, Add: c.names, By: tenant.TopicLocalOwner, Now: r.src.clock()},
			r.src.audit(), nil); err != nil {
			t.Fatalf("ChangeTopics: %v", err)
		}
	}
	tj := r.runUntilEnded(r.queue("stu-1", false))
	if tj.Job.State != tenant.JobDone {
		t.Fatalf("the copy ended %+v", tj.Job)
	}
	for _, c := range []struct {
		p    label.Path
		want []string
	}{
		{label.Path{Patient: "t-sub", Study: "t-ses", Series: "t-series"}, []string{"needs-review", "trial-x"}},
		{label.Path{Patient: "t-sub", Study: "t-ses"}, []string{"cohort-b"}},
		{label.Path{Patient: "t-sub"}, []string{"consented"}},
	} {
		if got := r.tgt.topicsOf(c.p); !slices.Equal(got, c.want) {
			t.Errorf("the target's %v holds %v, want %v", c.p, got, c.want)
		}
	}
	row, err := r.src.p.TopicsOf(r.src.ctx, ser, false)
	if err != nil || len(row.Topics) != 2 {
		t.Errorf("after a copy the source's series holds %+v (%v), want its two topics", row.Topics, err)
	}
}

// TestConfirmationFollowsTheRoutesProfile guards the comparison of what the
// target recorded with what the transfer's receiver and its routing chose
// (PS3.15 Annex E: the copy is the one its profile version made): a copy
// de-identified under the route's profile, or under the receiver's own when
// no route chose one, is confirmed; a copy the target held already from
// another receiver, under that one's profile, and a copy archived as
// received, are refused and the source kept.
func TestConfirmationFollowsTheRoutesProfile(t *testing.T) {
	route := tenant.ProfileRef{Name: "route", Version: 2}
	for _, c := range []struct {
		name   string
		rig    profileRig
		state  tenant.JobState
		detail string
	}{
		{"the route's profile", profileRig{route: route}, tenant.JobDone, ""},
		{"the receiver's profile", profileRig{}, tenant.JobDone, ""},
		{"held from another receiver", profileRig{heldBefore: true}, tenant.JobPartial, tenant.TransferDetailReceiver},
		{"archived as received", profileRig{asReceived: true}, tenant.JobPartial, tenant.TransferDetailNotDeid},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t, true)
			r.tgt.profiles = c.rig
			id := r.queue("stu-1", true)
			tj := r.runUntilEnded(id)
			if tj.Job.State != c.state {
				t.Fatalf("the move ended %s (%q), want %s", tj.Job.State, tj.Job.Reason, c.state)
			}
			fails, _, err := r.src.ListJobFailures(r.src.ctx, id, true, master.Page{Limit: 10})
			if err != nil {
				t.Fatal(err)
			}
			if c.detail == "" {
				if len(fails) != 0 || r.deleter.deletes.Load() != 1 {
					t.Fatalf("a copy under the route's profile failed %+v (deletes %d)", fails, r.deleter.deletes.Load())
				}
				return
			}
			if len(fails) != 3 || fails[0].Code != tenant.FailurePeerRefused || fails[0].Detail != c.detail || r.deleter.deletes.Load() != 0 {
				t.Fatalf("the failures are %+v (deletes %d), want every copy refused with %q and the source kept", fails, r.deleter.deletes.Load(), c.detail)
			}
		})
	}
}

// TestAProfileChangedBeforeTheConfirmationKeepsTheSource guards a receiver
// whose profile moved to another version between the copy and the
// confirmation: its copies were made under the version before, so none is
// confirmed and a move deletes nothing of the source.
func TestAProfileChangedBeforeTheConfirmationKeepsTheSource(t *testing.T) {
	r := newRig(t, true)
	r.tgt.delay = 1
	id := r.queue("stu-1", true)
	if res, err := r.runner().Run(r.src.ctx, id); err != nil || res.Step != tenant.TransferConfirming || !res.Waiting {
		t.Fatalf("a pass that copied everything: %+v, %v, want waiting at the confirmation", res, err)
	}
	r.tgt.mu.Lock()
	r.tgt.rcv.Profile = tenant.ProfileRef{Name: "target", Version: 2}
	r.tgt.mu.Unlock()
	tj := r.runUntilEnded(id)
	fails, _, err := r.src.ListJobFailures(r.src.ctx, id, true, master.Page{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if tj.Job.State != tenant.JobPartial || len(fails) != 3 || fails[0].Detail != tenant.TransferDetailRcvProfile || r.deleter.deletes.Load() != 0 {
		t.Fatalf("the move ended %s with %+v (deletes %d), want every copy refused and the source kept", tj.Job.State, fails, r.deleter.deletes.Load())
	}
}

// TestARowMovedBeforeTheCarryIsNotConfirmed guards the topics' part of the
// confirmation: a target row a correction moved after the copy was found
// takes no topics, so the items that land in it fail and are not confirmed,
// and a move keeps the source.
func TestARowMovedBeforeTheCarryIsNotConfirmed(t *testing.T) {
	r := newRig(t, true)
	if _, err := r.src.p.ChangeTopics(r.src.ctx, tenant.TopicChange{Path: label.Path{Patient: "pat-01"}, Add: []string{"consented"}, By: tenant.TopicLocalOwner,
		Now: r.src.clock()}, r.src.audit(), nil); err != nil {
		t.Fatalf("ChangeTopics: %v", err)
	}
	r.tgt.gone = map[label.Path]bool{{Patient: "t-sub"}: true}
	id := r.queue("stu-1", true)
	tj := r.runUntilEnded(id)
	fails, _, err := r.src.ListJobFailures(r.src.ctx, id, true, master.Page{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if tj.Job.State != tenant.JobPartial || len(fails) != 3 || fails[0].Detail != tenant.TransferDetailMoved || r.deleter.deletes.Load() != 0 {
		t.Fatalf("the move ended %s with %+v (deletes %d), want every item failed as moved and the source kept", tj.Job.State, fails, r.deleter.deletes.Load())
	}
}

// TestTheWaitSurvivesARestart guards transfer.wait across a restart of the
// server: the time a job began to wait is kept with the job, so a runner made
// anew (as a restarted server makes one) counts on from the first pass that
// waited, and the job ends failed once transfer.wait has passed since then,
// not since the restart.
func TestTheWaitSurvivesARestart(t *testing.T) {
	r := newRig(t, false)
	r.tgt.busy.Store(true)
	r.cfg.Wait = func(context.Context) (time.Duration, error) { return 2 * time.Hour, nil }
	id := r.queue("stu-1", false)
	first := r.src.clock()
	if res, err := r.runner().Run(r.src.ctx, id); err != nil || !res.Waiting {
		t.Fatalf("a pass against a busy target: %+v, %v, want waiting", res, err)
	}
	tj, err := r.src.TransferJob(r.src.ctx, id)
	if err != nil || !tj.WaitingSince.Equal(first) {
		t.Fatalf("the job waits since %v (%v), want %v", tj.WaitingSince, err, first)
	}
	r.src.now.Add(int64(90 * time.Minute / time.Microsecond))
	if res, err := r.runner().Run(r.src.ctx, id); err != nil || !res.Waiting || res.Ended {
		t.Fatalf("a pass of a restarted server within transfer.wait: %+v, %v, want still waiting", res, err)
	}
	r.src.now.Add(int64(time.Hour / time.Microsecond))
	res, err := r.runner().Run(r.src.ctx, id)
	if err != nil || !res.Ended {
		t.Fatalf("a pass of a server restarted again, past transfer.wait from the first wait: %+v, %v, want ended", res, err)
	}
	if tj, _ = r.src.TransferJob(r.src.ctx, id); tj.Job.State != tenant.JobFailed || tj.Job.Reason != reasonWaited {
		t.Fatalf("the job is %+v, want failed %q", tj.Job, reasonWaited)
	}
}

// TestAStepStartedEndsTheWait guards that progress clears the wait: a job that
// waited, then took its next step, is counted from its next wait, not from
// the first.
func TestAStepStartedEndsTheWait(t *testing.T) {
	r := newRig(t, false)
	r.tgt.busy.Store(true)
	r.cfg.Wait = func(context.Context) (time.Duration, error) { return 2 * time.Hour, nil }
	id := r.queue("stu-1", false)
	if res, err := r.runner().Run(r.src.ctx, id); err != nil || !res.Waiting {
		t.Fatalf("a pass against a busy target: %+v, %v, want waiting", res, err)
	}
	r.src.now.Add(int64(90 * time.Minute / time.Microsecond))
	r.tgt.busy.Store(false)
	r.tgt.delay = 100
	if res, err := r.runner().Run(r.src.ctx, id); err != nil || res.Step != tenant.TransferConfirming || !res.Waiting {
		t.Fatalf("a pass that copied everything: %+v, %v, want waiting at the confirmation", res, err)
	}
	tj, err := r.src.TransferJob(r.src.ctx, id)
	if err != nil || !tj.WaitingSince.Equal(r.src.clock()) {
		t.Fatalf("after the step the job waits since %v (%v), want from the confirmation's own wait", tj.WaitingSince, err)
	}
}

// TestProgressInAStepEndsTheWait guards a long copy against a target that
// refuses now and then: a pass that copied an item before a refusal counts
// the wait again from its own, so the job is not ended by transfer.wait
// counted from a wait long past.
func TestProgressInAStepEndsTheWait(t *testing.T) {
	r := newRig(t, false)
	r.cfg.Workers = 1
	r.tgt.busy.Store(true)
	r.cfg.Wait = func(context.Context) (time.Duration, error) { return 2 * time.Hour, nil }
	id := r.queue("stu-1", false)
	if res, err := r.runner().Run(r.src.ctx, id); err != nil || !res.Waiting {
		t.Fatalf("a pass against a busy target: %+v, %v, want waiting", res, err)
	}
	r.src.now.Add(int64(90 * time.Minute / time.Microsecond))
	r.tgt.busy.Store(false)
	r.tgt.afterAccept = func(int) { r.tgt.busy.Store(true) }
	res, err := r.runner().Run(r.src.ctx, id)
	if err != nil || !res.Waiting || res.Step != tenant.TransferCopying {
		t.Fatalf("a pass that copied one item, then was refused: %+v, %v, want waiting at the copy", res, err)
	}
	progressed := r.src.clock()
	if tj, err := r.src.TransferJob(r.src.ctx, id); err != nil || !tj.WaitingSince.Equal(progressed) {
		t.Fatalf("after the progress the job waits since %v (%v), want %v", tj.WaitingSince, err, progressed)
	}
	r.src.now.Add(int64(90 * time.Minute / time.Microsecond))
	if res, err := r.runner().Run(r.src.ctx, id); err != nil || res.Ended {
		t.Fatalf("a pass within transfer.wait of the last progress: %+v, %v, want still waiting", res, err)
	}
}
