// SPDX-License-Identifier: Apache-2.0

package qr

import (
	"bytes"
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/receive/header"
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

// TestATranscodeTooLargeIsRefused guards transcode.max-bytes: a C-GET's
// instance larger than it (by its stored bytes or its pixels decoded) for
// which the requestor accepted no context of its stored syntax is refused
// as it is opened, before the library could read it whole, with its own
// phrase; and a C-MOVE holding a larger instance is planned without
// transcoding, since its destination's contexts are not seen before an
// instance is read.
func TestATranscodeTooLargeIsRefused(t *testing.T) {
	st := &fakeStore{}
	s := runService(t, st, 1)
	rv := plannedRetrieval(s, st, 1)
	rv.r.Get, rv.Transcode, rv.transcodeMax, rv.Destination = true, true, 1<<20, tenant.Sender{}
	rv.items[0].syntax, rv.items[0].decoded = jpeg2000, 64<<20
	var openErr error
	if err := s.Run(t.Context(), rv, func(it Item) error {
		_, openErr = it.Open(t.Context(), false)
		it.Done(Outcome{NotSent: SendFailed})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(openErr, errTooLargeToTranscode) {
		t.Errorf("an instance too large to decode for the requestor opened with %v", openErr)
	}
	if len(st.progress) == 0 || len(st.progress[0].Failures) != 1 {
		t.Fatalf("progress %+v", st.progress)
	}
	if f := st.progress[0].Failures[0]; f.Code != tenant.FailureTooLargeToTranscode || f.Detail != whyTooLarge {
		t.Errorf("the refusal is listed %+v", f)
	}
	small := planned{in: tenant.SeriesInstance{Size: 10}}
	big := planned{in: tenant.SeriesInstance{Size: 10}, decoded: 2 << 20}
	if !transcodes(false, []planned{small}, 1<<20) || transcodes(false, []planned{small, big}, 1<<20) || !transcodes(true, []planned{big}, 1<<20) {
		t.Error("a move transcodes with an instance past the bound, or a get does not")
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

// TestDecodedSizeOfACompressedFile guards the size read from a stored
// file's header for a line that does not record it: a three-frame JPEG
// image decodes to rows x columns x samples x frames bytes, far more than
// it is stored in, so a move past transcode.max-bytes by that size sends
// as stored; a file whose header cannot be read is unknown (0).
func TestDecodedSizeOfACompressedFile(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "receive", "testdata", "jpeg_3frame_nobot.dcm"))
	if err != nil {
		t.Fatal(err)
	}
	got := decodedOfFile(bytes.NewReader(b), int64(len(b)))
	h, err := header.Read(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	ds, err := h.Values()
	if err != nil {
		t.Fatal(err)
	}
	px, err := ds.GetPixelDataInfo()
	if err != nil {
		t.Fatal(err)
	}
	want := int64(px.Rows) * int64(px.Columns) * int64(px.SamplesPerPixel) * int64(max(px.NumberOfFrames, 1)) * int64((px.BitsAllocated+7)/8)
	if got != want || got <= int64(len(b)) {
		t.Fatalf("the decoded size read from the header is %d, want %d (stored in %d)", got, want, len(b))
	}
	if n := decodedOfFile(bytes.NewReader(b[:200]), 200); n != 0 {
		t.Errorf("a file cut short reads %d decoded, want 0", n)
	}
	it := planned{in: tenant.SeriesInstance{Size: int64(len(b))}, decoded: got}
	if transcodes(false, []planned{it}, got-1) {
		t.Error("a move whose compressed instance decodes past the bound may convert")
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
