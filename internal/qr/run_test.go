// SPDX-License-Identifier: Apache-2.0

package qr

import (
	"errors"
	"math"
	"strconv"
	"testing"
	"time"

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

// TestATranscodeTooLargeIsRefused guards qr.transcode-max-bytes: a C-GET's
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
	if f := st.progress[0].Failures[0]; f.Code != tenant.FailureSyntaxNotAccepted || f.Detail != whyTooLarge {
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
		if got := decodedSize(c.rows, c.columns, c.frames, c.samples, c.bits); got != c.want {
			t.Errorf("decodedSize%v = %d, want %d", []int64{c.rows, c.columns, c.frames, c.samples, c.bits}, got, c.want)
		}
	}
}
