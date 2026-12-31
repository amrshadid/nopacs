// SPDX-License-Identifier: Apache-2.0

package dimse_test

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/amrshadid/go-dicom/network"

	"github.com/amrshadid/nopacs/internal/receive"
	"github.com/amrshadid/nopacs/internal/receive/dimse"
)

// TestStatusIsSuccessOnlyForAFileKeptWhole guards the mapping of what the
// Sink answered, and how the file's writing ended, to the C-STORE status:
// success only for a file received whose writing ended cleanly, and for one a
// discard rule dropped, which a failure would have sent for ever; A700 for a
// refusal, a failure, or a file whose writing failed; 0117 and C000 for a
// command that cannot be written as a file.
func TestStatusIsSuccessOnlyForAFileKeptWhole(t *testing.T) {
	received := receive.Outcome{Status: receive.Received}
	cases := []struct {
		name string
		out  receive.Outcome
		werr error
		want uint16
	}{
		{"received", received, nil, 0x0000},
		{"received but the writing failed", received, io.ErrUnexpectedEOF, 0xA700},
		{"dropped by a rule", receive.Outcome{Status: receive.Dropped, Rule: "localizer"}, nil, 0x0000},
		{"dropped but the writing failed", receive.Outcome{Status: receive.Dropped, Rule: "localizer"}, io.ErrUnexpectedEOF, 0xA700},
		{"refused", receive.Outcome{Status: receive.Refused}, nil, 0xA700},
		{"failed", receive.Outcome{Status: receive.Failed}, nil, 0xA700},
		{"join refused", receive.Outcome{Status: receive.Failed, Reason: receive.ReasonJoinRefused}, nil, 0xA900},
		{"join refused but the writing failed", receive.Outcome{Status: receive.Failed, Reason: receive.ReasonJoinRefused}, io.ErrUnexpectedEOF, 0xA700},
		{"join not judged, the database unavailable", receive.Outcome{Status: receive.Refused, Reason: receive.ReasonUnavailable}, nil, 0xA700},
		{"invalid instance UID", receive.Outcome{Status: receive.Refused}, errors.Join(network.ErrInvalidSOPInstanceUID), 0x0117},
		{"invalid command", receive.Outcome{Status: receive.Refused}, errors.Join(network.ErrInvalidStoreCommand), 0xC000},
	}
	for _, c := range cases {
		if got := dimse.StatusOf(c.out, c.werr); got != c.want {
			t.Errorf("%s: %04X, want %04X", c.name, got, c.want)
		}
	}
}

// drainSink reads every body to its end, as the pipeline's landing does,
// and answers out.
type drainSink struct{ out receive.Outcome }

// Accept implements receive.Sink.
func (s drainSink) Accept(_ context.Context, a receive.Arrival) receive.Outcome {
	_, _ = io.Copy(io.Discard, a.Body)
	return s.out
}

// TestStoreTellsAJoinRefusedOrUnavailable guards the C-STORE status a
// sender reads over a real association for a result a receiver that joins
// answered: A900 (Data Set does not match SOP Class, PS3.4 B.2.3) for one
// it refused to join, A700 (Out of Resources), a temporary failure, for one
// whose archived study could not be looked up.
func TestStoreTellsAJoinRefusedOrUnavailable(t *testing.T) {
	py := python(t)
	for _, c := range []struct {
		name string
		out  receive.Outcome
		want int
	}{
		{"join refused", receive.Outcome{Status: receive.Failed, Reason: receive.ReasonJoinRefused}, 0xA900},
		{"database unavailable", receive.Outcome{Status: receive.Refused, Reason: receive.ReasonUnavailable}, statusOutOfResources},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := listen(t, row(), drainSink{out: c.out}, nil)
			res := scu(t, py, s, "store", "SCANNER", "ARCHIVE", corpusPath("MR_small.dcm"))
			if res.Assoc != "accepted" || len(res.Statuses) != 1 || !isStatus(res.Statuses[0], c.want) {
				t.Fatalf("%+v, want %04X", res, c.want)
			}
		})
	}
}
