// SPDX-License-Identifier: Apache-2.0

package commitment_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/commitment"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestLimitsRefused guards the bounds of what is taken: a caller holding
// more associations open than the caller bound, and a receiver whose
// store refuses as at its bound of open requests, are refused as a
// resource limitation (0213H), each with its event, and keep nothing.
func TestLimitsRefused(t *testing.T) {
	h := newHarness(t)
	h.withSender()
	busy := request(listed(0, "ct1"), "2.25.20")
	busy.Caller.Open = 3
	for _, c := range []struct {
		what string
		r    commitment.Request
	}{
		{"a caller past its associations", busy},
		{"a receiver at its bound", request(listed(0, "ct1"), "2.25.21")},
	} {
		what, r := c.what, c.r
		h.store.exhausted = what == "a receiver at its bound"
		_, err := h.svc.Handle(context.Background(), r, nil)
		var ref *commitment.Refusal
		if !errors.As(err, &ref) || ref.Reason != tenant.CommitmentRefusedLimit || ref.DIMSEStatus() != 0x0213 {
			t.Errorf("%s: %v, want refused as a limit, 0213H", what, err)
		}
	}
	if len(h.store.rows) != 0 || len(h.store.refused) != 2 {
		t.Errorf("limits kept %d commitments and made %d events", len(h.store.rows), len(h.store.refused))
	}
}

// TestEndFailureOnTheAssociation guards what a requestor is told when a
// request decided within the wait cannot be ended: never the report on the
// association, which the record would not show; with a sender, the request
// is handed back deferred for the pass to deliver there; without, the
// N-ACTION fails and the record stays owed, for the pass to end.
func TestEndFailureOnTheAssociation(t *testing.T) {
	h := newHarness(t)
	h.withSender()
	h.store.held["9.1.2.3.4.100"], h.store.held["9.1.2.3.4.200"] = true, true
	h.store.endFails = true
	res, err := h.svc.Handle(context.Background(), request(listed(time.Second, "ct1"), "2.25.30"), nil)
	if err != nil || !res.Deferred {
		t.Errorf("with a sender: %+v, %v; want deferred to the sender", res, err)
	}
	res, err = h.svc.Handle(context.Background(), request(listed(time.Second), "2.25.31"), nil)
	if err == nil || res != nil {
		t.Errorf("without a sender: %+v, %v; want the N-ACTION failed", res, err)
	}
}

// TestOneReportPerRequest guards that a request answered on its
// association is never also reported by a pass: it stays held until its
// end is written, however long that takes, while passes run beside it.
func TestOneReportPerRequest(t *testing.T) {
	for i := range 5 {
		h := newHarness(t)
		h.withSender()
		h.store.held["9.1.2.3.4.100"], h.store.held["9.1.2.3.4.200"] = true, true
		h.store.endDelay = 30 * time.Millisecond
		ctx, cancel := context.WithCancel(context.Background())
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			// The passes begin once the request is decided and its end is
			// being written: the moment a pass could take it for owed.
			time.Sleep(15 * time.Millisecond)
			for ctx.Err() == nil {
				h.svc.Pass(ctx, "ct")
			}
		}()
		res, err := h.svc.Handle(context.Background(), request(listed(time.Second, "ct1"), "2.25.40"), nil)
		time.Sleep(50 * time.Millisecond)
		cancel()
		wg.Wait()
		onAssociation := 0
		if err == nil && !res.Deferred {
			onAssociation = 1
		}
		h.mu.Lock()
		sent := len(h.sent)
		h.mu.Unlock()
		if onAssociation+sent != 1 {
			t.Fatalf("round %d: %d reports on the association and %d sent (%v), want one in all", i, onAssociation, sent, err)
		}
	}
}

// TestReportRechecksItsSender guards the send of a deferred report: it
// goes only while the receiver's block still lists the sender chosen and
// that sender's called AE title is still the requestor's; otherwise the
// commitment ends undelivered saying why, and nothing is sent.
func TestReportRechecksItsSender(t *testing.T) {
	for what, change := range map[string]func(h *harness){
		"the block no longer lists the sender": func(h *harness) { h.setCurrent(receiver(listed(time.Second))) },
		"the sender's called AE title changed": func(h *harness) {
			h.store.mu.Lock()
			s := h.store.senders["ct1"]
			s.DIMSE.CalledAETitle = "OTHER"
			h.store.senders["ct1"] = s
			h.store.mu.Unlock()
		},
	} {
		h := newHarness(t)
		h.withSender()
		if _, err := h.svc.Handle(context.Background(), request(listed(0, "ct1"), "2.25.50"), nil); err != nil {
			t.Fatal(err)
		}
		h.store.held["9.1.2.3.4.100"], h.store.held["9.1.2.3.4.200"] = true, true
		change(h)
		h.svc.Pass(context.Background(), "ct")
		row := h.store.only(t)
		if len(h.sent) != 0 || row.rec.State != tenant.CommitmentUndelivered {
			t.Errorf("%s: %d reports sent, the commitment %s; want none sent and undelivered", what, len(h.sent), row.rec.State)
		}
	}
}

// TestDecisionsAreIncremental guards the cost of the decisions: a held
// request's polls only read until a decision would end its wait, and a
// pass that sees the catalog's mark unchanged, with no request taken since,
// decides only what is due.
func TestDecisionsAreIncremental(t *testing.T) {
	h := newHarness(t)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = h.svc.Handle(context.Background(), request(listed(5*time.Second), "2.25.60"), nil)
	}()
	// Two polls are waited for, not a length of time: a busy machine made
	// one alone in 60 milliseconds. The request itself waits 5 seconds.
	for deadline := time.Now().Add(4 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		h.store.mu.Lock()
		polled := h.store.readies >= 2
		h.store.mu.Unlock()
		if polled {
			break
		}
	}
	h.store.mu.Lock()
	readies, decides := h.store.readies, h.store.decides
	h.store.held["9.1.2.3.4.100"], h.store.held["9.1.2.3.4.200"] = true, true
	h.store.mu.Unlock()
	if readies < 2 || decides != 0 {
		t.Errorf("while undecided the polls read %d times and decided %d times; want reads only", readies, decides)
	}
	<-done
	h.store.mu.Lock()
	h.store.decides = 0
	h.store.mu.Unlock()
	h.svc.Pass(context.Background(), "ct")
	h.svc.Pass(context.Background(), "ct")
	if h.store.decides != 1 {
		t.Errorf("two passes with the mark unchanged made %d full decisions, want the first alone", h.store.decides)
	}
	h.store.mark = "changed"
	h.svc.Pass(context.Background(), "ct")
	if h.store.decides != 2 {
		t.Errorf("a pass after the mark changed made no full decision")
	}
}
