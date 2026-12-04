// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// attempts reads a webhook's whole delivery log, pages of limit.
func (e *eenv) attempts(name string, limit int) []tenant.WebhookAttempt {
	e.Helper()
	var out []tenant.WebhookAttempt
	page := master.Page{Limit: limit}
	for range 100 {
		rows, next, err := e.ev.ListWebhookAttempts(e.ctx, name, page)
		e.ok("ListWebhookAttempts", err)
		out = append(out, rows...)
		if next == "" {
			return out
		}
		page.Cursor = next
	}
	e.Fatal("the delivery log's pages did not end")
	return nil
}

// testWebhookLog guards the delivery log: an attempted write adds one row
// holding its time, status, phrase, latency (to the microsecond) and the
// event's cursor; a pass, a stop without an attempt and a refused write add
// none; the log keeps the newest MaxWebhookAttemptsKept, newest first, over
// pages that neither skip nor repeat; a cursor of one webhook's log is
// refused for another's; a webhook not there is NotFound; removing a
// webhook removes its log.
func testWebhookLog(e *eenv) {
	w := e.addWebhook("hook", tenant.EventStorageSpace)
	other := e.addWebhook("other")
	e.appendAll(e.space("main", 1), e.space("main", 2))
	first := e.read(w.Cursor, 1, tenant.EventStorageSpace).Events[0]
	if got := e.attempts("hook", 10); len(got) != 0 {
		e.Fatalf("a new webhook's log holds %d rows, want none", len(got))
	}
	total := tenant.MaxWebhookAttemptsKept + 5
	for i := range total {
		_, err := e.ev.RecordWebhookDelivery(e.ctx, tenant.WebhookDelivery{Name: "hook", From: w.Cursor, Outcome: tenant.WebhookRetry,
			Code: 500 + i%4, Phrase: "the endpoint answered an error", NextAttempt: at(10000), Now: at(i),
			Attempted: true, Latency: time.Duration(i)*time.Millisecond + 7*time.Microsecond, Event: first.Cursor})
		e.ok("RecordWebhookDelivery retry", err)
	}
	// A refused write (the place moved) adds no row.
	_, err := e.ev.RecordWebhookDelivery(e.ctx, tenant.WebhookDelivery{Name: "hook", From: first.Cursor, Outcome: tenant.WebhookRetry,
		NextAttempt: at(10000), Now: at(9000), Attempted: true, Event: first.Cursor})
	e.wantKind("a write from a place the webhook is not at", err, fault.Conflict)
	// A write that is not an attempt adds no row.
	_, err = e.ev.RecordWebhookDelivery(e.ctx, tenant.WebhookDelivery{Name: "hook", From: w.Cursor, Outcome: tenant.WebhookPassed,
		To: first.Cursor, Now: at(9001)})
	e.ok("RecordWebhookDelivery passed", err)

	got := e.attempts("hook", 37)
	if len(got) != tenant.MaxWebhookAttemptsKept {
		e.Fatalf("the log holds %d rows after %d attempts, want %d", len(got), total, tenant.MaxWebhookAttemptsKept)
	}
	newest := got[0]
	if !newest.Time.Equal(at(total-1)) || newest.Code != 500+(total-1)%4 || newest.Phrase != "the endpoint answered an error" ||
		newest.Latency != time.Duration(total-1)*time.Millisecond+7*time.Microsecond || newest.Event != first.Cursor {
		e.Errorf("the newest row = %+v", newest)
	}
	if oldest := got[len(got)-1]; !oldest.Time.Equal(at(total - tenant.MaxWebhookAttemptsKept)) {
		e.Errorf("the oldest row kept is of %v, want %v", oldest.Time, at(total-tenant.MaxWebhookAttemptsKept))
	}
	for i := 1; i < len(got); i++ {
		if got[i].Seq >= got[i-1].Seq {
			e.Fatalf("row %d (seq %d) is not older than the one before (seq %d)", i, got[i].Seq, got[i-1].Seq)
		}
	}

	// A cursor of one webhook's log does not page another's.
	_, next, err := e.ev.ListWebhookAttempts(e.ctx, "hook", master.Page{Limit: 1})
	e.ok("ListWebhookAttempts", err)
	_, _, err = e.ev.ListWebhookAttempts(e.ctx, other.Name, master.Page{Limit: 1, Cursor: next})
	e.wantKind("another webhook's cursor", err, fault.Invalid)
	if rows := e.attempts(other.Name, 10); len(rows) != 0 {
		e.Errorf("another webhook's log holds %d rows, want none", len(rows))
	}
	_, _, err = e.ev.ListWebhookAttempts(e.ctx, "missing", master.Page{Limit: 1})
	e.wantKind("the log of a webhook not there", err, fault.NotFound)

	_, err = e.ev.RemoveWebhook(e.ctx, "hook", e.audit(), nil)
	e.ok("RemoveWebhook", err)
	e.addWebhook("hook")
	if rows := e.attempts("hook", 10); len(rows) != 0 {
		e.Errorf("a webhook made again under a removed one's name has %d rows of its log, want none", len(rows))
	}
}
