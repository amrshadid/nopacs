// SPDX-License-Identifier: Apache-2.0

package send

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/network"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestARepeatHeldAfterARestartIsSaid guards the instances sent twice after
// a server died mid-series, at a peer that answers a repeat with 0111
// (duplicate SOP Instance, PS3.7 Annex C): every instance still reaches the
// peer, each repeat and nothing else is listed as a warning with that status,
// so a person can see which were sent twice, and the job ends done, since the
// peer holds every instance.
func TestARepeatHeldAfterARestartIsSaid(t *testing.T) {
	f := newFixture(t)
	// The peer answers nothing past its eightieth instance until the first
	// server is dead, so the job cannot end before the crash, however slow
	// the machine.
	const before = 80
	dead := make(chan struct{})
	open := sync.OnceFunc(func() { close(dead) })
	var peer *dimsePeer
	peer = &dimsePeer{answer: func(_ string, n int) uint16 {
		if peer.arrivals() >= before {
			<-dead
		}
		if n > 0 {
			return network.StatusDuplicateSOPInstance
		}
		return 0
	}}
	f.archive("stu-1", seriesFiles{"mr", generated(t, 100, 256)})
	f.addDIMSE("peer", startPeer(t, peer))
	t.Cleanup(open) // before the peer stops, which waits for its handlers
	job := f.createJob("peer", "stu-1")
	first, err := New(f.config())
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 30*time.Second, "eighty instances' arrival", func() bool { return peer.arrivals() >= before })
	// A crash: everything in flight ends with nothing more written.
	first.cancel()
	_ = first.Stop(context.Background())
	open()
	f.clock.add(Lease + time.Second)
	j := f.waitJob(f.start(f.config()), job.ID, 30*time.Second, ended)

	warnings := map[string]int32{}
	for _, fl := range f.failures(job.ID) {
		if fl.Code != tenant.FailurePeerWarning {
			t.Errorf("instance %s listed %s, want only warnings", fl.SOPInstanceUID, fl.Code)
		}
		warnings[fl.SOPInstanceUID] = fl.PeerStatus
	}
	peer.mu.Lock()
	defer peer.mu.Unlock()
	repeats := 0
	for uid := range f.files {
		n := peer.count[uid]
		if n == 0 {
			t.Errorf("instance %s never reached the peer", uid)
		}
		status, warned := warnings[uid]
		if warned != (n > 1) || warned && status != int32(network.StatusDuplicateSOPInstance) {
			t.Errorf("instance %s reached the peer %d times and is listed warned: %v, with %04X; want a repeat, and only one, listed with 0111", uid, n,
				warned, status)
		}
		if n > 1 {
			repeats++
		}
	}
	if repeats == 0 || repeats > oneBatch {
		t.Errorf("%d instances were sent twice, want at least one and no more than a batch (%d)", repeats, oneBatch)
	}
	if j.State != tenant.JobDone || j.Counts.InstancesRefused != 0 || j.Counts.InstancesWarned != int64(repeats) || j.Counts.InstancesSent != int64(100-repeats) {
		t.Errorf("job %s %+v, want done with the %d repeats warned and the rest sent", j.State, j.Counts, repeats)
	}
}

// TestARetrySendsOnlyWhatThePeerDoesNotHold guards the scope of a retry: of
// a job canceled after the peer took one instance, refused the next (C000),
// took one with a warning (B000) and never answered for the fourth, the
// retry sends the refused one, the one that timed out and the one never
// reached, and never again the one sent or the one sent with a warning.
func TestARetrySendsOnlyWhatThePeerDoesNotHold(t *testing.T) {
	f := newFixture(t)
	files := generated(t, 5, 256)
	uids := make([]string, len(files))
	for i, b := range files {
		uids[i] = uidOf(t, b)
	}
	sortStrings(uids)
	answers := make(chan struct{})
	open := sync.OnceFunc(func() { close(answers) })
	peer := &dimsePeer{answer: func(uid string, n int) uint16 {
		switch {
		case uid == uids[1] && n == 0:
			return 0xC000
		case uid == uids[2]:
			return 0xB000
		case uid == uids[3]:
			<-answers
		}
		return 0
	}}
	f.archive("stu-1", seriesFiles{"mr", files})
	f.addDIMSE("peer", startPeer(t, peer), func(s *tenant.Sender) { s.ResponseTimeout = tenant.MinResponseTimeout })
	t.Cleanup(open) // before the peer stops, which waits for its handlers
	rec := f.record()
	job := f.createJob("peer", "stu-1")
	s := f.start(f.config())
	waitFor(t, 30*time.Second, "the failure of the unit the peer does not answer", func() bool { _, failed := rec.counts(); return failed >= 1 })
	if _, err := f.p.CancelJob(f.ctx, job.ID, f.clock.Now(), f.audit(), nil); err != nil {
		t.Fatal(err)
	}
	j := f.waitJob(s, job.ID, 30*time.Second, ended)
	if c := j.Counts; j.State != tenant.JobCanceled || c.InstancesSent != 1 || c.InstancesWarned != 1 || c.InstancesRefused != 1 || c.InstancesRemaining() != 2 {
		t.Fatalf("job %s %+v, want canceled with 1 sent, 1 sent with a warning, 1 refused and 2 remaining", j.State, j.Counts)
	}
	open()
	_, retry, err := f.p.RetryJob(f.ctx, job.ID, f.id("job"), f.clock.Now(), f.audit(), nil)
	if err != nil {
		t.Fatal(err)
	}
	r := f.waitJob(s, retry.ID, 30*time.Second, ended)
	if r.State != tenant.JobDone || r.Counts.InstancesSent != 3 || r.Counts.InstancesWarned != 0 {
		t.Errorf("the retry ended %s %+v, want done with 3 sent", r.State, r.Counts)
	}
	peer.mu.Lock()
	defer peer.mu.Unlock()
	for i, want := range []int{1, 2, 1, 2, 1} {
		what := []string{"sent", "refused", "sent with a warning", "not answered for", "never reached"}[i]
		if n := peer.count[uids[i]]; n != want {
			t.Errorf("the instance %s reached the peer %d times over the job and its retry, want %d", what, n, want)
		}
	}
}
