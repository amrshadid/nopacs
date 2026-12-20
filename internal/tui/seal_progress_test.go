// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// TestSealVerifyRunsPageByPage guards the verification of a long log at three
// sizes: it asks page after page, each from the seq the last answered, and
// the verdict adds every page's counts.
func TestSealVerifyRunsPageByPage(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, func(f *fakeserver.Server) {
			addAuditMix(f)
			f.SetVerifyAnswer(&v1.VerifyAuditResponse{Intact: true, EntriesChecked: 100, CheckpointsChecked: 2}, 3)
		})
		r.key("4", "v")
		r.expect("Audit seal of the installation")
		reqs := r.fake.VerifyRequests()
		if len(reqs) != 4 {
			t.Fatalf("the log was verified in %d calls, want 4 pages", len(reqs))
		}
		for i := 1; i < len(reqs); i++ {
			if reqs[i].GetFromSeq() <= reqs[i-1].GetFromSeq() {
				t.Errorf("page %d asks from seq %d, not past the last page's %d", i, reqs[i].GetFromSeq(), reqs[i-1].GetFromSeq())
			}
		}
		r.expect("Status", "● verified: 112 entries, 5 checkpoints")
	})
}

// TestSealVerifyShowsProgressAndStopsBetweenPages guards what the screen says
// while pages are still to come and after esc stops it: the counts so far and
// that a stopped verification is no verdict. It drives the screen's updates
// directly, since a rig runs a chain of calls to its end.
func TestSealVerifyShowsProgressAndStopsBetweenPages(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, addAuditMix)
		c := r.m.c
		s, _ := newSealVerify(c, installationScope())
		page := &v1.VerifyAuditResponse{Intact: true, EntriesChecked: 50, CheckpointsChecked: 1, NextSeq: 51}
		next, cmd := s.update(c, sealPageMsg{res: page, from: 0})
		if cmd == nil {
			t.Fatal("a page with a next seq asked for no more")
		}
		running := strings.Join(next.view(c), "\n")
		for _, want := range []string{"verifying", "50 entries, 1 checkpoints, in 1 page(s)", "esc stops it"} {
			if !strings.Contains(running, want) {
				t.Errorf("the progress does not say %q:\n%s", want, running)
			}
		}
		if strings.Contains(running, "Status") {
			t.Errorf("a verification still running gives a verdict:\n%s", running)
		}
		if ks := next.keys(); len(ks) != 1 || ks[0].key != "esc" {
			t.Errorf("a running verification offers %v, want only esc", ks)
		}
		stopped, _ := next.update(c, canceledMsg{})
		out := strings.Join(stopped.view(c), "\n")
		for _, want := range []string{"stopped", "no verdict on the whole log", "50 entries"} {
			if !strings.Contains(out, want) {
				t.Errorf("a stopped verification does not say %q:\n%s", want, out)
			}
		}
		again, cmd := stopped.update(c, reloadMsg{})
		if cmd == nil || !strings.Contains(strings.Join(again.view(c), "\n"), "verifying") {
			t.Errorf("ctrl+r after a stop did not start it again")
		}
	})
}

// TestSealVerifyFailureIsNoVerdict guards a verification that ends early: a
// page the server fails, or an answer whose next seq does not move forward,
// is drawn as a failure with no verdict (the totals so far would read "Status:
// verified"), says why on the screen itself, and ctrl+r or v, the keys the screen
// names, verify again from the first entry, also after a stop.
func TestSealVerifyFailureIsNoVerdict(t *testing.T) {
	r := newRig(t, 120, 40, addAuditMix)
	c := r.m.c
	s, _ := newSealVerify(c, installationScope())
	page := &v1.VerifyAuditResponse{Intact: true, EntriesChecked: 50, CheckpointsChecked: 1, NextSeq: 51}
	mid, _ := s.update(c, sealPageMsg{res: page, from: 0})

	failed, _ := mid.update(c, failMsg{err: fault.New(fault.Unavailable, "the database did not answer")})
	out := strings.Join(failed.view(c), "\n")
	for _, want := range []string{"failed", "the database did not answer", "no verdict on the whole log", "50 entries"} {
		if !strings.Contains(out, want) {
			t.Errorf("a failed verification does not say %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Status") {
		t.Errorf("a failed verification draws a verdict from the pages before it:\n%s", out)
	}

	back := &v1.VerifyAuditResponse{Intact: true, EntriesChecked: 5, NextSeq: 10}
	stuck, cmd := mid.update(c, sealPageMsg{res: back, from: 51})
	if cmd != nil {
		t.Errorf("an answer that does not go forward is reported by a command the program drops: %T", cmd())
	}
	out = strings.Join(stuck.view(c), "\n")
	if !strings.Contains(out, "failed") || strings.Contains(out, "Status") {
		t.Errorf("an answer that does not go forward is not drawn as a failure:\n%s", out)
	}

	for _, k := range []string{"ctrl+r"} {
		again, cmd := failed.update(c, keyMsg(k))
		if cmd == nil || !strings.Contains(strings.Join(again.view(c), "\n"), "verifying") {
			t.Errorf("%s after a failure did not verify again", k)
		}
	}
	stopped, _ := mid.update(c, canceledMsg{})
	if _, cmd := stopped.update(c, keyMsg("ctrl+r")); cmd == nil {
		t.Error("ctrl+r after a stop did not verify again")
	}
}

// TestSealVerifyRunsAgainAfterVerdict guards the key a whole verification
// offers: v verifies the log again from its first entry.
func TestSealVerifyRunsAgainAfterVerdict(t *testing.T) {
	r := newRig(t, 120, 40, addAuditMix)
	r.key("4", "v")
	r.expect("Audit seal of the installation", "Status")
	before := len(r.fake.VerifyRequests())
	r.key("v")
	r.expect("Status")
	if after := len(r.fake.VerifyRequests()); after <= before {
		t.Errorf("v on a finished verification asked the server %d more times, want at least one", after-before)
	}
}

// TestSealLinesSayWhatWasVerified guards the verdict lines of the audit
// panel: a log with nothing sealed reads "nothing verified yet" and not as a
// success, the unsealed caveat appears only when entries wait, and a broken
// log says how many problems it has.
func TestSealLinesSayWhatWasVerified(t *testing.T) {
	r := newRig(t, 120, 40, addAuditMix)
	c := r.m.c
	text := func(res *v1.VerifyAuditResponse) string {
		var b strings.Builder
		for _, p := range sealLines(c, res) {
			b.WriteString(p.label + ": " + p.value + "\n")
		}
		return b.String()
	}
	for name, tc := range map[string]struct {
		res    *v1.VerifyAuditResponse
		want   string
		absent string
	}{
		"nothing sealed, entries waiting": {&v1.VerifyAuditResponse{Intact: true, UnsealedEntries: 9}, "Status: nothing verified yet: no entry is sealed (9 waiting for the next seal)\n", ""},
		"sealed, none waiting":            {&v1.VerifyAuditResponse{Intact: true, EntriesChecked: 7, CheckpointsChecked: 1}, "Status: verified: 7 entries, 1 checkpoint\n", "Unsealed"},
		"sealed, some waiting":            {&v1.VerifyAuditResponse{Intact: true, EntriesChecked: 7, CheckpointsChecked: 1, UnsealedEntries: 2}, "Unsealed: 2 (sealed at the next pass", ""},
		"broken":                          {&v1.VerifyAuditResponse{Intact: false, EntriesChecked: 7, Problems: []*v1.AuditVerifyProblem{{Seq: 3}, {Seq: 4}}}, "Status: NOT intact: 2 problems\n", "verified:"},
	} {
		out := text(tc.res)
		if !strings.Contains(out, tc.want) || (tc.absent != "" && strings.Contains(out, tc.absent)) {
			t.Errorf("%s: lines are\n%s", name, out)
		}
	}
}
