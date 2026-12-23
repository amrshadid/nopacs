// SPDX-License-Identifier: Apache-2.0

package send

import (
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestARepeatThePeerHoldsIsSent guards a send's at-least-once repeat: a
// peer that answers an instance it already holds with Duplicate SOP
// Instance (0111H, PS3.7 Annex C) has it counted sent with a warning, its
// status listed, so the job ends done rather than partial for an instance
// that reached its peer; over DIMSE, and over STOW-RS where the peer lists
// it failed with that Failure Reason in a 409 answer (PS3.18 10.5.3). Any
// other failure is still refused. The rule holds for an instance's first
// revision only: TestARevisionThePeerHoldsUnderItsUIDIsRefused guards the
// others.
func TestARepeatThePeerHoldsIsSent(t *testing.T) {
	check := func(t *testing.T, f *fixture, job tenant.Job, s *Supervisor, dup, other string) {
		t.Helper()
		j := f.waitJob(s, job.ID, 30*time.Second, ended)
		c := j.Counts
		if j.State != tenant.JobPartial || c.InstancesSent != 2 || c.InstancesWarned != 1 || c.InstancesRefused != 1 {
			t.Fatalf("job %s %+v, want partial for the refused one alone, with 2 sent, 1 warned, 1 refused", j.State, c)
		}
		got := map[string]tenant.JobFailure{}
		for _, fl := range f.failures(job.ID) {
			got[fl.SOPInstanceUID] = fl
		}
		if fl := got[dup]; fl.Code != tenant.FailurePeerWarning || fl.PeerStatus != 0x0111 || fl.Detail != detailHeldByPeer {
			t.Errorf("the instance answered 0111: %+v, want peer_warning with the status and %q", fl, detailHeldByPeer)
		}
		if fl := got[other]; fl.Code != tenant.FailurePeerRefused || fl.PeerStatus != 0xC000 {
			t.Errorf("the instance answered C000: %+v, want peer_refused", fl)
		}
	}
	t.Run("dimse", func(t *testing.T) {
		f := newFixture(t)
		files := generated(t, 4, 256)
		uids := make([]string, len(files))
		for i, b := range files {
			uids[i] = uidOf(t, b)
		}
		sortStrings(uids)
		peer := &dimsePeer{answer: func(uid string, _ int) uint16 {
			return map[string]uint16{uids[1]: 0x0111, uids[2]: 0xC000}[uid]
		}}
		addr := startPeer(t, peer)
		f.archive("stu-1", seriesFiles{"mr", files})
		f.addDIMSE("peer", addr)
		job := f.createJob("peer", "stu-1")
		check(t, f, job, f.start(f.config()), uids[1], uids[2])

		// Every instance held by the peer already: the job ends done.
		g := newFixture(t)
		all := &dimsePeer{answer: func(string, int) uint16 { return 0x0111 }}
		g.archive("stu-1", seriesFiles{"mr", generated(t, 3, 256)})
		g.addDIMSE("peer", startPeer(t, all))
		job = g.createJob("peer", "stu-1")
		if j := g.waitJob(g.start(g.config()), job.ID, 30*time.Second, ended); j.State != tenant.JobDone || j.Counts.InstancesWarned != 3 {
			t.Errorf("a job the peer held whole ended %s %+v, want done with 3 warned", j.State, j.Counts)
		}
	})
	t.Run("stow", func(t *testing.T) {
		f := newFixture(t)
		f.inst.plain = true
		files := generated(t, 4, 256)
		uids := make([]string, len(files))
		for i, b := range files {
			uids[i] = uidOf(t, b)
		}
		sortStrings(uids)
		peer := &webPeer{answer: func(got []string, _ map[string]int) (int, []byte) {
			var stored []string
			failed := map[string]uint16{}
			for _, u := range got {
				switch u {
				case uids[1]:
					failed[u] = 0x0111
				case uids[2]:
					failed[u] = 0xC000
				default:
					stored = append(stored, u)
				}
			}
			return http.StatusConflict, storeAnswer(stored, nil, failed)
		}}
		url := startWebPeer(t, peer)
		f.archive("stu-1", seriesFiles{"mr", files})
		f.addStow("pacs", url, func(s *tenant.Sender) { s.STOW.Authentication, s.STOW.SealedCredential = tenant.StowAuthNone, nil })
		job := f.createJob("pacs", "stu-1")
		check(t, f, job, f.start(f.config()), uids[1], uids[2])
	})
}

// TestARevisionThePeerHoldsUnderItsUIDIsRefused guards a replaced
// instance, which keeps its SOP Instance UID with other bytes: a peer that
// answers its send Duplicate SOP Instance (0111H, PS3.7 Annex C; a STOW-RS
// Failure Reason, PS3.18 10.5.3) kept the copy it had, which may be an
// earlier revision holding what a correction removed. The replaced instance
// is refused with its own phrase and the job ends partial, while the
// instances at their first revision the peer holds are warnings; over
// DIMSE and over STOW-RS.
func TestARevisionThePeerHoldsUnderItsUIDIsRefused(t *testing.T) {
	check := func(t *testing.T, f *fixture, job tenant.Job, s *Supervisor, revised string) {
		t.Helper()
		j := f.waitJob(s, job.ID, 30*time.Second, ended)
		if c := j.Counts; j.State != tenant.JobPartial || c.InstancesWarned != 2 || c.InstancesRefused != 1 {
			t.Fatalf("job %s %+v, want partial with the revised instance refused and the 2 others warned", j.State, c)
		}
		for _, fl := range f.failures(job.ID) {
			want, detail := tenant.FailurePeerWarning, detailHeldByPeer
			if fl.SOPInstanceUID == revised {
				want, detail = tenant.FailurePeerRefused, detailHeldEarlier
			}
			if fl.Code != want || fl.PeerStatus != 0x0111 || fl.Detail != detail {
				t.Errorf("instance %s: %+v, want %s with 0111 and %q", fl.SOPInstanceUID, fl, want, detail)
			}
		}
	}
	revise := func(t *testing.T, f *fixture) string {
		t.Helper()
		files := generated(t, 3, 256)
		uids := sortedUIDs(t, files)
		f.archive("stu-1", seriesFiles{"mr", files})
		i := slices.IndexFunc(files, func(b []byte) bool { return uidOf(t, b) == uids[1] })
		f.replace("mr", uids[1], changed(files[i]))
		return uids[1]
	}
	t.Run("dimse", func(t *testing.T) {
		f := newFixture(t)
		revised := revise(t, f)
		f.addDIMSE("peer", startPeer(t, &dimsePeer{answer: func(string, int) uint16 { return 0x0111 }}))
		job := f.createJob("peer", "stu-1")
		check(t, f, job, f.start(f.config()), revised)
	})
	t.Run("stow", func(t *testing.T) {
		f := newFixture(t)
		f.inst.plain = true
		revised := revise(t, f)
		peer := &webPeer{answer: func(got []string, _ map[string]int) (int, []byte) {
			failed := map[string]uint16{}
			for _, u := range got {
				failed[u] = 0x0111
			}
			return http.StatusConflict, storeAnswer(nil, nil, failed)
		}}
		f.addStow("pacs", startWebPeer(t, peer), func(s *tenant.Sender) { s.STOW.Authentication, s.STOW.SealedCredential = tenant.StowAuthNone, nil })
		job := f.createJob("pacs", "stu-1")
		check(t, f, job, f.start(f.config()), revised)
	})
}

// TestADuplicateIsJudgedByTheStoredRevision guards what a Duplicate SOP
// Instance answer (0111H, PS3.7 Annex C) is judged by: the revision of the
// stored file the send carried, read from its storage key, and whether a
// correction ever replaced the instance's bytes. The first revision of an
// instance never corrected is a warning with its phrase; the first revision
// of one ever corrected (an undone edit restores it), and every later
// revision, is refused with the phrase that says the peer's copy may be an
// earlier one; revision 0, which no stored file has, is refused.
func TestADuplicateIsJudgedByTheStoredRevision(t *testing.T) {
	for _, c := range []struct {
		rev       int
		corrected bool
		kind      resultKind
		code      tenant.JobFailureCode
		detail    string
	}{
		{0, false, resultRefused, tenant.FailurePeerRefused, detailHeldEarlier},
		{1, false, resultWarned, tenant.FailurePeerWarning, detailHeldByPeer},
		{1, true, resultRefused, tenant.FailurePeerRefused, detailHeldEarlier},
		{tenant.MinReplacedRevision, true, resultRefused, tenant.FailurePeerRefused, detailHeldEarlier},
		{tenant.MinReplacedRevision + 5, true, resultRefused, tenant.FailurePeerRefused, detailHeldEarlier},
	} {
		got := judgeDuplicate(warned(statusDuplicate), c.rev, c.corrected)
		if got.kind != c.kind || got.code != c.code || got.status != statusDuplicate || got.detail != c.detail {
			t.Errorf("revision %d corrected %v: %+v, want %v %s with 0111 and %q", c.rev, c.corrected, got, c.kind, c.code, c.detail)
		}
	}
	if got := judgeDuplicate(warned(0xB000), 3, true); got.kind != resultWarned || got.detail != detailWarning {
		t.Errorf("a B000 warning of revision 3: %+v, want it as it was", got)
	}
}
