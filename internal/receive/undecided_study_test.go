// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// twoStudies is a pipeline run by hand, with a reception open for each of two
// studies, both past their quiet period with their quiet units due.
type twoStudies struct {
	*env
	db *faultyDB
	// own is the reception of the CT study, whose next file the tests make
	// wait, and other that of the MR study.
	own, other string
}

// openTwoStudies returns a twoStudies over an env of opts, after running each
// of before on it.
func openTwoStudies(t *testing.T, opts envOptions, before ...func(*env)) twoStudies {
	t.Helper()
	s := twoStudies{}
	opts.manual = true
	opts.db = func(p tenant.Pipeline) tenant.Pipeline {
		s.db = &faultyDB{Pipeline: p}
		return s.db
	}
	s.env = newEnv(t, opts)
	for _, f := range before {
		f(s.env)
	}
	s.own, s.other = s.openStudy(studyFiles[0]), s.openStudy("MR_small.dcm")
	s.clock.Advance(20 * time.Second)
	return s
}

// openStudy writes the row of a study's first file and returns its reception.
func (s twoStudies) openStudy(name string) string {
	s.t.Helper()
	f := s.landChecked(name).d.received
	if _, err := s.store.AddReceivedFiles(s.ctx, []tenant.ReceivedFile{*f}, s.p.now(), nil); err != nil {
		s.t.Fatal(err)
	}
	return f.ReceptionID
}

// land lands the CT study's second file, as a source that told its UIDs when
// told is set.
func (s twoStudies) land(t *testing.T, told bool) landed {
	t.Helper()
	b := corpus(t, studyFiles[1])
	f, err := s.p.area.Land(s.ctx, "dimse", bytesReader(b), 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	l := landed{file: f, receiver: "dimse"}
	if told {
		l.told.StudyUID, l.told.SeriesUID, l.told.SOPInstanceUID = fileUIDs(t, b)
		l.told.SOPClassUID = "1.2.840.10008.5.1.4.1.1.2"
	}
	return l
}

// failOpening makes the next check of a file of the CT study end in an error
// at its reception, after its header was read and its study placed.
func (s twoStudies) failOpening() {
	s.p.receptions.drop(s.own)
	s.db.openFails.Store(1)
}

// wait checks the landed file and requires that the check could not decide it.
func (s twoStudies) wait(l landed) {
	s.t.Helper()
	s.p.intakeNow(s.ctx, l)
	if n := len(s.p.batch.undecided["dimse"]); n != 1 {
		s.t.Fatalf("%d undecided files, want 1; the test would prove nothing", n)
	}
}

// quiets runs the quiet unit due now of each of the two receptions and
// requires which of them still receive.
func (s twoStudies) quiets(what string, ownWaits, otherWaits bool) {
	s.t.Helper()
	for range 2 {
		w, err := s.store.ClaimWork(s.ctx, kindQuiet, "test-worker", s.p.now(), 10*time.Minute)
		if err != nil {
			s.t.Fatalf("%s: no quiet unit is due: %v", what, err)
		}
		if err := s.p.quiet(s.ctx, w); err != nil {
			s.t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name, id string
		waits    bool
	}{{"the file's own reception", s.own, ownWaits}, {"the other study's reception", s.other, otherWaits}} {
		if got := s.stateOf(c.id) == reception.Receiving; got != c.waits {
			s.t.Errorf("%s: %s still receives: %v, want %v", what, c.name, got, c.waits)
		}
	}
}

// joins checks the waiting file again, now that the database answers, and
// requires it in its own study's reception.
func (s twoStudies) joins() {
	s.t.Helper()
	again := s.p.batch.recheck(s.ctx)
	if len(again) != 1 || again[0].d.received == nil || again[0].d.received.ReceptionID != s.own {
		s.t.Fatalf("checked again: %+v, want the file, of its study's open reception", again)
	}
	s.p.batch.flush(s.ctx, again)
	s.p.batch.done(again)
	if r, _, err := s.store.Reception(s.ctx, s.own); err != nil || r.Counts.FilesReceived != 2 {
		s.t.Fatalf("the reception holds %d files (%v), want 2", r.Counts.FilesReceived, err)
	}
}

// TestAnUndecidedFileHoldsOnlyItsStudy guards which receptions wait for a
// landed file whose check read its header and then failed: its own study's,
// which must not close without it, and no other study's of the receiver, which
// closed up to the whole retry grace late. At a receiver that de-identifies
// the receptions are of remapped UIDs, and a source that told the original one
// must not leave the file's own reception to close without it.
func TestAnUndecidedFileHoldsOnlyItsStudy(t *testing.T) {
	for _, c := range []struct {
		name string
		deid *deidOptions
		told bool
	}{
		{"as received, study not told", nil, false},
		{"as received, study told", nil, true},
		{"de-identified, study not told", &deidOptions{}, false},
		{"de-identified, study told", &deidOptions{}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := openTwoStudies(t, envOptions{deid: c.deid})
			s.failOpening()
			s.wait(s.land(t, c.told))
			s.quiets("inside the grace", true, false)
			s.joins()
		})
	}
}

// TestAResultNotLookedUpHoldsOnlyItsStudy guards a result whose join could not be
// judged, at a receiver that joins results to archived studies: its rows will
// hold the study's UID as received or remapped, so a reception of either waits
// and no other.
func TestAResultNotLookedUpHoldsOnlyItsStudy(t *testing.T) {
	s := openTwoStudies(t, envOptions{deid: &deidOptions{}})
	s.setJoin(true, tenant.JoinUnknownNewStudy)
	s.db.lookupFails.Store(1)
	l := s.land(t, false)
	s.wait(l)
	study, _, _ := fileUIDs(t, corpus(t, studyFiles[1]))
	if !s.p.batch.awaiting("a reception of the archived study", "dimse", study, true, false) {
		t.Error("the reception of the study's UID as received does not wait")
	}
	s.quiets("the lookup failed", true, false)
	s.joins()
}

// TestAnUndecidedFileCheckedAgainIsKnownBetter guards a file whose first check
// failed before its header was read: every reception waits for it then, and
// once a later check reads the header and fails after it, only its own study's
// does. The grace is counted from the first failure all the same: past it, its
// own study's reception closes too.
func TestAnUndecidedFileCheckedAgainIsKnownBetter(t *testing.T) {
	s := openTwoStudies(t, envOptions{})
	s.db.receiverFails.Store(1)
	s.wait(s.land(t, false))
	s.quiets("the header not read", true, true)
	s.clock.Advance(DefaultRetryGrace / 2)
	s.failOpening()
	if again := s.p.batch.recheck(s.ctx); len(again) != 0 {
		t.Fatalf("decided: %+v; the test would prove nothing", again)
	}
	s.quiets("the header read", true, false)
	s.clock.Advance(DefaultRetryGrace / 2)
	if err := s.p.quiet(s.ctx, s.claimQuiet()); err != nil {
		t.Fatal(err)
	}
	if s.stateOf(s.own) == reception.Receiving {
		t.Error("the file's own reception still receives a whole grace after the first failure")
	}
}

// TestAnUndecidedFileOfNoKnownStudyHoldsAll guards every case where the study a
// file's rows will hold is not certain: each reception of its receiver waits,
// since one may be the file's own and would close without it.
func TestAnUndecidedFileOfNoKnownStudyHoldsAll(t *testing.T) {
	t.Run("the header cannot be read", func(t *testing.T) {
		s := openTwoStudies(t, envOptions{})
		l := s.land(t, false)
		if err := s.p.area.Remove(l.file.Path); err != nil {
			t.Fatal(err)
		}
		s.wait(l)
		s.quiets("no header", true, true)
	})
	t.Run("the study told, its remapped UID not known", func(t *testing.T) {
		s := openTwoStudies(t, envOptions{deid: &deidOptions{}})
		s.db.receiverFails.Store(1)
		s.wait(s.land(t, true))
		s.quiets("the receiver not read", true, true)
		s.joins()
	})
	t.Run("the receiver de-identifies since", func(t *testing.T) {
		s := openTwoStudies(t, envOptions{deid: &deidOptions{asReceived: true}})
		s.failOpening()
		s.wait(s.land(t, false))
		if _, err := s.store.UpdateReceiver(s.ctx, tenant.Receiver{Name: "dimse", Profile: testProfile},
			[]tenant.ReceiverField{tenant.FieldDeidentification}, t0, s.audit(), nil); err != nil {
			t.Fatal(err)
		}
		s.clock.Advance(2 * time.Second)
		s.quiets("the receiver changed", true, true)
	})
	t.Run("the receiver is gone since", func(t *testing.T) {
		s := openTwoStudies(t, envOptions{})
		s.failOpening()
		s.wait(s.land(t, false))
		if _, err := s.store.DeleteReceiver(s.ctx, "dimse", s.audit(), nil); err != nil {
			t.Fatal(err)
		}
		// Past both the receiver's cached row and the default quiet period,
		// which applies now.
		s.clock.Advance(2 * tenant.DefaultQuietPeriod)
		s.quiets("the receiver removed", true, true)
	})
}

// TestAnUndecidedFileOfAPreparedStudyHoldsItsStudy guards a file of a study
// prepared before it arrives: the record gives its files their labels and
// never another Study Instance UID, so the file's own reception waits for it
// and the other study's does not.
func TestAnUndecidedFileOfAPreparedStudyHoldsItsStudy(t *testing.T) {
	study, _, _ := fileUIDs(t, corpus(t, studyFiles[1]))
	s := openTwoStudies(t, envOptions{deid: &deidOptions{asReceived: true}}, func(e *env) { e.prepare("cohort-7", "visit-1", study) })
	s.failOpening()
	s.wait(s.land(t, false))
	s.quiets("a prepared study", true, false)
	s.joins()
}

// TestAHoldThatIsNeverWrittenStopsHoldingReceptions guards a file decided held
// whose record the database keeps refusing: it is checked and refused again at
// each retry, and the grace is counted from the first refusal, not the latest,
// which would keep receptions open for ever.
func TestAHoldThatIsNeverWrittenStopsHoldingReceptions(t *testing.T) {
	s := openTwoStudies(t, envOptions{})
	s.db.holdFails.Store(1 << 30)
	f, err := s.p.area.Land(s.ctx, "dimse", bytesReader([]byte("not a DICOM file")), 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	s.wait(landed{file: f, receiver: "dimse"})
	s.quiets("inside the grace", true, true)
	s.clock.Advance(DefaultRetryGrace)
	again := s.p.batch.recheck(s.ctx)
	if len(again) != 1 || again[0].d.hold == nil {
		t.Fatalf("checked again: %+v, want the file held", again)
	}
	s.p.batch.flush(s.ctx, again)
	s.p.batch.done(again)
	s.quiets("past the grace", false, false)
	if s.p.batch.idle() {
		t.Error("the file was dropped; it stays on the retry list")
	}
}
