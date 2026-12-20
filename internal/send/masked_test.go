// SPDX-License-Identifier: Apache-2.0

package send

import (
	"sync"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// maskedAudit returns an audit entry of a masked key's change, as the
// access check marks every one.
func (f *fixture) maskedAudit() master.AuditEntry {
	a := f.audit()
	a.Details = map[string]string{master.DetailMaskedCaller: "true"}
	return a
}

// createMaskedJob makes a masked key's job sending the study to the sender.
func (f *fixture) createMaskedJob(sender, study string) tenant.Job {
	f.t.Helper()
	j, err := f.p.CreateJob(f.ctx, tenant.NewJob{ID: f.id("job"), Sender: sender,
		Target: tenant.JobTarget{PatientLabel: "pat-01", StudyLabel: study}, Created: f.clock.Now()}, f.maskedAudit(), nil)
	if err != nil {
		f.t.Fatal(err)
	}
	if !j.Masked {
		f.t.Fatalf("a masked key's job reads %+v, not masked", j)
	}
	return j
}

// stoppedEntry returns the server's entry of the job's stop, failing the
// test unless there is exactly one, naming the sender, why and the key.
func (f *fixture) stoppedEntry(id, sender string, why tenant.MaskedRefusal) {
	f.t.Helper()
	entries, _, err := f.p.ListAudit(f.ctx, master.AuditFilter{}, master.Page{Limit: master.MaxPageLimit})
	if err != nil {
		f.t.Fatal(err)
	}
	var found []master.AuditEntry
	for _, e := range entries {
		if e.Method == maskMethod && e.Object == id {
			found = append(found, e)
		}
	}
	if len(found) != 1 || found[0].LocalUser != "server" || found[0].Details[maskDetailSender] != sender ||
		found[0].Details[maskDetailWhy] != string(why) || found[0].Details[maskDetailKey] != "K1234567890a" {
		f.t.Errorf("the stop of %s is audited as %+v, want one server entry naming %s, %s and the key", id, found, sender, why)
	}
}

// wantStopped fails unless the job ended canceled for its sender no longer
// being one a masked key may send to, having sent at most sent instances.
func wantStopped(t *testing.T, what string, j tenant.Job, sent int64) {
	t.Helper()
	if j.State != tenant.JobCanceled || j.Reason != tenant.JobReasonMaskedSender || j.Counts.InstancesSent > sent {
		t.Errorf("%s: job %s (%q) %+v, want canceled as %q with at most %d sent", what, j.State, j.Reason, j.Counts,
			tenant.JobReasonMaskedSender, sent)
	}
}

// TestAMaskedKeysJobStopsWhenItsSenderIsNoLongerAllowed guards the rule a
// masked key's send job sends under, asked again when it sends and not
// only when it was made: a sender taken off mask.send-to after the job was
// queued, and one marked allow_identified after, stop the job before a
// byte reaches the peer, with the server's audit entry saying why; a
// sender still listed and unmarked sends the job whole; a person's job to
// a sender never listed, and marked, sends as before; and a person's retry
// of a masked key's job stays under the rule.
func TestAMaskedKeysJobStopsWhenItsSenderIsNoLongerAllowed(t *testing.T) {
	f := newFixture(t)
	delisted, marked, kept, plain := &dimsePeer{}, &dimsePeer{}, &dimsePeer{}, &dimsePeer{}
	f.archive("stu-1", seriesFiles{"mr", generated(t, 3, 16<<10)})
	f.addDIMSE("delisted", startPeer(t, delisted))
	f.addDIMSE("marked", startPeer(t, marked))
	f.addDIMSE("kept", startPeer(t, kept))
	f.addDIMSE("plain", startPeer(t, plain), func(s *tenant.Sender) { s.AllowIdentified = true })
	f.sendTo.set("delisted", "marked", "kept")
	toDelisted := f.createMaskedJob("delisted", "stu-1")
	toMarked := f.createMaskedJob("marked", "stu-1")
	toKept := f.createMaskedJob("kept", "stu-1")
	byPerson := f.createJob("plain", "stu-1")
	f.sendTo.set("marked", "kept")
	f.setMark("marked", true)
	s := f.start(f.config())

	wantStopped(t, "taken off the list", f.waitJob(s, toDelisted.ID, 30*time.Second, ended), 0)
	f.stoppedEntry(toDelisted.ID, "delisted", tenant.MaskedNotListed)
	wantStopped(t, "marked", f.waitJob(s, toMarked.ID, 30*time.Second, ended), 0)
	f.stoppedEntry(toMarked.ID, "marked", tenant.MaskedAllowIdentified)
	if j := f.waitJob(s, toKept.ID, 30*time.Second, ended); j.State != tenant.JobDone || j.Counts.InstancesSent != 3 {
		t.Errorf("a masked key's job to a sender still allowed: %s %+v, want done with 3 sent", j.State, j.Counts)
	}
	if j := f.waitJob(s, byPerson.ID, 30*time.Second, ended); j.State != tenant.JobDone || j.Counts.InstancesSent != 3 {
		t.Errorf("a person's job to a marked sender never listed: %s %+v, want done with 3 sent", j.State, j.Counts)
	}
	for name, p := range map[string]*dimsePeer{"delisted": delisted, "marked": marked} {
		p.mu.Lock()
		if len(p.arrived) != 0 {
			t.Errorf("the %s sender's peer received %d instances of a stopped job", name, len(p.arrived))
		}
		p.mu.Unlock()
	}

	// A person retries the stopped job: the retry is the masked key's still,
	// and stops as its sender is still not listed.
	_, retry, err := f.p.RetryJob(f.ctx, toDelisted.ID, f.id("job"), f.clock.Now(), f.audit(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !retry.Masked {
		t.Fatalf("a person's retry of a masked key's job reads %+v, not masked", retry)
	}
	wantStopped(t, "a person's retry", f.waitJob(s, retry.ID, 30*time.Second, ended), 0)
	f.stoppedEntry(retry.ID, "delisted", tenant.MaskedNotListed)
}

// TestAMaskedKeysJobStopsWhileItSends guards the rule asked again while a
// unit sends: a sender taken off mask.send-to after the peer has taken the
// first instance stops the job within a batch, with what the peer answered
// counted and the rest never sent.
func TestAMaskedKeysJobStopsWhileItSends(t *testing.T) {
	f := newFixture(t)
	peer := &dimsePeer{delay: 150 * time.Millisecond}
	peer.answer = func(string, int) uint16 {
		f.sendTo.set()
		return 0
	}
	f.archive("stu-1", seriesFiles{"mr", generated(t, 40, 8<<10)})
	f.addDIMSE("pacs", startPeer(t, peer))
	f.sendTo.set("pacs")
	job := f.createMaskedJob("pacs", "stu-1")
	s := f.start(f.config())
	// The job ends when it is stopped; its series once the unit has
	// recorded what the peer answered.
	j := f.waitJob(s, job.ID, 60*time.Second, func(j tenant.Job) bool { return j.State.Ended() && j.Counts.SeriesDone == j.Counts.Series })
	wantStopped(t, "taken off the list while sending", j, 39)
	if j.Counts.InstancesSent == 0 {
		t.Errorf("the job stopped before the peer's first answer was counted: %+v", j.Counts)
	}
	peer.mu.Lock()
	arrived := len(peer.arrived)
	peer.mu.Unlock()
	if int64(arrived) != j.Counts.InstancesSent {
		t.Errorf("the peer received %d instances and the job counts %d sent", arrived, j.Counts.InstancesSent)
	}
	f.stoppedEntry(job.ID, "pacs", tenant.MaskedNotListed)
}

// TestAJobAMaskedKeyResumedStopsWithItsSender guards a person's send job that
// a masked key let go on after a pause: taken off mask.send-to, or marked
// allow_identified, once it was resumed, its sender stops it before a byte
// reaches the peer, as it stops a job the key made.
func TestAJobAMaskedKeyResumedStopsWithItsSender(t *testing.T) {
	f := newFixture(t)
	delisted, marked := &dimsePeer{}, &dimsePeer{}
	f.archive("stu-1", seriesFiles{"mr", generated(t, 3, 16<<10)})
	f.addDIMSE("delisted", startPeer(t, delisted))
	f.addDIMSE("marked", startPeer(t, marked))
	f.sendTo.set("delisted", "marked")
	resumed := map[string]tenant.Job{}
	for _, sender := range []string{"delisted", "marked"} {
		j := f.createJob(sender, "stu-1")
		f.pause(j.ID, true, f.audit())
		resumed[sender] = f.pause(j.ID, false, f.maskedAudit())
	}
	f.sendTo.set("marked")
	f.setMark("marked", true)
	s := f.start(f.config())
	for sender, why := range map[string]tenant.MaskedRefusal{"delisted": tenant.MaskedNotListed, "marked": tenant.MaskedAllowIdentified} {
		j := resumed[sender]
		wantStopped(t, sender, f.waitJob(s, j.ID, 30*time.Second, ended), 0)
		f.stoppedEntry(j.ID, sender, why)
	}
	for name, p := range map[string]*dimsePeer{"delisted": delisted, "marked": marked} {
		p.mu.Lock()
		if len(p.arrived) != 0 {
			t.Errorf("the %s sender's peer received %d instances of a stopped job", name, len(p.arrived))
		}
		p.mu.Unlock()
	}
}

// TestAJobResumedWhileItSendsStopsWithItsSender guards a pause and a masked
// key's resume that both land while a unit of a person's job sends, between
// two of its records of progress, so the unit never sees the pause: the unit
// holds the sender to the key's rule from its next record on.
func TestAJobResumedWhileItSendsStopsWithItsSender(t *testing.T) {
	f := newFixture(t)
	peer := &dimsePeer{delay: 150 * time.Millisecond}
	f.archive("stu-1", seriesFiles{"mr", generated(t, 40, 8<<10)})
	f.addDIMSE("pacs", startPeer(t, peer))
	f.sendTo.set("pacs")
	job := f.createJob("pacs", "stu-1")
	var once sync.Once
	peer.answer = func(string, int) uint16 {
		once.Do(func() {
			f.pause(job.ID, true, f.audit())
			f.pause(job.ID, false, f.maskedAudit())
			f.sendTo.set()
		})
		return 0
	}
	s := f.start(f.config())
	j := f.waitJob(s, job.ID, 60*time.Second, func(j tenant.Job) bool { return j.State.Ended() && j.Counts.SeriesDone == j.Counts.Series })
	wantStopped(t, "taken off the list while sending", j, 39)
	f.stoppedEntry(job.ID, "pacs", tenant.MaskedNotListed)
}

// pause pauses the job of id, or lets it go on, under the audit entry a.
func (f *fixture) pause(id string, paused bool, a master.AuditEntry) tenant.Job {
	f.t.Helper()
	j, err := f.p.(tenant.SendBatches).PauseSendJob(f.ctx, id, paused, f.clock.Now(), a, nil)
	if err != nil {
		f.t.Error(err)
	}
	return j
}
