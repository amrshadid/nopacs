// SPDX-License-Identifier: Apache-2.0

package stow

import (
	"context"
	"io"
	"net/http"
	"sync"
	"testing"

	"github.com/amrshadid/nopacs/internal/receive"
)

// quotaSink stands for a pipeline whose tenant has room for room more
// files: it keeps those, and refuses each one after as the pipeline does
// at the tenant's storage quota.
type quotaSink struct {
	mu   sync.Mutex
	room int
}

// Accept implements receive.Sink.
func (s *quotaSink) Accept(_ context.Context, a receive.Arrival) receive.Outcome {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.room == 0 {
		return receive.Outcome{Status: receive.Refused, Reason: receive.ReasonOverQuota}
	}
	if _, err := io.Copy(io.Discard, a.Body); err != nil {
		return receive.Outcome{Status: receive.Refused, Reason: "not kept"}
	}
	s.room--
	return receive.Outcome{Status: receive.Received}
}

// TestServeAtTheQuotaIs507 guards the answer of a tenant at its storage
// quota: a request none of whose parts was stored for it is answered 507
// (Insufficient Storage), each part listed with A700H (out of resources),
// a temporary failure the client sends again; a request some of whose parts
// were stored before the bound is answered 202 as any part by part, the
// rest listed with A700H.
func TestServeAtTheQuotaIs507(t *testing.T) {
	sink := &quotaSink{room: 1}
	r := newRig(t, 1<<20, 1<<24, func(c *Config) { c.Sink = sink })
	body, ct := multipartBody(t, dicomParts(corpus(t, "ct5n-2062.dcm"), corpus(t, "ct5n-2392.dcm")))
	w, res := r.serve("", body, ct)
	a := readAnswer(t, w.Body.Bytes())
	if w.Code != http.StatusAccepted || res.Stored != 1 || res.Refused != 1 || len(a.failed) != 1 || a.failed[0].reason != ReasonOutOfResources {
		t.Errorf("a request that reached the quota part way: %d %+v %+v, want 202 with one part A700H", w.Code, res, a)
	}
	body, ct = multipartBody(t, dicomParts(corpus(t, "ct5n-2693.dcm"), corpus(t, "ct5n-3023.dcm")))
	w, res = r.serve("", body, ct)
	a = readAnswer(t, w.Body.Bytes())
	if w.Code != http.StatusInsufficientStorage || res.Stored != 0 || res.Refused != 2 || len(a.failed) != 2 ||
		a.failed[0].reason != ReasonOutOfResources || a.failed[1].reason != ReasonOutOfResources {
		t.Errorf("a request at the quota: %d %+v %+v, want 507 with both parts A700H", w.Code, res, a)
	}
}

// outcomeSink stands for a pipeline that answers every file with out, as
// the pipeline does for a result a receiver that joins refused, or one whose
// archived study could not be looked up.
type outcomeSink struct{ out receive.Outcome }

// Accept implements receive.Sink.
func (s outcomeSink) Accept(_ context.Context, a receive.Arrival) receive.Outcome {
	_, _ = io.Copy(io.Discard, a.Body)
	return s.out
}

// TestServeTellsAJoinRefusedOrUnavailable guards the answers of a receiver
// that joins results, through the endpoint's own handling of each part: a
// result the pipeline refused to join is listed with A900H (Data Set does
// not match SOP Class) and the request answered 409; one refused because the
// tenant's database could not be read is listed with A700H and the request
// answered 503 with Retry-After, a temporary failure the client sends again.
func TestServeTellsAJoinRefusedOrUnavailable(t *testing.T) {
	for _, c := range []struct {
		name       string
		out        receive.Outcome
		status     int
		reason     int
		retryAfter string
	}{
		{"join refused", receive.Outcome{Status: receive.Failed, Reason: receive.ReasonJoinRefused}, http.StatusConflict, ReasonDoesNotMatch, ""},
		{"database unavailable", receive.Outcome{Status: receive.Refused, Reason: receive.ReasonUnavailable}, http.StatusServiceUnavailable, ReasonOutOfResources, "60"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t, 1<<20, 1<<24, func(cfg *Config) { cfg.Sink = outcomeSink{out: c.out} })
			body, ct := multipartBody(t, dicomParts(corpus(t, "ct5n-2062.dcm")))
			w, res := r.serve("", body, ct)
			a := readAnswer(t, w.Body.Bytes())
			if w.Code != c.status || res.Refused != 1 || len(a.failed) != 1 || a.failed[0].reason != c.reason {
				t.Errorf("answered %d %+v %+v, want %d with the part %04X", w.Code, res, a, c.status, c.reason)
			}
			if got := w.Header().Get("Retry-After"); got != c.retryAfter {
				t.Errorf("Retry-After is %q, want %q", got, c.retryAfter)
			}
		})
	}
}

// droppingSink stands for a pipeline whose discard rules drop the files of
// the instances it names and take the others.
type droppingSink struct{ drops map[string]bool }

// Accept implements receive.Sink.
func (s droppingSink) Accept(_ context.Context, a receive.Arrival) receive.Outcome {
	_, _ = io.Copy(io.Discard, a.Body)
	if s.drops[a.SOPInstanceUID] {
		return receive.Outcome{Status: receive.Dropped, Rule: "localizer"}
	}
	return receive.Outcome{Status: receive.Received}
}

// TestServeListsAPartARuleDropped guards what a STOW-RS client is told of a
// part a discard rule dropped: it is never listed as stored; it is in the
// Failed SOP Sequence (PS3.18 10.5.3) with the archive's own Failure Reason
// D001H, which no refusal the client would send again has; the request is
// answered 202 with another part stored and 409 with none; and the note of
// it says dropped by a rule, not refused.
func TestServeListsAPartARuleDropped(t *testing.T) {
	localizer, image := corpus(t, "ct2n-6293.dcm"), corpus(t, "ct5n-2062.dcm")
	_, dropped, _ := uidsOf(t, localizer)
	r := newRig(t, 1<<20, 1<<24, func(cfg *Config) { cfg.Sink = droppingSink{drops: map[string]bool{dropped: true}} })
	body, ct := multipartBody(t, dicomParts(localizer, image))
	w, res := r.serve("", body, ct)
	a := readAnswer(t, w.Body.Bytes())
	if w.Code != http.StatusAccepted || res.Stored != 1 || len(a.stored) != 1 || len(a.failed) != 1 || a.failed[0].instance != dropped || a.failed[0].reason != 0xD001 {
		t.Errorf("one dropped of two: %d %+v %+v", w.Code, res, a)
	}
	body, ct = multipartBody(t, dicomParts(localizer))
	w, res = r.serve("", body, ct)
	if a := readAnswer(t, w.Body.Bytes()); w.Code != http.StatusConflict || res.Stored != 0 || len(a.stored) != 0 || len(a.failed) != 1 || a.failed[0].reason != 0xD001 {
		t.Errorf("the only part dropped: %d %+v %+v", w.Code, res, a)
	}
	for want, reasons := range map[string]map[uint16]int{
		"2 dropped by a discard rule":                          {ReasonDiscarded: 2},
		"2 dropped by a discard rule; 1 refused: 1 with A900H": {ReasonDiscarded: 2, ReasonDoesNotMatch: 1},
	} {
		tl := tally{unlisted: reasons}
		for _, n := range reasons {
			tl.refused += n
		}
		if got := refusalNote(tl); got != want {
			t.Errorf("the note is %q, want %q", got, want)
		}
	}
}
