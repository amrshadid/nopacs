// SPDX-License-Identifier: Apache-2.0

package commitment_test

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/commitment"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestRefusals guards the requests refused before anything is kept: a
// caller the block does not list, one on plain TCP where TLS is required,
// a request of no instance or of a reference that is not a UID, one the
// block could answer neither way, and a second of a Transaction UID not
// ended. Each is a *Refusal with its reason, has its event
// commitment_refused and its audit entry, and keeps no commitment.
func TestRefusals(t *testing.T) {
	h := newHarness(t)
	h.withSender()
	tls := listed(0, "ct1")
	tls.RequireTLS = true
	stranger := request(listed(0, "ct1"), "2.25.1")
	stranger.Caller.CallingAE = "CT9"
	empty := request(listed(0, "ct1"), "2.25.2")
	empty.Instances = nil
	bad := request(listed(0, "ct1"), "2.25.3")
	bad.Instances = []commitment.Reference{{SOPClassUID: "1.2", SOPInstanceUID: "not a uid"}}
	cases := []struct {
		what   string
		r      commitment.Request
		want   tenant.CommitmentRefusal
		status uint16
	}{
		{"a caller not listed", stranger, tenant.CommitmentRefusedNotListed, 0x0124},
		{"plain TCP where TLS is required", request(tls, "2.25.4"), tenant.CommitmentRefusedTLSRequired, 0x0124},
		{"no instance", empty, tenant.CommitmentRefusedMalformed, 0x0115},
		{"a reference not a UID", bad, tenant.CommitmentRefusedMalformed, 0x0115},
		{"no sender of the requestor's title and no wait", request(listed(0, "other"), "2.25.5"), tenant.CommitmentRefusedNoDestination, 0x0110},
	}
	for _, c := range cases {
		_, err := h.svc.Handle(context.Background(), c.r, nil)
		var r *commitment.Refusal
		if !errors.As(err, &r) || r.Reason != c.want || r.DIMSEStatus() != c.status {
			t.Errorf("%s: %v, want the refusal %s answered %04X", c.what, err, c.want, c.status)
		}
	}
	if len(h.store.rows) != 0 {
		t.Errorf("refusals kept %d commitments", len(h.store.rows))
	}
	if len(h.store.refused) != len(cases) || len(h.audit) != len(cases) {
		t.Errorf("%d refusals made %d events and %d audit entries", len(cases), len(h.store.refused), len(h.audit))
	}
	for _, e := range h.audit {
		if e.Outcome != master.OutcomeRefused || e.Method != "dimse.NAction" || e.Object != "ct" {
			t.Errorf("a refusal's entry %+v", e)
		}
	}
	first, err := h.svc.Handle(context.Background(), request(listed(0, "ct1"), "2.25.6"), nil)
	if err != nil || !first.Deferred {
		t.Fatalf("a request to a listed sender: %+v, %v", first, err)
	}
	_, err = h.svc.Handle(context.Background(), request(listed(0, "ct1"), "2.25.6"), nil)
	var r *commitment.Refusal
	if !errors.As(err, &r) || r.Reason != tenant.CommitmentRefusedDuplicate {
		t.Errorf("a second request of a transaction not ended: %v", err)
	}
}

// TestDeferredToSender guards a request answered on a new association: it
// is acknowledged deferred, kept with the requestor's sender and its
// instances by the UIDs the receiver archives them under, its own values
// sealed (no UID as received readable from what is kept); a pass reports
// nothing while an instance is not held, and once both are, sends one
// report to that sender naming each instance as the requestor did, under
// its Transaction UID, and ends the commitment reported.
func TestDeferredToSender(t *testing.T) {
	h := newHarness(t)
	h.withSender()
	res, err := h.svc.Handle(context.Background(), request(listed(0, "ct1"), "2.25.77"), nil)
	if err != nil || !res.Deferred || res.TransactionUID != "2.25.77" {
		t.Fatalf("Handle: %+v, %v; want deferred under the request's Transaction UID", res, err)
	}
	row := h.store.only(t)
	if row.start.Sender != "ct1" || !reflect.DeepEqual(row.start.Instances, []string{"9.1.2.3.4.100", "9.1.2.3.4.200"}) {
		t.Errorf("kept with sender %q and instances %v", row.start.Sender, row.start.Instances)
	}
	for _, u := range []string{"1.2.3.4.100", "2.25.77"} {
		if bytes.Contains(row.start.Request, []byte(u)) {
			t.Errorf("the kept request holds %s as received", u)
		}
	}
	h.store.held["9.1.2.3.4.100"] = true
	h.svc.Pass(context.Background(), "ct")
	if len(h.sent) != 0 {
		t.Fatalf("a pass sent %d reports with an instance not held", len(h.sent))
	}
	h.store.held["9.1.2.3.4.200"] = true
	h.store.mark = "an instance archived"
	h.svc.Pass(context.Background(), "ct")
	if len(h.sent) != 1 || h.sent[0].sender != "ct1" {
		t.Fatalf("reports sent: %+v, want one to ct1", h.sent)
	}
	got := h.sent[0].result
	if got.TransactionUID != "2.25.77" || !reflect.DeepEqual(got.Successful, refs) || len(got.Failed) != 0 || got.EventTypeID() != 1 {
		t.Errorf("the report: %+v, want every reference as sent, event type 1", got)
	}
	if row.rec.State != tenant.CommitmentReported || row.start.Request != nil {
		t.Errorf("after the report the commitment is %s, its request kept: %v", row.rec.State, row.start.Request != nil)
	}
}

// TestAnsweredOnAssociation guards a block's wait: a request whose
// instances are all held within it is answered on its association, its
// report naming each instance as the requestor did, and ended reported
// there; the passes send nothing for it.
func TestAnsweredOnAssociation(t *testing.T) {
	h := newHarness(t)
	go func() {
		time.Sleep(30 * time.Millisecond)
		h.store.mu.Lock()
		h.store.held["9.1.2.3.4.100"], h.store.held["9.1.2.3.4.200"] = true, true
		h.store.mu.Unlock()
	}()
	res, err := h.svc.Handle(context.Background(), request(listed(5*time.Second), "2.25.8"), nil)
	if err != nil || res.Deferred || !reflect.DeepEqual(res.Successful, refs) {
		t.Fatalf("Handle: %+v, %v; want every reference committed on the association", res, err)
	}
	row := h.store.only(t)
	if row.rec.State != tenant.CommitmentReported {
		t.Errorf("answered on the association, the commitment is %s", row.rec.State)
	}
	h.svc.Pass(context.Background(), "ct")
	if len(h.sent) != 0 {
		t.Errorf("a pass sent %d reports of a request answered on its association", len(h.sent))
	}
}

// TestWaitPassesWithoutSender guards a block that answers on the
// association alone: when its wait passes undecided, the request is
// decided at once, what is not held failed (0112H), and answered on the
// association.
func TestWaitPassesWithoutSender(t *testing.T) {
	h := newHarness(t)
	h.store.held["9.1.2.3.4.100"] = true
	res, err := h.svc.Handle(context.Background(), request(listed(time.Second), "2.25.9"), nil)
	if err != nil || res.Deferred {
		t.Fatalf("Handle: %+v, %v", res, err)
	}
	want := []commitment.Failure{{Reference: refs[1], Reason: tenant.CommitmentNoSuchObject}}
	if !reflect.DeepEqual(res.Successful, refs[:1]) || !reflect.DeepEqual(res.Failed, want) || res.EventTypeID() != 2 {
		t.Errorf("answered %+v, want the first committed and the second failed 0112H, event type 2", res)
	}
}

// TestReportRetriedThenGivenUp guards a report its requestor does not
// take: each failure is recorded with the next attempt a growing delay
// later and its phrase, and a report still failing a day after its
// decision is given up, its commitment ended undelivered with its audit
// entry.
func TestReportRetriedThenGivenUp(t *testing.T) {
	h := newHarness(t)
	h.withSender()
	if _, err := h.svc.Handle(context.Background(), request(listed(0, "ct1"), "2.25.10"), nil); err != nil {
		t.Fatal(err)
	}
	h.store.held["9.1.2.3.4.100"], h.store.held["9.1.2.3.4.200"] = true, true
	h.fail = errDown
	h.svc.Pass(context.Background(), "ct")
	row := h.store.only(t)
	if row.rec.Attempts != 1 || !row.rec.NextAttempt.Equal(row.rec.DecidedAt.Add(10*time.Second)) || !strings.Contains(row.rec.LastError, "associated") {
		t.Fatalf("after a failed report: %d attempts, next %v (decided %v), %q", row.rec.Attempts, row.rec.NextAttempt, row.rec.DecidedAt, row.rec.LastError)
	}
	h.advance(5 * time.Second)
	h.svc.Pass(context.Background(), "ct")
	if row.rec.Attempts != 1 {
		t.Errorf("a pass before the next attempt tried again")
	}
	h.advance(commitment.GiveUp)
	h.svc.Pass(context.Background(), "ct")
	if row.rec.State != tenant.CommitmentUndelivered {
		t.Fatalf("a report failing past a day: the commitment is %s", row.rec.State)
	}
	last := h.store.entries[len(h.store.entries)-1]
	if last.Method != "dimse.NEventReport" || last.Outcome != master.OutcomeFailed || last.Details["outcome"] != "undelivered" {
		t.Errorf("the end's audit entry %+v", last)
	}
}

// TestDecidedElsewhereIsAProcessingFailure guards the answer to a request
// that a pass decides while its wait on the association runs out: the
// N-ACTION gets processing failure (0110H) with an Error Comment, from a
// *Refusal the library reads the status of, not a plain error.
func TestDecidedElsewhereIsAProcessingFailure(t *testing.T) {
	h := newHarness(t)
	go func() {
		for i := 0; i < 200; i++ {
			time.Sleep(5 * time.Millisecond)
			h.store.mu.Lock()
			for _, r := range h.store.rows {
				r.rec.State = tenant.CommitmentReporting
				h.store.mu.Unlock()
				return
			}
			h.store.mu.Unlock()
		}
	}()
	res, err := h.svc.Handle(context.Background(), request(listed(300*time.Millisecond), "2.25.10"), nil)
	var rf *commitment.Refusal
	if res != nil || !errors.As(err, &rf) {
		t.Fatalf("Handle: %+v, %v; want a *Refusal", res, err)
	}
	if rf.DIMSEStatus() != 0x0110 || rf.Comment == "" {
		t.Errorf("answered status %04X with comment %q, want 0110 with a comment", rf.DIMSEStatus(), rf.Comment)
	}
}
