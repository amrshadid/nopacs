// SPDX-License-Identifier: Apache-2.0

package qr

import (
	"context"
	"errors"
	"math"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/receive/sidecar"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The transfer syntaxes the tests name.
const (
	explicitLE = "1.2.840.10008.1.2.1"
	implicitLE = "1.2.840.10008.1.2"
	jpeg2000   = "1.2.840.10008.1.2.4.90"
)

// TestRunCountsByThePeersAnswer guards that a retrieve's job and audit
// entry count each instance as the DICOM library reports its
// sub-operation, as the Failed SOP Instance UID List does: Success sent; a
// warning (0001, Bxxx) warned and listed as one; a failure status, no
// context, an undecodable syntax, an unreachable destination, a cancel, the
// requestor gone and a failed send refused, each listed with a fixed
// phrase; and the syntaxes instances went out in other than their stored
// one counted in the entry.
func TestRunCountsByThePeersAnswer(t *testing.T) {
	st := &fakeStore{}
	s := runService(t, st, 1)
	outcomes := []Outcome{
		{Status: 0x0000, TransferSyntaxUID: explicitLE},
		{Status: 0x0000, TransferSyntaxUID: explicitLE},
		{Status: 0x0001, TransferSyntaxUID: explicitLE},
		{Status: 0xB007, TransferSyntaxUID: implicitLE},
		{Status: 0xA700, TransferSyntaxUID: explicitLE},
		{NotSent: NoContext},
		{NotSent: Undecodable},
		{NotSent: DestinationUnreachable},
		{NotSent: Canceled},
		{NotSent: RequestorGone},
		{NotSent: SendFailed},
	}
	rv := plannedRetrieval(s, st, len(outcomes))
	rv.Transcode = true
	for i := range rv.items {
		rv.items[i].syntax = jpeg2000
		rv.items[i].in.SOPInstanceUID = "1.2.3." + strconv.Itoa(i+1)
	}
	i := 0
	if err := s.Run(t.Context(), rv, func(it Item) error {
		it.Done(outcomes[i])
		it.Done(outcomes[i]) // a second report of one item counts once
		i++
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var sent, warned, refused int64
	var failures []tenant.JobFailure
	for _, p := range st.progress {
		sent, warned, refused = sent+p.Sent, warned+p.Warned, refused+p.Refused
		failures = append(failures, p.Failures...)
	}
	if sent != 2 || warned != 2 || refused != 7 {
		t.Errorf("counted %d sent, %d warned, %d refused; want 2, 2 and 7", sent, warned, refused)
	}
	want := []struct {
		code   tenant.JobFailureCode
		status int32
		detail string
	}{
		{tenant.FailurePeerWarning, 0x0001, whyPeerWarning},
		{tenant.FailurePeerWarning, 0xB007, whyPeerWarning},
		{tenant.FailurePeerRefused, 0xA700, whyPeerRefused},
		{tenant.FailureClassNotAccepted, 0, whyNoClassContext},
		{tenant.FailureSyntaxNotAccepted, 0, whyUndecoded},
		{tenant.FailurePeerUnaccounted, 0, whyDestination},
		{tenant.FailurePeerUnaccounted, 0, whyCanceled},
		{tenant.FailurePeerUnaccounted, 0, whyAssociationEnded},
		{tenant.FailurePeerUnaccounted, 0, whyNotSent},
	}
	if len(failures) != len(want) {
		t.Fatalf("listed %d failures, want %d: %+v", len(failures), len(want), failures)
	}
	for k, w := range want {
		f := failures[k]
		if f.Code != w.code || f.PeerStatus != w.status || f.Detail != w.detail || f.TransferSyntaxUID != jpeg2000 || f.Validate() != nil {
			t.Errorf("failure %d: %+v, want %s %#x %q", k, f, w.code, w.status, w.detail)
		}
	}
	a := st.audits[0]
	if a.Details[detailSent] != "2" || a.Details[detailWarned] != "2" || a.Details[detailRefused] != "7" ||
		a.Details[detailTranscoded] != explicitLE+"=3,"+implicitLE+"=1" || a.Validate() != nil {
		t.Errorf("the audit entry's details %v", a.Details)
	}
	if e := st.ended[0]; e.State != tenant.JobPartial {
		t.Errorf("a retrieve with sent and refused instances ended %+v", e)
	}
}

// TestRunNamesThePlannedStudies guards the study participants of a DIMSE
// retrieve's audit message (PS3.15 A.5.3.7): its entry names each study it
// planned, by the archive's labels, once each in the order first met, and
// counts them all; an entry is still valid at the master's bounds.
func TestRunNamesThePlannedStudies(t *testing.T) {
	st := &fakeStore{}
	s := runService(t, st, 1)
	rv := plannedRetrieval(s, st, 4)
	paths := [][2]string{{"pat-1", "st-1"}, {"pat-1", "st-2"}, {"pat-1", "st-1"}, {"pat-2", "st-9"}}
	for i, p := range paths {
		rv.items[i].path.Patient, rv.items[i].path.Study, rv.items[i].path.Series = p[0], p[1], "se-1"
	}
	if err := s.Run(t.Context(), rv, func(it Item) error {
		it.Done(Outcome{Status: 0x0000, TransferSyntaxUID: explicitLE})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	a := st.audits[0]
	if a.Details[detailStudies] != "pat-1/st-1,pat-1/st-2,pat-2/st-9" || a.Details[detailStudiesTotal] != "3" || a.Validate() != nil {
		t.Errorf("the retrieve's entry names its studies as %q (%q in all), valid: %v", a.Details[detailStudies], a.Details[detailStudiesTotal], a.Validate())
	}
}

// TestRunWaitsForTheLastOutcome guards the end of a retrieve: its job is
// ended only once the library has reported the outcome of the last
// instance it took, however long after it was taken that comes, so the
// last instance is counted as the peer answered it, not left remaining or
// guessed from a read.
func TestRunWaitsForTheLastOutcome(t *testing.T) {
	st := &fakeStore{}
	s := runService(t, st, 1)
	s.seams.closeWait = time.Minute
	rv := plannedRetrieval(s, st, 2)
	if err := s.Run(t.Context(), rv, func(it Item) error {
		go func() {
			time.Sleep(200 * time.Millisecond)
			it.Done(Outcome{Status: 0x0000, TransferSyntaxUID: explicitLE})
		}()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if e, a := st.ended[0], st.audits[0]; e.State != tenant.JobDone || a.Details[detailSent] != "2" {
		t.Errorf("ended %+v with %v before the last outcome came", e, a.Details)
	}
}

// TestAMoveOrGetPutsTheTranscodeBoundOnEachItem guards transcode.max-bytes
// as the library is told it: a C-MOVE and a C-GET that may convert each
// hand every item the bound, so the library fails an instance past it alone
// (PS3.4 C.4.2.1.5), and a retrieve that may not convert hands none; and an
// instance the library reports too large is listed failed with its own
// phrase, not sent as stored in its place.
func TestAMoveOrGetPutsTheTranscodeBoundOnEachItem(t *testing.T) {
	for _, c := range []struct {
		name      string
		get, tr   bool
		wantBound int64
	}{
		{"move", false, true, 1 << 20},
		{"get", true, true, 1 << 20},
		{"move never converting", false, false, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			st := &fakeStore{}
			s := runService(t, st, 1)
			rv := plannedRetrieval(s, st, 1)
			rv.r.Get, rv.Transcode, rv.transcodeMax = c.get, c.tr, 1<<20
			if c.get {
				rv.Destination = tenant.Sender{}
			}
			var bound int64 = -1
			if err := s.Run(t.Context(), rv, func(it Item) error {
				bound = it.MaxBytes
				it.Done(Outcome{NotSent: TooLarge})
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if bound != c.wantBound {
				t.Errorf("the item carries bound %d, want %d", bound, c.wantBound)
			}
			if len(st.progress) == 0 || len(st.progress[0].Failures) != 1 {
				t.Fatalf("progress %+v", st.progress)
			}
			if f := st.progress[0].Failures[0]; f.Code != tenant.FailureTooLargeToTranscode || f.Detail != whyTooLarge {
				t.Errorf("the failure is listed %+v", f)
			}
		})
	}
}

// TestDecodedSizeFromTheHeader guards the size an instance's pixels take
// decoded, read from its metadata line's image attributes: a product of
// rows, columns, frames, samples and whole bytes of bits allocated; zero
// when one is missing; and the largest size, not a wrapped one, when a
// header claims more than an int64 holds.
func TestDecodedSizeFromTheHeader(t *testing.T) {
	for _, c := range []struct {
		rows, columns, frames, samples, bits, want int64
	}{
		{512, 512, 1, 1, 16, 512 * 512 * 2},
		{600, 800, 700, 3, 8, 600 * 800 * 700 * 3},
		{64, 64, 1, 1, 12, 64 * 64 * 2},
		{0, 512, 1, 1, 16, 0},
		{65535, 65535, math.MaxInt32, 3, 64, math.MaxInt64},
	} {
		if got := sidecar.DecodedSize(c.rows, c.columns, c.frames, c.samples, c.bits); got != c.want {
			t.Errorf("DecodedSize%v = %d, want %d", []int64{c.rows, c.columns, c.frames, c.samples, c.bits}, got, c.want)
		}
	}
}

// TestMovesTakeNoPlaceAmongTheTranscodes guards C-MOVEs that may convert,
// more of them at once than transcode.max-concurrent: each runs, none is
// refused out of resources, and no place among the server's transcodes is
// held while they send.
func TestMovesTakeNoPlaceAmongTheTranscodes(t *testing.T) {
	const moves = 3
	st := &fakeStore{}
	s := runService(t, st, moves)
	slots := &checkedread.Slots{Decodes: func() (int64, int) { return 1 << 30, 1 }}
	s.cfg.Reads = slots
	s.seams.decodeWait = 20 * time.Millisecond
	var ids atomic.Int64
	s.cfg.NewID = func() string { return "id" + strconv.FormatInt(ids.Add(1), 10) }
	var arrived sync.WaitGroup
	arrived.Add(moves)
	all := make(chan struct{})
	go func() { arrived.Wait(); close(all) }()
	errs := make(chan error, moves)
	held := make(chan int, moves)
	for range moves {
		rv := plannedRetrieval(s, st, 1)
		rv.Transcode, rv.transcodeMax = true, 1<<30
		go func() {
			sent := false
			errs <- s.Run(t.Context(), rv, func(it Item) error {
				if !sent {
					sent = true
					arrived.Done()
				}
				select {
				case <-all:
				case <-time.After(5 * time.Second):
				}
				held <- slots.DecodesHeld()
				it.Done(Outcome{NotSent: SendFailed})
				return nil
			})
		}()
	}
	for range moves {
		if err := <-errs; err != nil {
			t.Errorf("a move past transcode.max-concurrent was answered %v", err)
		}
	}
	select {
	case <-all:
	default:
		t.Fatal("not every move reached its sending at once")
	}
	close(held)
	for h := range held {
		if h != 0 {
			t.Errorf("a move holds %d places among the transcodes while it sends", h)
		}
	}
}

// TestAGetHoldsAPlaceAmongTheTranscodesPerInstance guards the server's bound
// on instances held decoded: a C-GET converting several instances with
// room for one never holds two at once, each place is held from the open
// of its instance until its outcome, and an instance that finds none free
// within the wait fails alone, listed as not served for want of a place,
// while one the requestor takes as stored takes none.
func TestAGetHoldsAPlaceAmongTheTranscodesPerInstance(t *testing.T) {
	st := &fakeStore{}
	s := runService(t, st, 1)
	// No stored read is open for any instance (the server holds none free):
	// the place is taken before the read, so each open fails after taking it.
	slots := &checkedread.Slots{Decodes: func() (int64, int) { return 1 << 30, 1 },
		Limits: func() (int, int) { return 0, 0 }}
	s.cfg.Reads = slots
	s.seams.decodeWait = 20 * time.Millisecond
	rv := plannedRetrieval(s, st, 4)
	rv.r.Get, rv.Transcode, rv.transcodeMax, rv.Destination = true, true, 1<<30, tenant.Sender{}
	for i := range rv.items {
		rv.items[i].syntax = jpeg2000
	}
	most, n := 0, 0
	var openErrs []error
	if err := s.Run(t.Context(), rv, func(it Item) error {
		n++
		switch n {
		case 3:
			// The requestor accepted the stored syntax: no place is taken.
			_, err := it.Open(t.Context(), true)
			openErrs = append(openErrs, err)
			if h := slots.DecodesHeld(); h != 0 {
				t.Errorf("an instance sent as stored holds %d places", h)
			}
		case 4:
			// Another transcode holds the only place: this instance waits
			// its bound and fails alone.
			give, err := slots.TakeDecode(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer give()
			_, err = it.Open(t.Context(), false)
			openErrs = append(openErrs, err)
		default:
			_, err := it.Open(t.Context(), false)
			openErrs = append(openErrs, err)
			most = max(most, slots.DecodesHeld())
			if h := slots.DecodesHeld(); h != 1 {
				t.Errorf("a converted instance holds %d places once opened", h)
			}
		}
		it.Done(Outcome{NotSent: SendFailed})
		if h := slots.DecodesHeld(); n != 4 && h != 0 {
			t.Errorf("%d places are held after instance %d's outcome", h, n)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if most != 1 {
		t.Errorf("most places held at once: %d", most)
	}
	if len(openErrs) != 4 || openErrs[3] == nil || !errors.Is(openErrs[3], context.DeadlineExceeded) {
		t.Errorf("the instance with no free place opened with %v", openErrs)
	}
	found := false
	for _, p := range st.progress {
		for _, f := range p.Failures {
			if f.Detail == whyNoDecodeSlot && f.Code == tenant.FailureNotOnline {
				found = true
			}
		}
	}
	if !found {
		t.Errorf("no failure with %q in %+v", whyNoDecodeSlot, st.progress)
	}
}
