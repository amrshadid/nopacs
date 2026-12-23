// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// ListWebhooks is the webhooks' list's name, the first field of its
// cursors.
const ListWebhooks = "tenant-webhooks"

// webhookColumns are a webhook's columns as a read returns them; its
// secrets are another table, read only as versions.
const webhookColumns = `name, url, event_types, state, paused_reason, history, cursor, attempt, next_attempt, last_attempt,
	last_code, last_phrase, consecutive_failures, created, updated, format, mode, credential, allow_identified`

// Webhooks is tenant.WebhookStore on a SQL database, over the webhooks and
// webhook_secrets tables: the driver gives its host, its dialect and its
// feed's reading of a cursor, and calls these from its own methods.
type Webhooks struct {
	// Host runs the transactions.
	Host SendingHost
	// D writes the statements in the database's terms.
	D SendingDialect
	// History returns the feed's history a cursor names, refusing one the
	// tenant's feed did not make (tenant.Events.EventCursorHistory).
	History func(cursor string) (string, error)
}

// scanWebhook reads one row of webhookColumns.
func scanWebhook(row Row) (tenant.Webhook, error) {
	var w tenant.Webhook
	var types, state, reason, format, mode string
	var next, last, created, updated DBTime
	if err := row.Scan(&w.Name, &w.URL, &types, &state, &reason, &w.History, &w.Cursor, &w.Attempt, &next, &last,
		&w.LastCode, &w.LastPhrase, &w.ConsecutiveFailures, &created, &updated, &format, &mode, &w.SealedCredential,
		&w.AllowIdentified); err != nil {
		return w, err
	}
	w.Format, w.Mode = tenant.WebhookFormat(format), tenant.WebhookMode(mode)
	w.EventTypes = tenant.ParseWebhookEventTypes(types)
	w.State, w.Reason = tenant.WebhookState(state), tenant.WebhookReason(reason)
	w.NextAttempt, w.LastAttempt, w.Created, w.Updated = next.T, last.T, created.T, updated.T
	return w, nil
}

// webhookInTx reads a webhook and its secret versions inside a
// transaction, the row with the lock given, or NotFound.
func webhookInTx(ctx context.Context, tx SendingTx, name, lock string) (tenant.Webhook, error) {
	var w tenant.Webhook
	found := false
	err := tx.Query(ctx, `SELECT `+webhookColumns+` FROM webhooks WHERE name = ?`+lock, []any{name}, func(r Row) error {
		var err error
		found = true
		w, err = scanWebhook(r)
		return err
	})
	if err != nil {
		return w, err
	}
	if !found {
		return w, notFound("the tenant has no webhook named " + name)
	}
	w.Secrets, err = secretVersions(ctx, tx, name)
	return w, err
}

// secretVersions reads a webhook's secret versions, newest first.
func secretVersions(ctx context.Context, tx SendingTx, name string) ([]tenant.WebhookSecretVersion, error) {
	var out []tenant.WebhookSecretVersion
	err := tx.Query(ctx, `SELECT version, not_after FROM webhook_secrets WHERE name = ? ORDER BY version DESC`, []any{name},
		func(r Row) error {
			var v tenant.WebhookSecretVersion
			var notAfter DBTime
			err := r.Scan(&v.Version, &notAfter)
			v.NotAfter = notAfter.T
			out = append(out, v)
			return err
		})
	return out, err
}

// healthEvent writes the webhook_health event of the webhook as it is in
// tx.
func healthEvent(ctx context.Context, tx SendingTx, name string, now time.Time) error {
	w, err := webhookInTx(ctx, tx, name, "")
	if err != nil {
		return err
	}
	e, err := tenant.WebhookHealthEvent(w, now)
	if err != nil {
		return err
	}
	return tx.WriteEvents(ctx, e)
}

// cursorHistory returns the history of a cursor the tenant's feed made, as
// an Invalid refusal naming what otherwise.
func (k Webhooks) cursorHistory(what, cursor string) (string, error) {
	h, err := k.History(cursor)
	if err != nil {
		return "", fault.Wrap(fault.Invalid, err, "a "+what+" is a cursor of the tenant's event feed")
	}
	return h, nil
}

// AddWebhook implements tenant.Webhooks.
func (k Webhooks) AddWebhook(ctx context.Context, w tenant.NewWebhook, audit master.AuditEntry, guard tenant.Guard) (tenant.Webhook, error) {
	if err := w.Validate(); err != nil {
		return tenant.Webhook{}, err
	}
	if err := audit.Validate(); err != nil {
		return tenant.Webhook{}, err
	}
	history, err := k.cursorHistory("webhook's start", w.Cursor)
	if err != nil {
		return tenant.Webhook{}, err
	}
	types := tenant.WebhookEventTypesText(w.EventTypes)
	format, mode := w.Format.OrDefault(), w.Mode.OrDefault()
	a, err := AddDetails(audit, tenant.DetailWebhookURL, tenant.WebhookAuditURL(w.URL), tenant.DetailWebhookEventTypes, types,
		tenant.DetailWebhookFormat, string(format), tenant.DetailWebhookMode, string(mode),
		tenant.DetailWebhookCredentialSet, strconv.FormatBool(len(w.SealedCredential) > 0),
		tenant.DetailWebhookAllowIdentified, strconv.FormatBool(w.AllowIdentified))
	if err != nil {
		return tenant.Webhook{}, err
	}
	var out tenant.Webhook
	err = k.Host.Write(ctx, "the webhook cannot be added", func(tx SendingTx) error {
		if err := tx.LockConfig(ctx); err != nil {
			return err
		}
		taken, err := exists(ctx, tx, `SELECT 1 FROM webhooks WHERE name = ?`, w.Name)
		if err != nil {
			return err
		}
		if taken {
			return fault.New(fault.Conflict, "the tenant has a webhook named "+w.Name)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO webhooks (name, url, event_types, state, paused_reason, history, cursor, attempt,
			next_attempt, last_attempt, last_code, last_phrase, consecutive_failures, created, updated, format, mode, credential, allow_identified)
			VALUES (?, ?, ?, 'active', '', ?, ?, 0, NULL, NULL, 0, '', 0, ?, ?, ?, ?, ?, ?)`,
			w.Name, w.URL, types, history, w.Cursor, k.D.Time(w.Now), k.D.Time(w.Now), string(format), string(mode),
			credentialArg(w.SealedCredential), k.D.Bool(w.AllowIdentified)); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO webhook_secrets (name, version, sealed, not_after) VALUES (?, 1, ?, NULL)`,
			w.Name, w.Sealed); err != nil {
			return err
		}
		if out, err = webhookInTx(ctx, tx, w.Name, ""); err != nil {
			return err
		}
		return tx.Audited(ctx, a, guard)
	})
	if err != nil {
		return tenant.Webhook{}, err
	}
	return out, nil
}

// Webhook implements tenant.Webhooks.
func (k Webhooks) Webhook(ctx context.Context, name string) (tenant.Webhook, error) {
	if err := tenant.ValidateName("webhook", name); err != nil {
		return tenant.Webhook{}, err
	}
	var out tenant.Webhook
	err := k.Host.Read(ctx, "the webhook cannot be read", func(tx SendingTx) error {
		var err error
		out, err = webhookInTx(ctx, tx, name, "")
		return err
	})
	return out, err
}

// ListWebhooks implements tenant.Webhooks.
func (k Webhooks) ListWebhooks(ctx context.Context, page master.Page) ([]tenant.Webhook, string, error) {
	if err := page.Validate(); err != nil {
		return nil, "", err
	}
	after := ""
	if page.Cursor != "" {
		f, err := DecodeCursor(page.Cursor, ListWebhooks, k.Host.Binding(), 1)
		if err != nil {
			return nil, "", err
		}
		after = f[0]
	}
	var out []tenant.Webhook
	err := k.Host.Read(ctx, "the webhooks cannot be listed", func(tx SendingTx) error {
		out = nil
		if err := tx.Query(ctx, `SELECT `+webhookColumns+` FROM webhooks WHERE name > ? ORDER BY name LIMIT ?`,
			[]any{after, page.Limit + 1}, func(r Row) error {
				w, err := scanWebhook(r)
				out = append(out, w)
				return err
			}); err != nil {
			return err
		}
		for i := range out {
			var err error
			if out[i].Secrets, err = secretVersions(ctx, tx, out[i].Name); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	out, last, more := Cut(out, page.Limit)
	if !more {
		return out, "", nil
	}
	return out, EncodeCursor(ListWebhooks, k.Host.Binding(), last.Name), nil
}

// SetWebhook implements tenant.Webhooks.
func (k Webhooks) SetWebhook(ctx context.Context, c tenant.WebhookChange, audit master.AuditEntry, guard tenant.Guard) (tenant.Webhook, error) {
	if err := c.Validate(); err != nil {
		return tenant.Webhook{}, err
	}
	if err := audit.Validate(); err != nil {
		return tenant.Webhook{}, err
	}
	var out tenant.Webhook
	err := k.Host.Write(ctx, "the webhook cannot be changed", func(tx SendingTx) error {
		if err := tx.LockConfig(ctx); err != nil {
			return err
		}
		stored, err := webhookInTx(ctx, tx, c.Name, k.D.Lock)
		if err != nil {
			return err
		}
		next, err := c.Apply(stored)
		if err != nil {
			return err
		}
		types := tenant.WebhookEventTypesText(next.EventTypes)
		if _, err := tx.Exec(ctx, `UPDATE webhooks SET url = ?, event_types = ?, format = ?, mode = ?, credential = ?, allow_identified = ?, updated = ?
			WHERE name = ?`, next.URL, types, string(next.Format), string(next.Mode), credentialArg(next.SealedCredential),
			k.D.Bool(next.AllowIdentified), k.D.Time(tenant.NextUpdated(stored.Updated, c.Now)), c.Name); err != nil {
			return err
		}
		if next.URL != stored.URL {
			// A retry waits on the old endpoint's failures; the new one is
			// tried at once, its attempts still counted toward the pause.
			if _, err := tx.Exec(ctx, `UPDATE webhooks SET next_attempt = NULL WHERE name = ?`, c.Name); err != nil {
				return err
			}
		}
		if next.Reason != stored.Reason {
			// A hold for a credential left out ends as a person's pause
			// (tenant.WebhookChange.Apply).
			if _, err := tx.Exec(ctx, `UPDATE webhooks SET paused_reason = ? WHERE name = ?`, string(next.Reason), c.Name); err != nil {
				return err
			}
			if err := healthEvent(ctx, tx, c.Name, c.Now); err != nil {
				return err
			}
		}
		if out, err = webhookInTx(ctx, tx, c.Name, ""); err != nil {
			return err
		}
		a, err := AddDetails(audit, tenant.DetailWebhookURL, tenant.WebhookAuditURL(next.URL), tenant.DetailWebhookEventTypes, types,
			tenant.DetailWebhookFormat, string(next.Format), tenant.DetailWebhookMode, string(next.Mode),
			tenant.DetailWebhookCredentialSet, strconv.FormatBool(len(next.SealedCredential) > 0),
			tenant.DetailWebhookAllowIdentified, strconv.FormatBool(next.AllowIdentified))
		if err != nil {
			return err
		}
		return tx.Audited(ctx, a, guard)
	})
	if err != nil {
		return tenant.Webhook{}, err
	}
	return out, nil
}

// credentialArg is a sealed credential as a statement writes it: NULL for
// none, so a webhook without one holds no empty value a reader could take
// for one.
func credentialArg(sealed []byte) any {
	if len(sealed) == 0 {
		return nil
	}
	return sealed
}

// RemoveWebhook implements tenant.Webhooks.
func (k Webhooks) RemoveWebhook(ctx context.Context, name string, audit master.AuditEntry, guard tenant.Guard) (tenant.Webhook, error) {
	if err := tenant.ValidateName("webhook", name); err != nil {
		return tenant.Webhook{}, err
	}
	if err := audit.Validate(); err != nil {
		return tenant.Webhook{}, err
	}
	var out tenant.Webhook
	err := k.Host.Write(ctx, "the webhook cannot be removed", func(tx SendingTx) error {
		if err := tx.LockConfig(ctx); err != nil {
			return err
		}
		stored, err := webhookInTx(ctx, tx, name, k.D.LockDelete)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM webhook_secrets WHERE name = ?`, name); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM webhook_attempts WHERE name = ?`, name); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM webhooks WHERE name = ?`, name); err != nil {
			return err
		}
		out = stored
		a, err := AddDetails(audit, tenant.DetailWebhookURL, tenant.WebhookAuditURL(stored.URL))
		if err != nil {
			return err
		}
		return tx.Audited(ctx, a, guard)
	})
	if err != nil {
		return tenant.Webhook{}, err
	}
	return out, nil
}

// RotateWebhookSecret implements tenant.WebhookControls.
func (k Webhooks) RotateWebhookSecret(ctx context.Context, r tenant.WebhookRotation, audit master.AuditEntry, guard tenant.Guard) (tenant.Webhook, error) {
	if err := r.Validate(); err != nil {
		return tenant.Webhook{}, err
	}
	a, err := AddDetails(audit, tenant.DetailWebhookSecretVersion, strconv.Itoa(r.Version))
	if err != nil {
		return tenant.Webhook{}, err
	}
	if err := a.Validate(); err != nil {
		return tenant.Webhook{}, err
	}
	var out tenant.Webhook
	err = k.Host.Write(ctx, "the webhook's secret cannot be rotated", func(tx SendingTx) error {
		stored, err := webhookInTx(ctx, tx, r.Name, k.D.Lock)
		if err != nil {
			return err
		}
		newest := 0
		if len(stored.Secrets) > 0 {
			newest = stored.Secrets[0].Version
		}
		if r.Version != newest+1 {
			return fault.New(fault.Conflict, "the webhook's newest secret is version "+strconv.Itoa(newest)+
				", so the next is "+strconv.Itoa(newest+1)+": another rotation came first")
		}
		// The newest signs on for the overlap; any older one still signing
		// stops now, so a delivery carries at most two signatures; and the
		// versions whose time is over are removed.
		if _, err := tx.Exec(ctx, `UPDATE webhook_secrets SET not_after = ? WHERE name = ? AND version = ?`,
			k.D.Time(r.Now.Add(r.Overlap)), r.Name, newest); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE webhook_secrets SET not_after = ? WHERE name = ? AND version < ? AND not_after > ?`,
			k.D.Time(r.Now), r.Name, newest, k.D.Time(r.Now)); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM webhook_secrets WHERE name = ? AND not_after IS NOT NULL AND not_after <= ?`,
			r.Name, k.D.Time(r.Now)); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO webhook_secrets (name, version, sealed, not_after) VALUES (?, ?, ?, NULL)`,
			r.Name, r.Version, r.Sealed); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE webhooks SET updated = ? WHERE name = ?`, k.D.Time(tenant.NextUpdated(stored.Updated, r.Now)), r.Name); err != nil {
			return err
		}
		if out, err = webhookInTx(ctx, tx, r.Name, ""); err != nil {
			return err
		}
		return tx.Audited(ctx, a, guard)
	})
	if err != nil {
		return tenant.Webhook{}, err
	}
	return out, nil
}

// control runs a person's change of a webhook's delivery: change, given the
// webhook locked, returns whether its state changed (a webhook_health event
// is then written) and the audit entry to write.
func (k Webhooks) control(ctx context.Context, message, name string, now time.Time, audit master.AuditEntry, guard tenant.Guard,
	change func(tx SendingTx, w tenant.Webhook) (bool, master.AuditEntry, error)) (tenant.Webhook, error) {
	if err := tenant.ValidateName("webhook", name); err != nil {
		return tenant.Webhook{}, err
	}
	if err := master.ValidateTime("time", now); err != nil {
		return tenant.Webhook{}, err
	}
	if err := audit.Validate(); err != nil {
		return tenant.Webhook{}, err
	}
	var out tenant.Webhook
	err := k.Host.Write(ctx, message, func(tx SendingTx) error {
		stored, err := webhookInTx(ctx, tx, name, k.D.Lock)
		if err != nil {
			return err
		}
		moved, a, err := change(tx, stored)
		if err != nil {
			return err
		}
		if out, err = webhookInTx(ctx, tx, name, ""); err != nil {
			return err
		}
		if moved {
			if err := healthEvent(ctx, tx, name, now); err != nil {
				return err
			}
		}
		return tx.Audited(ctx, a, guard)
	})
	if err != nil {
		return tenant.Webhook{}, err
	}
	return out, nil
}

// PauseWebhook implements tenant.WebhookControls.
func (k Webhooks) PauseWebhook(ctx context.Context, name string, now time.Time, audit master.AuditEntry, guard tenant.Guard) (tenant.Webhook, error) {
	return k.control(ctx, "the webhook cannot be paused", name, now, audit, guard, func(tx SendingTx, w tenant.Webhook) (bool, master.AuditEntry, error) {
		if w.State != tenant.WebhookActive {
			return false, audit, nil
		}
		_, err := tx.Exec(ctx, `UPDATE webhooks SET state = 'paused', paused_reason = 'requested', next_attempt = NULL, updated = ? WHERE name = ?`,
			k.D.Time(tenant.NextUpdated(w.Updated, now)), name)
		return true, audit, err
	})
}

// ResumeWebhook implements tenant.WebhookControls.
func (k Webhooks) ResumeWebhook(ctx context.Context, name, fromNow string, now time.Time, audit master.AuditEntry, guard tenant.Guard) (tenant.Webhook, error) {
	history := ""
	if fromNow != "" {
		var err error
		if history, err = k.cursorHistory("resume's cursor", fromNow); err != nil {
			return tenant.Webhook{}, err
		}
	}
	a, err := AddDetails(audit, tenant.DetailWebhookFromNow, strconv.FormatBool(fromNow != ""))
	if err != nil {
		return tenant.Webhook{}, err
	}
	return k.control(ctx, "the webhook cannot be resumed", name, now, a, guard, func(tx SendingTx, w tenant.Webhook) (bool, master.AuditEntry, error) {
		if err := w.ResumeRefusal(); err != nil {
			return false, a, err
		}
		switch {
		case fromNow != "":
			_, err := tx.Exec(ctx, `UPDATE webhooks SET cursor = ?, history = ? WHERE name = ?`, fromNow, history, name)
			if err != nil {
				return false, a, err
			}
		case w.State == tenant.WebhookActive:
			return false, a, nil
		case w.State == tenant.WebhookExpired:
			return false, a, tenant.Precondition("the webhook's place in the feed is past what the feed keeps; resume it from now, " +
				"and read the catalog for what happened meanwhile")
		}
		_, err := tx.Exec(ctx, `UPDATE webhooks SET state = 'active', paused_reason = '', attempt = 0, next_attempt = NULL,
			consecutive_failures = 0, updated = ? WHERE name = ?`, k.D.Time(tenant.NextUpdated(w.Updated, now)), name)
		return w.State != tenant.WebhookActive, a, err
	})
}

// HoldWebhookCredential implements tenant.WebhookCredentialHolds.
func (k Webhooks) HoldWebhookCredential(ctx context.Context, name string, now time.Time, audit master.AuditEntry) (tenant.Webhook, error) {
	return k.control(ctx, "the webhook cannot be held for its credential", name, now, audit, nil, func(tx SendingTx, w tenant.Webhook) (bool, master.AuditEntry, error) {
		if w.State == tenant.WebhookPaused && w.Reason == tenant.WebhookReasonCredentialLeftOut {
			return false, audit, nil
		}
		_, err := tx.Exec(ctx, `UPDATE webhooks SET state = 'paused', paused_reason = ?, next_attempt = NULL, updated = ? WHERE name = ?`,
			string(tenant.WebhookReasonCredentialLeftOut), k.D.Time(tenant.NextUpdated(w.Updated, now)), name)
		return true, audit, err
	})
}

// SkipWebhookEvent implements tenant.WebhookControls.
func (k Webhooks) SkipWebhookEvent(ctx context.Context, name, from, to string, skipped tenant.EventType, now time.Time, audit master.AuditEntry, guard tenant.Guard) (tenant.Webhook, error) {
	if !skipped.Valid() {
		return tenant.Webhook{}, fault.New(fault.Invalid, "a skipped event's type is one the feed writes")
	}
	history, err := k.cursorHistory("skip's cursor", to)
	if err != nil {
		return tenant.Webhook{}, err
	}
	a, err := AddDetails(audit, tenant.DetailWebhookSkipped, string(skipped))
	if err != nil {
		return tenant.Webhook{}, err
	}
	return k.control(ctx, "the webhook's event cannot be skipped", name, now, a, guard, func(tx SendingTx, w tenant.Webhook) (bool, master.AuditEntry, error) {
		if w.Cursor != from || w.History != history {
			return false, a, tenant.Precondition("the webhook's place in the feed moved since it was read; read it again")
		}
		_, err := tx.Exec(ctx, `UPDATE webhooks SET cursor = ?, attempt = 0, next_attempt = NULL, consecutive_failures = 0, updated = ?
			WHERE name = ?`, to, k.D.Time(tenant.NextUpdated(w.Updated, now)), name)
		return false, a, err
	})
}

// WebhookSecrets implements tenant.WebhookDeliveries. The sealed bytes are
// read as stored and handed back as they are; nothing here opens or logs
// them.
func (k Webhooks) WebhookSecrets(ctx context.Context, name string, now time.Time) ([]tenant.WebhookSecret, error) {
	if err := tenant.ValidateName("webhook", name); err != nil {
		return nil, err
	}
	var out []tenant.WebhookSecret
	err := k.Host.Read(ctx, "the webhook's secrets cannot be read", func(tx SendingTx) error {
		out = nil
		if has, err := exists(ctx, tx, `SELECT 1 FROM webhooks WHERE name = ?`, name); err != nil || !has {
			if err == nil {
				err = notFound("the tenant has no webhook named " + name)
			}
			return err
		}
		return tx.Query(ctx, `SELECT version, sealed, not_after FROM webhook_secrets WHERE name = ? AND (not_after IS NULL OR not_after > ?)
			ORDER BY version DESC LIMIT 2`, []any{name, k.D.Time(now)}, func(r Row) error {
			var s tenant.WebhookSecret
			var notAfter DBTime
			err := r.Scan(&s.Version, &s.Sealed, &notAfter)
			s.NotAfter = notAfter.T
			out = append(out, s)
			return err
		})
	})
	return out, err
}

// RecordWebhookDelivery implements tenant.WebhookDeliveries.
func (k Webhooks) RecordWebhookDelivery(ctx context.Context, d tenant.WebhookDelivery) (tenant.Webhook, error) {
	if err := d.Validate(); err != nil {
		return tenant.Webhook{}, err
	}
	// Every write is conditional on the place and the state the writer
	// read, in its one statement: on Postgres a second writer waits for the
	// first's row lock and then finds the condition false, so two workers
	// never both move one webhook.
	const where = ` WHERE name = ? AND cursor = ? AND state = 'active'`
	// A write that moves the cursor writes the history the new cursor names
	// with it, so the row never pairs a cursor with another history: after
	// a restart from the empty cursor, the first event read may be of a
	// history newer than the one the restart wrote, and a skip compares
	// both.
	var history string
	if d.Outcome == tenant.WebhookDelivered || d.Outcome == tenant.WebhookPassed {
		var err error
		if history, err = k.cursorHistory("delivery's new cursor", d.To); err != nil {
			return tenant.Webhook{}, err
		}
	}
	var query string
	var args []any
	switch d.Outcome {
	case tenant.WebhookDelivered:
		query = `UPDATE webhooks SET cursor = ?, history = ?, attempt = 0, next_attempt = NULL, last_attempt = ?, last_code = ?, last_phrase = ?,
			consecutive_failures = 0` + where
		args = []any{d.To, history, k.D.Time(d.Now), d.Code, d.Phrase}
	case tenant.WebhookPassed:
		query = `UPDATE webhooks SET cursor = ?, history = ?` + where
		args = []any{d.To, history}
	case tenant.WebhookRetry:
		counted := 0
		if d.Counted {
			counted = 1
		}
		query = `UPDATE webhooks SET attempt = attempt + ?, next_attempt = ?, last_attempt = ?, last_code = ?, last_phrase = ?,
			consecutive_failures = consecutive_failures + 1` + where
		args = []any{counted, k.D.Time(d.NextAttempt), k.D.Time(d.Now), d.Code, d.Phrase}
	case tenant.WebhookStopped:
		if d.Phrase == "" {
			// Stopped without an attempt (its place expired): what the last
			// attempt answered stays.
			query = `UPDATE webhooks SET state = ?, paused_reason = ?, next_attempt = NULL` + where
			args = []any{string(d.State), string(d.Reason)}
		} else {
			query = `UPDATE webhooks SET state = ?, paused_reason = ?, next_attempt = NULL, last_attempt = ?, last_code = ?,
				last_phrase = ?, consecutive_failures = consecutive_failures + 1` + where
			args = []any{string(d.State), string(d.Reason), k.D.Time(d.Now), d.Code, d.Phrase}
		}
	case tenant.WebhookRestarted:
		query = `UPDATE webhooks SET cursor = '', history = ?, attempt = 0, next_attempt = NULL` + where
		args = []any{d.History}
	}
	args = append(args, d.Name, d.From)
	var out tenant.Webhook
	err := k.Host.Write(ctx, "the webhook's delivery cannot be recorded", func(tx SendingTx) error {
		n, err := tx.Exec(ctx, query, args...)
		if err != nil {
			return err
		}
		if n == 0 {
			if has, err := exists(ctx, tx, `SELECT 1 FROM webhooks WHERE name = ?`, d.Name); err != nil || !has {
				if err == nil {
					err = notFound("the tenant has no webhook named " + d.Name)
				}
				return err
			}
			return fault.Wrap(fault.Conflict, tenant.ErrWebhookMoved, "the webhook's place in the feed or its state changed since it was read")
		}
		if err := k.logAttempt(ctx, tx, d); err != nil {
			return err
		}
		if out, err = webhookInTx(ctx, tx, d.Name, ""); err != nil {
			return err
		}
		if d.Outcome == tenant.WebhookStopped {
			return healthEvent(ctx, tx, d.Name, d.Now)
		}
		return nil
	})
	if err != nil {
		return tenant.Webhook{}, err
	}
	return out, nil
}
