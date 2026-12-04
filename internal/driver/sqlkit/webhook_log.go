// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// ListWebhookAttempts is the delivery log's list name, the first field of
// its cursors.
const ListWebhookAttempts = "tenant-webhook-attempts"

// logAttempt adds d's attempt to the webhook's delivery log and deletes the
// rows past its newest tenant.MaxWebhookAttemptsKept, inside the delivery's
// own transaction: the log and the webhook's row never disagree, and the
// log never grows past its bound, whatever a failing endpoint does.
func (k Webhooks) logAttempt(ctx context.Context, tx SendingTx, d tenant.WebhookDelivery) error {
	if !d.Attempted {
		return nil
	}
	if _, err := tx.Exec(ctx, `INSERT INTO webhook_attempts (name, at, code, phrase, latency_us, event) VALUES (?, ?, ?, ?, ?, ?)`,
		d.Name, k.D.Time(d.Now), d.Code, d.Phrase, d.Latency.Microseconds(), d.Event); err != nil {
		return err
	}
	// The row at offset MaxWebhookAttemptsKept, newest first, is the newest
	// to go; with fewer rows the subquery is NULL and nothing goes.
	_, err := tx.Exec(ctx, `DELETE FROM webhook_attempts WHERE name = ? AND seq <= (SELECT seq FROM webhook_attempts WHERE name = ?
		ORDER BY seq DESC LIMIT 1 OFFSET `+strconv.Itoa(tenant.MaxWebhookAttemptsKept)+`)`, d.Name, d.Name)
	return err
}

// ListWebhookAttempts implements tenant.WebhookDeliveries.
func (k Webhooks) ListWebhookAttempts(ctx context.Context, name string, page master.Page) ([]tenant.WebhookAttempt, string, error) {
	if err := tenant.ValidateName("webhook", name); err != nil {
		return nil, "", err
	}
	if err := page.Validate(); err != nil {
		return nil, "", err
	}
	// Newest first: a cursor holds the seq of the last row answered, and
	// the next page starts below it. A cursor is bound to the webhook's
	// name, so one webhook's cursor never pages another's log.
	before := int64(-1)
	if page.Cursor != "" {
		f, err := DecodeCursor(page.Cursor, ListWebhookAttempts, k.Host.Binding(name), 1)
		if err != nil {
			return nil, "", err
		}
		if before, err = DecodeCursorInt(f[0]); err != nil {
			return nil, "", err
		}
	}
	var out []tenant.WebhookAttempt
	err := k.Host.Read(ctx, "the webhook's delivery log cannot be read", func(tx SendingTx) error {
		out = nil
		if has, err := exists(ctx, tx, `SELECT 1 FROM webhooks WHERE name = ?`, name); err != nil || !has {
			if err == nil {
				err = notFound("the tenant has no webhook named " + name)
			}
			return err
		}
		query := `SELECT seq, at, code, phrase, latency_us, event FROM webhook_attempts WHERE name = ?`
		args := []any{name}
		if before >= 0 {
			query += ` AND seq < ?`
			args = append(args, before)
		}
		query += ` ORDER BY seq DESC LIMIT ?`
		args = append(args, page.Limit+1)
		return tx.Query(ctx, query, args, func(r Row) error {
			var a tenant.WebhookAttempt
			var at DBTime
			var latency int64
			if err := r.Scan(&a.Seq, &at, &a.Code, &a.Phrase, &latency, &a.Event); err != nil {
				return err
			}
			a.Time, a.Latency = at.T, time.Duration(latency)*time.Microsecond
			out = append(out, a)
			return nil
		})
	})
	if err != nil {
		return nil, "", err
	}
	out, last, more := Cut(out, page.Limit)
	if !more {
		return out, "", nil
	}
	return out, EncodeCursor(ListWebhookAttempts, k.Host.Binding(name), strconv.FormatInt(last.Seq, 10)), nil
}
