// SPDX-License-Identifier: Apache-2.0

package commitment_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/commitment"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// seriesPath is where the harness's instances are held.
var seriesPath = label.Path{Patient: "P1", Study: "S1", Series: "1"}

// classesHeld makes both referenced instances held in one series whose
// metadata file records the classes given for the first and the second.
func (h *harness) classesHeld(first, second string) {
	h.checkClasses = true
	h.store.mu.Lock()
	defer h.store.mu.Unlock()
	for _, u := range []string{"9.1.2.3.4.100", "9.1.2.3.4.200"} {
		h.store.held[u], h.store.placed[u] = true, seriesPath
	}
	h.store.series[seriesPath] = storedSeries{found: true, classes: map[string]string{"9.1.2.3.4.100": first, "9.1.2.3.4.200": second}}
}

// TestClassConflictIsReported guards the SOP Class a reference names: an
// instance held under another class than the one its reference names is
// reported failed with 0119H (PS3.4 J.3.3, Class / Instance conflict), never
// committed by its UID alone, on a new association and on the request's own;
// the commitment's row agrees with the report; one whose class matches, and
// one whose metadata line records no class, stay committed.
func TestClassConflictIsReported(t *testing.T) {
	h := newHarness(t)
	h.withSender()
	h.classesHeld(refs[0].SOPClassUID, "1.2.840.10008.5.1.4.1.1.7")
	h.restart(t, 0)
	if _, err := h.svc.Handle(context.Background(), request(listed(0, "ct1"), "2.25.30"), nil); err != nil {
		t.Fatal(err)
	}
	h.svc.Pass(context.Background(), "ct")
	if len(h.sent) != 1 {
		t.Fatalf("reports sent: %d, want 1", len(h.sent))
	}
	got := h.sent[0].result
	wantFailed := []commitment.Failure{{Reference: refs[1], Reason: 0x0119}}
	if !reflect.DeepEqual(got.Successful, refs[:1]) || !reflect.DeepEqual(got.Failed, wantFailed) || got.EventTypeID() != 2 {
		t.Errorf("the report: %+v, want the first committed and the second failed 0119H", got)
	}
	if row := h.store.only(t); row.rec.State != tenant.CommitmentReported {
		t.Errorf("the commitment is %s, want reported", row.rec.State)
	}

	// The same on the request's own association.
	h = newHarness(t)
	h.classesHeld(refs[0].SOPClassUID, "1.2.840.10008.5.1.4.1.1.7")
	h.restart(t, 0)
	res, err := h.svc.Handle(context.Background(), request(listed(5*time.Second), "2.25.31"), nil)
	if err != nil || res.Deferred || !reflect.DeepEqual(res.Successful, refs[:1]) || !reflect.DeepEqual(res.Failed, wantFailed) {
		t.Fatalf("answered on the association: %+v, %v; want the second failed 0119H", res, err)
	}
	if row := h.store.only(t); row.rec.Committed != 1 || row.rec.Failed != 1 {
		t.Errorf("the row holds %d committed and %d failed, want 1 and 1", row.rec.Committed, row.rec.Failed)
	}

	// A line that records no class contradicts nothing.
	h = newHarness(t)
	h.classesHeld(refs[0].SOPClassUID, "")
	h.restart(t, 0)
	res, err = h.svc.Handle(context.Background(), request(listed(5*time.Second), "2.25.32"), nil)
	if err != nil || !reflect.DeepEqual(res.Successful, refs) || len(res.Failed) != 0 {
		t.Errorf("a line without a class: %+v, %v; want both committed", res, err)
	}
}

// TestUnreadableClassesAreNeverCommitted guards what cannot be checked: a
// series whose metadata file is missing fails its instances with 0110H, not
// committed; a read that fails now sends nothing and ends nothing, and the
// report goes out, checked, once it can be read.
func TestUnreadableClassesAreNeverCommitted(t *testing.T) {
	h := newHarness(t)
	h.withSender()
	h.classesHeld(refs[0].SOPClassUID, refs[1].SOPClassUID)
	h.restart(t, 0)
	if _, err := h.svc.Handle(context.Background(), request(listed(0, "ct1"), "2.25.33"), nil); err != nil {
		t.Fatal(err)
	}
	h.store.mu.Lock()
	h.store.series[seriesPath] = storedSeries{failure: errors.New("the storage does not answer")}
	h.store.mu.Unlock()
	h.svc.Pass(context.Background(), "ct")
	if len(h.sent) != 0 || h.store.only(t).rec.State != tenant.CommitmentReporting {
		t.Fatalf("with the classes unreadable now: %d reports sent, the commitment %s; want none sent and it still owed",
			len(h.sent), h.store.only(t).rec.State)
	}
	if row := h.store.only(t); row.rec.Attempts != 1 || !row.rec.NextAttempt.After(h.now) || row.rec.LastError == "" {
		t.Fatalf("after the failed read: %d attempts, next %v (now %v), %q; want one attempt counted and the next later",
			row.rec.Attempts, row.rec.NextAttempt, h.now, row.rec.LastError)
	}
	h.svc.Pass(context.Background(), "ct")
	if row := h.store.only(t); row.rec.Attempts != 1 {
		t.Fatalf("a pass before the next attempt tried again: %d attempts", row.rec.Attempts)
	}
	h.advance(time.Minute)
	h.store.mu.Lock()
	h.store.series[seriesPath] = storedSeries{found: false}
	h.store.mu.Unlock()
	h.svc.Pass(context.Background(), "ct")
	if len(h.sent) != 1 || len(h.sent[0].result.Successful) != 0 || len(h.sent[0].result.Failed) != 2 ||
		h.sent[0].result.Failed[0].Reason != tenant.CommitmentProcessingFailure {
		t.Fatalf("with no metadata file: %+v, want both failed 0110H", h.sent)
	}
}

// TestRetryAfterRestartIsAccepted guards a request kept by a run that ended
// before it was answered: its requestor's retry of the same Transaction UID
// from the same Calling AE Title is kept in its place, the first ended
// undelivered, while a second request of that UID in the run that kept the
// first is still refused as a duplicate.
func TestRetryAfterRestartIsAccepted(t *testing.T) {
	h := newHarness(t)
	h.withSender()
	ctx := context.Background()
	if _, err := h.svc.Handle(ctx, request(listed(0, "ct1"), "2.25.40"), nil); err != nil {
		t.Fatal(err)
	}
	var rf *commitment.Refusal
	if _, err := h.svc.Handle(ctx, request(listed(0, "ct1"), "2.25.40"), nil); !errors.As(err, &rf) || rf.Reason != tenant.CommitmentRefusedDuplicate {
		t.Fatalf("a second request in the run that kept the first: %v, want a duplicate refusal", err)
	}
	first := h.store.only(t)

	h.restart(t, time.Minute)
	res, err := h.svc.Handle(ctx, request(listed(0, "ct1"), "2.25.40"), nil)
	if err != nil || !res.Deferred || res.TransactionUID != "2.25.40" {
		t.Fatalf("the retry after a restart: %+v, %v; want it kept", res, err)
	}
	if first.rec.State != tenant.CommitmentUndelivered {
		t.Errorf("the request the retry took the place of is %s, want undelivered", first.rec.State)
	}
	if _, err := h.svc.Handle(ctx, request(listed(0, "ct1"), "2.25.40"), nil); !errors.As(err, &rf) || rf.Reason != tenant.CommitmentRefusedDuplicate {
		t.Errorf("a request of the retry's UID in the run that kept it: %v, want a duplicate refusal", err)
	}
}

// TestUnreadableClassesGiveUp guards the end of a report whose classes stay
// unreadable: tried again with growing delays like any report, and a day past
// its decision the commitment ends undelivered, so it is not tried at every
// pass for ever.
func TestUnreadableClassesGiveUp(t *testing.T) {
	h := newHarness(t)
	h.withSender()
	h.classesHeld(refs[0].SOPClassUID, refs[1].SOPClassUID)
	h.restart(t, 0)
	if _, err := h.svc.Handle(context.Background(), request(listed(0, "ct1"), "2.25.34"), nil); err != nil {
		t.Fatal(err)
	}
	h.store.mu.Lock()
	h.store.series[seriesPath] = storedSeries{failure: errors.New("the storage does not answer")}
	h.store.mu.Unlock()
	h.svc.Pass(context.Background(), "ct")
	h.advance(commitment.GiveUp)
	h.svc.Pass(context.Background(), "ct")
	if row := h.store.only(t); row.rec.State != tenant.CommitmentUndelivered || len(h.sent) != 0 {
		t.Fatalf("a report whose classes stay unreadable a day: the commitment is %s, %d reports sent; want undelivered and none sent",
			row.rec.State, len(h.sent))
	}
}

// TestInstanceDeletedAfterItsDecisionIsNotReported guards a report that
// waited (its first attempt failed) while an instance it committed left the
// catalog: the report names that instance failed 0110H, not committed.
func TestInstanceDeletedAfterItsDecisionIsNotReported(t *testing.T) {
	h := newHarness(t)
	h.withSender()
	h.classesHeld(refs[0].SOPClassUID, refs[1].SOPClassUID)
	h.restart(t, 0)
	if _, err := h.svc.Handle(context.Background(), request(listed(0, "ct1"), "2.25.35"), nil); err != nil {
		t.Fatal(err)
	}
	h.fail = errDown
	h.svc.Pass(context.Background(), "ct")
	h.fail = nil
	h.store.mu.Lock()
	h.store.held["9.1.2.3.4.200"] = false
	h.store.mu.Unlock()
	h.advance(time.Minute)
	h.svc.Pass(context.Background(), "ct")
	if len(h.sent) != 1 {
		t.Fatalf("reports sent: %d, want 1", len(h.sent))
	}
	got := h.sent[0].result
	want := []commitment.Failure{{Reference: refs[1], Reason: tenant.CommitmentProcessingFailure}}
	if !reflect.DeepEqual(got.Successful, refs[:1]) || !reflect.DeepEqual(got.Failed, want) {
		t.Errorf("the report: %+v, want the first committed and the deleted second failed 0110H", got)
	}
}

// TestEditedReceiverKeepsAcknowledgedRequests guards the requests a process
// has already acknowledged: a service made again in the same process (a
// receiver edited) still refuses a second request of their Transaction UID
// as a duplicate, since only a request kept by an earlier process may be
// replaced by its requestor's retry.
func TestEditedReceiverKeepsAcknowledgedRequests(t *testing.T) {
	h := newHarness(t)
	h.withSender()
	ctx := context.Background()
	if _, err := h.svc.Handle(ctx, request(listed(0, "ct1"), "2.25.50"), nil); err != nil {
		t.Fatal(err)
	}
	h.relisten(t, time.Minute)
	var rf *commitment.Refusal
	if _, err := h.svc.Handle(ctx, request(listed(0, "ct1"), "2.25.50"), nil); !errors.As(err, &rf) || rf.Reason != tenant.CommitmentRefusedDuplicate {
		t.Fatalf("a repeat after the receiver was edited: %v, want a duplicate refusal", err)
	}
	if row := h.store.only(t); row.rec.State != tenant.CommitmentPending {
		t.Errorf("the acknowledged request is %s, want it left pending", row.rec.State)
	}
}

// TestAnOmittedLineIsCheckedAgainstItsRow guards the class of an instance
// whose line of the series' metadata file left its data set out for its
// length, and so records none: the class its instance search row holds is
// checked against the reference, so a row of another class fails the
// instance with 0119H (PS3.4 J.3.3) instead of committing it unchecked, and
// a row of the class named leaves it committed.
func TestAnOmittedLineIsCheckedAgainstItsRow(t *testing.T) {
	h := newHarness(t)
	h.classesHeld(refs[0].SOPClassUID, "")
	h.store.rowClasses = map[label.Path]map[string]string{seriesPath: {"9.1.2.3.4.200": "1.2.840.10008.5.1.4.1.1.7"}}
	h.restart(t, 0)
	res, err := h.svc.Handle(context.Background(), request(listed(5*time.Second), "2.25.34"), nil)
	wantFailed := []commitment.Failure{{Reference: refs[1], Reason: 0x0119}}
	if err != nil || !reflect.DeepEqual(res.Successful, refs[:1]) || !reflect.DeepEqual(res.Failed, wantFailed) {
		t.Fatalf("an omitted line whose row holds another class: %+v, %v; want the second failed 0119H", res, err)
	}

	h = newHarness(t)
	h.classesHeld(refs[0].SOPClassUID, "")
	h.store.rowClasses = map[label.Path]map[string]string{seriesPath: {"9.1.2.3.4.200": refs[1].SOPClassUID}}
	h.restart(t, 0)
	res, err = h.svc.Handle(context.Background(), request(listed(5*time.Second), "2.25.35"), nil)
	if err != nil || !reflect.DeepEqual(res.Successful, refs) || len(res.Failed) != 0 {
		t.Errorf("an omitted line whose row holds the class named: %+v, %v; want both committed", res, err)
	}
}
