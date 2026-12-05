// SPDX-License-Identifier: Apache-2.0

package commitment_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/commitment"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// onAssociation is a request's association as the service reports on it:
// each report handed to it is kept, and answered with answer.
type onAssociation struct {
	mu      sync.Mutex
	got     []*commitment.Result
	claimed int
	answer  error
	// gate, when not nil, holds each report until it is closed.
	gate chan struct{}
}

func (a *onAssociation) claim() commitment.ReportFunc {
	a.mu.Lock()
	a.claimed++
	a.mu.Unlock()
	return func(ctx context.Context, r *commitment.Result) error {
		if a.gate != nil {
			select {
			case <-a.gate:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		a.got = append(a.got, r)
		return a.answer
	}
}

func (a *onAssociation) reports() []*commitment.Result {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]*commitment.Result(nil), a.got...)
}

// holdAll marks both instances of refs held.
func (h *harness) holdAll() {
	h.store.mu.Lock()
	h.store.held["9.1.2.3.4.100"], h.store.held["9.1.2.3.4.200"] = true, true
	h.store.mu.Unlock()
}

// state returns the one commitment's state.
func (h *harness) state(t *testing.T) tenant.CommitmentRecord {
	t.Helper()
	row := h.store.only(t)
	h.store.mu.Lock()
	defer h.store.mu.Unlock()
	return row.rec
}

// TestAcknowledgedThenReportedOnAssociation guards a block's wait answered
// through the association's reporter: the N-ACTION is acknowledged at once,
// deferred, before any instance is held; once both are, the report goes on
// the association naming each instance as the requestor did, under its
// Transaction UID; the commitment is ended reported there with its audit
// entry, and no pass sends it again.
func TestAcknowledgedThenReportedOnAssociation(t *testing.T) {
	h := newHarness(t)
	a := &onAssociation{}
	r := request(listed(5*time.Second), "2.25.21")
	r.OnAssociation = a.claim
	start := time.Now()
	res, err := h.svc.Handle(context.Background(), r, nil)
	if err != nil || !res.Deferred || res.TransactionUID != "2.25.21" {
		t.Fatalf("Handle: %+v, %v; want an acknowledgment deferred under the request's Transaction UID", res, err)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("the N-ACTION was answered after %v, want at once", d)
	}
	h.holdAll()
	commitment.WaitFollows(h.svc)
	got := a.reports()
	if a.claimed != 1 || len(got) != 1 || got[0].TransactionUID != "2.25.21" || !reflect.DeepEqual(got[0].Successful, refs) || len(got[0].Failed) != 0 {
		t.Fatalf("claimed %d, reported on the association %+v; want one report of every reference committed", a.claimed, got)
	}
	if rec := h.state(t); rec.State != tenant.CommitmentReported {
		t.Errorf("after the report the commitment is %s", rec.State)
	}
	last := h.store.entries[len(h.store.entries)-1]
	if last.Method != "dimse.NEventReport" || last.Details["on_association"] != "true" {
		t.Errorf("the end's audit entry %+v", last)
	}
	h.svc.Pass(context.Background(), "ct")
	if len(h.sent) != 0 {
		t.Errorf("a pass sent %d reports of a request reported on its association", len(h.sent))
	}
}

// TestNoWaitClaimsNoReporter guards a block without a wait: the request is
// deferred to its sender and the association's reporter is not claimed, so
// the association is not held open for a report that never comes on it.
func TestNoWaitClaimsNoReporter(t *testing.T) {
	h := newHarness(t)
	h.withSender()
	a := &onAssociation{}
	r := request(listed(0, "ct1"), "2.25.22")
	r.OnAssociation = a.claim
	if res, err := h.svc.Handle(context.Background(), r, nil); err != nil || !res.Deferred {
		t.Fatalf("Handle: %+v, %v", res, err)
	}
	if a.claimed != 0 {
		t.Errorf("a request without a wait claimed the reporter %d times", a.claimed)
	}
}

// TestNotReportedOnAssociationGoesToSender guards a report the association
// could not carry (the requestor left, the wait passed, the listener
// stopped): nothing is recorded as delivered, and the next pass sends it on
// a new association to the requestor's sender and ends it reported there.
func TestNotReportedOnAssociationGoesToSender(t *testing.T) {
	h := newHarness(t)
	h.withSender()
	a := &onAssociation{answer: fmt.Errorf("%w: the requestor ended the association", commitment.ErrNotReported)}
	r := request(listed(5*time.Second, "ct1"), "2.25.23")
	r.OnAssociation = a.claim
	h.holdAll()
	if _, err := h.svc.Handle(context.Background(), r, nil); err != nil {
		t.Fatal(err)
	}
	commitment.WaitFollows(h.svc)
	if len(a.reports()) != 1 {
		t.Fatalf("%d reports tried on the association, want 1", len(a.reports()))
	}
	if rec := h.state(t); rec.State != tenant.CommitmentReporting || rec.Attempts != 0 {
		t.Fatalf("after a report not sent on the association: %s, %d attempts; want still owed, no attempt counted", rec.State, rec.Attempts)
	}
	h.svc.Pass(context.Background(), "ct")
	if len(h.sent) != 1 || h.sent[0].sender != "ct1" || h.sent[0].result.TransactionUID != "2.25.23" {
		t.Fatalf("reports sent: %+v, want one to ct1", h.sent)
	}
	if rec := h.state(t); rec.State != tenant.CommitmentReported {
		t.Errorf("after the report on a new association the commitment is %s", rec.State)
	}
	last := h.store.entries[len(h.store.entries)-1]
	if last.Details["on_association"] != "false" || last.Details["sender"] != "ct1" {
		t.Errorf("the end's audit entry %+v", last)
	}
}

// TestRefusedOnAssociation guards a report the requestor answered with a
// failure status on its association: with a sender, the refusal is a failed
// attempt with its phrase, tried again on a new association after the
// first delay; without one, the commitment is ended undelivered.
func TestRefusedOnAssociation(t *testing.T) {
	refused := errors.New("the requestor refused the report with status 0110")
	t.Run("with a sender", func(t *testing.T) {
		h := newHarness(t)
		h.withSender()
		a := &onAssociation{answer: refused}
		r := request(listed(5*time.Second, "ct1"), "2.25.24")
		r.OnAssociation = a.claim
		h.holdAll()
		if _, err := h.svc.Handle(context.Background(), r, nil); err != nil {
			t.Fatal(err)
		}
		commitment.WaitFollows(h.svc)
		rec := h.state(t)
		if rec.State != tenant.CommitmentReporting || rec.Attempts != 1 || rec.LastError != refused.Error() ||
			!rec.NextAttempt.Equal(h.now.Add(10*time.Second)) {
			t.Fatalf("after a refusal: %s, %d attempts, %q, next %v", rec.State, rec.Attempts, rec.LastError, rec.NextAttempt)
		}
		h.svc.Pass(context.Background(), "ct")
		if len(h.sent) != 0 {
			t.Errorf("a pass before the next attempt sent %d reports", len(h.sent))
		}
		h.advance(10 * time.Second)
		h.svc.Pass(context.Background(), "ct")
		if len(h.sent) != 1 {
			t.Errorf("after the delay a pass sent %d reports, want 1", len(h.sent))
		}
	})
	t.Run("without a sender", func(t *testing.T) {
		h := newHarness(t)
		a := &onAssociation{answer: refused}
		r := request(listed(5*time.Second), "2.25.25")
		r.OnAssociation = a.claim
		h.holdAll()
		if _, err := h.svc.Handle(context.Background(), r, nil); err != nil {
			t.Fatal(err)
		}
		commitment.WaitFollows(h.svc)
		if rec := h.state(t); rec.State != tenant.CommitmentUndelivered {
			t.Errorf("a refusal with no sender left the commitment %s", rec.State)
		}
	})
}

// TestNoPassReportsWhileOnAssociation guards against a second report: while
// a decided request's report is on its association and not yet answered, a
// pass that finds it owed sends nothing for it.
func TestNoPassReportsWhileOnAssociation(t *testing.T) {
	h := newHarness(t)
	h.withSender()
	a := &onAssociation{gate: make(chan struct{})}
	r := request(listed(5*time.Second, "ct1"), "2.25.26")
	r.OnAssociation = a.claim
	h.holdAll()
	if _, err := h.svc.Handle(context.Background(), r, nil); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for h.state(t).State != tenant.CommitmentReporting && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	h.store.mu.Lock()
	h.store.mark = "an instance archived"
	h.store.mu.Unlock()
	h.svc.Pass(context.Background(), "ct")
	if len(h.sent) != 0 {
		t.Errorf("a pass sent %d reports of a request whose report is on its association", len(h.sent))
	}
	close(a.gate)
	commitment.WaitFollows(h.svc)
	h.svc.Pass(context.Background(), "ct")
	if len(h.sent) != 0 || len(a.reports()) != 1 {
		t.Errorf("sent %d on new associations and %d on the request's, want only the one on its association", len(h.sent), len(a.reports()))
	}
}

// TestEndWrittenAgainAfterAReportTaken guards a report the requestor took
// whose end cannot be written at first: the write is tried again until it
// holds, the request held all the while, so no pass reports it a second
// time.
func TestEndWrittenAgainAfterAReportTaken(t *testing.T) {
	h := newHarness(t)
	h.withSender()
	h.store.endFails = true
	a := &onAssociation{}
	r := request(listed(5*time.Second, "ct1"), "2.25.27")
	r.OnAssociation = a.claim
	h.holdAll()
	if _, err := h.svc.Handle(context.Background(), r, nil); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for len(a.reports()) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	h.svc.Pass(context.Background(), "ct")
	if len(h.sent) != 0 {
		t.Errorf("a pass sent %d reports of one taken on its association whose end is not yet written", len(h.sent))
	}
	h.store.mu.Lock()
	h.store.endFails = false
	h.store.mu.Unlock()
	commitment.WaitFollows(h.svc)
	if rec := h.state(t); rec.State != tenant.CommitmentReported {
		t.Errorf("once the write holds the commitment is %s", rec.State)
	}
}

// takeReport starts a request of a 1 s block with the sender ct1 whose
// instances are held, its report taken on the association, and returns
// once the report was taken.
func takeReport(t *testing.T, h *harness, transaction string) *onAssociation {
	t.Helper()
	a := &onAssociation{}
	r := request(listed(time.Second, "ct1"), transaction)
	r.OnAssociation = a.claim
	h.holdAll()
	if _, err := h.svc.Handle(context.Background(), r, nil); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for len(a.reports()) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if len(a.reports()) != 1 {
		t.Fatalf("the report was not taken on the association")
	}
	return a
}

// TestStopIsNotHeldByAnUnwrittenEnd guards a listener's stop while the end
// of a report taken on its association cannot be written: Stop returns at
// once rather than when the follow's bound of minutes ends, and a later
// pass of the service writes the end instead of reporting the request a
// second time on a new association.
func TestStopIsNotHeldByAnUnwrittenEnd(t *testing.T) {
	h := newHarness(t)
	h.withSender()
	h.store.mu.Lock()
	h.store.endFails = true
	h.store.mu.Unlock()
	takeReport(t, h, "2.25.28")
	start := time.Now()
	h.svc.Stop()
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("Stop took %v with an end that cannot be written", d)
	}
	h.store.mu.Lock()
	h.store.endFails = false
	h.store.mu.Unlock()
	h.svc.Pass(context.Background(), "ct")
	if rec := h.state(t); rec.State != tenant.CommitmentReported || len(h.sent) != 0 {
		t.Errorf("after the pass the commitment is %s with %d reports on new associations; want reported once, on its association", rec.State, len(h.sent))
	}
}

// TestRefusedEndIsNotRetriedButNotReportedAgain guards an end refused for
// another reason than the database being unavailable: it is not written
// again each second, and the passes keep writing it rather than report the
// request a second time.
func TestRefusedEndIsNotRetriedButNotReportedAgain(t *testing.T) {
	h := newHarness(t)
	h.withSender()
	h.store.mu.Lock()
	h.store.endRefuses = true
	h.store.mu.Unlock()
	takeReport(t, h, "2.25.29")
	start := time.Now()
	commitment.WaitFollows(h.svc)
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("a refused end held its follow %v", d)
	}
	h.svc.Pass(context.Background(), "ct")
	if len(h.sent) != 0 {
		t.Fatalf("a pass reported again a request whose report was taken on its association")
	}
	h.store.mu.Lock()
	h.store.endRefuses = false
	h.store.mu.Unlock()
	h.svc.Pass(context.Background(), "ct")
	if rec := h.state(t); rec.State != tenant.CommitmentReported || len(h.sent) != 0 {
		t.Errorf("once the write holds: %s, %d reports on new associations", rec.State, len(h.sent))
	}
}
