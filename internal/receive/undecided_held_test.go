// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// refuseHolds makes the database refuse every hold, and decide and write the
// landed file, whose hold is refused.
func (s twoStudies) refuseHolds(l landed) {
	s.t.Helper()
	s.db.holdFails.Store(1 << 30)
	s.wait(l)
}

// takeOnlyMR makes the receiver take the SOP class of the other study only.
func (s twoStudies) takeOnlyMR() {
	s.t.Helper()
	if _, err := s.store.UpdateReceiver(s.ctx, tenant.Receiver{Name: "dimse", DIMSE: tenant.DIMSEReceiver{SOPClasses: []string{"1.2.840.10008.5.1.4.1.1.4"}}},
		[]tenant.ReceiverField{tenant.FieldDIMSESOPClasses}, t0, s.audit(), nil); err != nil {
		s.t.Fatal(err)
	}
	s.clock.Advance(2 * time.Second)
}

// TestAHeldFileOfAReadHeaderHoldsOnlyItsStudy guards a file held for what its
// header says, whose record the database refuses: its study was read, so its own
// study's reception waits and no other. Where the study itself cannot be told
// from the header, every reception waits.
func TestAHeldFileOfAReadHeaderHoldsOnlyItsStudy(t *testing.T) {
	for _, c := range []struct {
		name string
		deid *deidOptions
		// land returns the file, its receiver made to hold it.
		land       func(t *testing.T, s twoStudies) landed
		otherWaits bool
	}{
		{"SOP class not accepted", nil, func(t *testing.T, s twoStudies) landed {
			s.takeOnlyMR()
			return s.land(t, false)
		}, false},
		{"SOP class not accepted, de-identified", &deidOptions{}, func(t *testing.T, s twoStudies) landed {
			s.takeOnlyMR()
			return s.land(t, false)
		}, false},
		{"a series UID not well formed", nil, func(t *testing.T, s twoStudies) landed {
			return s.landBytes(t, withUID(t, 0x0020000E, "1..2"))
		}, false},
		{"another study told than the header's", nil, func(t *testing.T, s twoStudies) landed {
			l := s.land(t, true)
			l.told.StudyUID = "2.25.77"
			return l
		}, false},
		{"a Study Instance UID not well formed", nil, func(t *testing.T, s twoStudies) landed {
			return s.landBytes(t, withUID(t, 0x0020000D, "1..2"))
		}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := openTwoStudies(t, envOptions{deid: c.deid})
			s.refuseHolds(c.land(t, s))
			s.quiets("inside the grace", true, c.otherWaits)
		})
	}
}

// TestAHeldFileKeepsItsPreparedStudysUIDUntilItsRecord guards a file held for
// what its header says, whose record the database keeps refusing: its study is
// known, so it is not given another UID, however long that lasts.
func TestAHeldFileKeepsItsPreparedStudysUIDUntilItsRecord(t *testing.T) {
	var db *faultyDB
	e := newPreparedEnv(t, true, envOptions{manual: true, sopClasses: []string{"1.2.840.10008.5.1.4.1.1.2"}, db: func(s tenant.Pipeline) tenant.Pipeline {
		db = &faultyDB{Pipeline: s}
		return db
	}})
	p := e.prepareMinted("cohort-7", "visit-1", "2.25.10")
	db.holdFails.Store(1 << 30)
	s := twoStudies{env: e, db: db}
	s.wait(s.landBytes(t, withUIDs(t, "2.25.10", "2.25.11", "2.25.111", "20250101")))
	for _, after := range []time.Duration{0, tenant.MaxReleasedWait} {
		e.clock.Advance(after)
		if err := e.giveOther(p.ID, "2.25.10"); fault.KindOf(err) != fault.Precondition || !strings.Contains(fault.Message(err), "arriving") {
			t.Errorf("a bind %v after the record was refused: %v, want refused for files arriving", after, err)
		}
	}
}

// TestAWaitingFileWhoseReceiverIsRemovedIsHeld guards a landed file whose
// receiver is removed before its check could decide it: no check could decide it
// ever, and its prepared study would be kept from another UID for good. It is
// held for a person. Whether the receiver de-identified is no longer known, so
// the record names no UID of the original, and only a receiver that
// de-identifies takes its release.
func TestAWaitingFileWhoseReceiverIsRemovedIsHeld(t *testing.T) {
	for _, c := range []struct {
		name string
		opts *deidOptions
	}{{"de-identified", &deidOptions{}}, {"as received", &deidOptions{asReceived: true}}} {
		t.Run(c.name, func(t *testing.T) {
			s := openTwoStudies(t, envOptions{deid: c.opts})
			s.failOpening()
			l := s.land(t, true)
			s.wait(l)
			if _, err := s.store.DeleteReceiver(s.ctx, "dimse", s.audit(), nil); err != nil {
				t.Fatal(err)
			}
			s.clock.Advance(2 * time.Second)
			again := s.p.batch.recheck(s.ctx)
			s.p.batch.flush(s.ctx, again)
			s.p.batch.done(again)
			held := s.held()
			if len(held) != 1 || !s.p.batch.idle() {
				t.Fatalf("held %+v, want the file, and nothing left waiting", held)
			}
			q := held[0]
			if q.Reason != tenant.QuarantineUnrouted || q.Details["cause"] != tenant.UnroutedReceiverRemoved || !q.ContentKept || !q.Deidentified {
				t.Errorf("held as %s %v, kept %v, de-identified %v; want unrouted, receiver_removed, kept, de-identified",
					q.Reason, q.Details, q.ContentKept, q.Deidentified)
			}
			if q.StudyUID != remapped(l.told.StudyUID) || q.SeriesUID != remapped(l.told.SeriesUID) ||
				q.SOPInstanceUID != remapped(l.told.SOPInstanceUID) || q.SHA256 == l.file.SHA256 {
				t.Errorf("the record holds %s, %s, %s and its checksum as received: %v; want each remapped, the checksum keyed",
					q.StudyUID, q.SeriesUID, q.SOPInstanceUID, q.SHA256 == l.file.SHA256)
			}
		})
	}
}

// TestAFileRequiredDeidentifiedIsNotHeldUnprotected guards the same file where
// its source required it de-identified and the pipeline is given no keys: no
// record could be protected, so none is written and the file waits.
func TestAFileRequiredDeidentifiedIsNotHeldUnprotected(t *testing.T) {
	s := openTwoStudies(t, envOptions{})
	l := s.land(t, false)
	l.receiver, l.told.RequireDeidentified = "gone", true
	s.p.intakeNow(s.ctx, l)
	if held := s.held(); len(held) != 0 || s.p.batch.idle() {
		t.Errorf("held %+v, want no record and the file waiting", held)
	}
}

// TestAReceptionPastMaxOpenWaitsForAFileDecidedSince guards a reception past its
// max open time, which waits for the files handed over before its first quiet
// step past it: one not decided then, and decided since, still counts until its
// row is written. Given a place after the mark it did not, and the reception
// closed just before the row, which opened another reception of the study.
func TestAReceptionPastMaxOpenWaitsForAFileDecidedSince(t *testing.T) {
	s := openTwoStudies(t, envOptions{})
	s.failOpening()
	s.wait(s.land(t, false))
	s.clock.Advance(2 * time.Minute)
	s.quiets("not decided", true, false)
	decided := s.p.batch.recheck(s.ctx)
	if len(decided) != 1 || decided[0].d.received == nil || decided[0].d.received.ReceptionID != s.own {
		t.Fatalf("checked again: %+v, want the file, of its study's open reception", decided)
	}
	if err := s.p.quiet(s.ctx, s.claimQuiet()); err != nil {
		t.Fatal(err)
	}
	if s.stateOf(s.own) != reception.Receiving {
		t.Fatal("the reception was closed while the row of a file it waited for was being written")
	}
	// A file that came after the mark holds no such reception, decided or not:
	// a sender that never stops would keep it open for ever.
	s.failOpening()
	s.wait(s.land(t, false))
	s.p.batch.flush(s.ctx, decided)
	s.p.batch.done(decided)
	if later := s.p.batch.recheck(s.ctx); len(later) != 1 || later[0].d.received == nil {
		t.Fatalf("checked again: %+v, want the later file received", later)
	}
	if err := s.p.quiet(s.ctx, s.claimQuiet()); err != nil {
		t.Fatal(err)
	}
	if s.stateOf(s.own) == reception.Receiving {
		t.Error("the reception still receives for a file that came after its mark")
	}
}

// TestAFileOfAClosedReceptionKeepsItsFirstFailure guards the grace of a file that
// waited, was decided for a reception closed since, and whose row in the study's
// next one is refused: counted from the first failure, not afresh from there.
func TestAFileOfAClosedReceptionKeepsItsFirstFailure(t *testing.T) {
	var (
		s    twoStudies
		adds int
	)
	s = openTwoStudies(t, envOptions{hook: func(point string) {
		if point != "batch.before-add" {
			return
		}
		// The first write finds the reception closed; the second, of the
		// study's next reception, is refused.
		if adds++; adds == 2 {
			s.db.addFails.Store(1)
		}
	}})
	s.failOpening()
	s.wait(s.land(t, false))
	first := s.p.now()
	s.clock.Advance(DefaultRetryGrace / 2)
	decided := s.p.batch.recheck(s.ctx)
	// Closed behind the decision, as by a quiet step that did not wait.
	if _, err := s.store.StepReception(s.ctx, tenant.ReceptionStep{ID: s.own, From: reception.Receiving, Event: reception.Quiet, At: s.p.now()}, nil); err != nil {
		t.Fatal(err)
	}
	s.p.batch.flush(s.ctx, decided)
	s.p.batch.done(decided)
	if len(s.p.batch.retry) != 1 || s.p.batch.retry[0].undecided {
		t.Fatalf("waiting: %+v, want the file, decided for the next reception; the test would prove nothing", s.p.batch.retry)
	}
	if got := s.p.batch.retry[0].since; !got.Equal(first) {
		t.Errorf("the grace is counted from %v, want the first failure, %v", got, first)
	}
}

// landBytes lands the bytes as a file whose source told nothing of it.
func (s twoStudies) landBytes(t *testing.T, b []byte) landed {
	t.Helper()
	f, err := s.p.area.Land(s.ctx, "dimse", bytesReader(b), 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	return landed{file: f, receiver: "dimse"}
}

// withUID returns the CT study's second file with the UID of the tag replaced.
func withUID(t *testing.T, tg tag.Tag, v string) []byte {
	t.Helper()
	return rewrite(t, corpus(t, studyFiles[1]), "", func(ds *dataset.Dataset) {
		elem, ok := ds.Get(tg)
		if !ok {
			t.Fatalf("the file has no %v", tg)
		}
		elem.SetValue([]byte(v))
	})
}
