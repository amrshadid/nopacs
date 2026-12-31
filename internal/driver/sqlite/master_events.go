// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/amrshadid/nopacs/internal/driver/sqlkit"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The installation's event feed (tenant.InstallationFeed), on the events,
// event_marks, event_checkpoints, event_history and event_relays tables of
// migrations/master/0001_baseline.sql: the code of a tenant's feed (feed.go)
// on the master's file, so its commit order, cursors, retention and
// histories are a tenant's. Every change of the master writes its event
// with its audit entry (auditWithEvent); the installation's webhooks
// (webhooks, webhook_secrets, webhook_attempts) are package sqlkit's one
// implementation, run in the master's transactions.

var _ tenant.InstallationFeed = (*Master)(nil)

// listInstallationEvents names the installation's feed in its cursors,
// apart from a tenant's feed and every other list.
const listInstallationEvents = "installation-events"

// installationBinding is what the installation's cursors and lists are
// bound to: there is one installation per master.
var installationBinding = sqlkit.Binding("installation")

// feed returns the installation's event feed (feed.go).
func (m *Master) feed() feed {
	return feed{b: &m.base, ready: func(ctx context.Context) error { _, err := m.ready(ctx); return err },
		list: listInstallationEvents, binding: installationBinding}
}

// auditWithEvent writes the audit entry of a change of the master and the
// event it makes, in the change's transaction: both or neither.
func auditWithEvent(ctx context.Context, tx *sql.Tx, s *statements, audit master.AuditEntry, e tenant.EventRecord) error {
	if err := insertAudit(ctx, tx, s, audit); err != nil {
		return err
	}
	_, err := writeEvent(ctx, tx, e, nil)
	return err
}

// AppendEvents implements tenant.Feed: only what the server tells the
// installation's feed (tenant.ValidateInstallationAppends).
func (m *Master) AppendEvents(ctx context.Context, events []tenant.EventAppend) (int, error) {
	if err := tenant.ValidateInstallationAppends(events); err != nil {
		return 0, err
	}
	return m.feed().appendEvents(ctx, events)
}

// ReadEvents implements tenant.Feed.
func (m *Master) ReadEvents(ctx context.Context, after string, types []tenant.EventType, limit int) (tenant.EventPage, error) {
	return m.feed().readEvents(ctx, after, types, limit)
}

// EventCursorHistory implements tenant.Feed.
func (m *Master) EventCursorHistory(cursor string) (string, error) {
	return m.feed().cursorHistory(cursor)
}

// EventCursor implements tenant.Feed.
func (m *Master) EventCursor(ctx context.Context) (string, error) {
	return m.feed().eventCursor(ctx)
}

// CheckpointEvents implements tenant.Feed.
func (m *Master) CheckpointEvents(ctx context.Context, at time.Time) error {
	return m.feed().checkpoint(ctx, at)
}

// PruneEvents implements tenant.Feed.
func (m *Master) PruneEvents(ctx context.Context, before time.Time, limit int) (int, bool, error) {
	return m.feed().prune(ctx, before, limit)
}

// RelayEvents implements tenant.InstallationFeed.
func (m *Master) RelayEvents(ctx context.Context, tenantName, after string, copies []tenant.EventAppend) (int, error) {
	if err := tenant.ValidateRelay(tenantName, after, copies); err != nil {
		return 0, err
	}
	var added int
	err := m.feed().write(ctx, "the tenant's changes cannot be copied", func(tx *sql.Tx) error {
		n, err := appendIn(ctx, tx, copies)
		if err != nil {
			return err
		}
		added = n
		_, err = tx.ExecContext(ctx, `INSERT INTO event_relays (tenant, cursor) VALUES (?, ?)
			ON CONFLICT (tenant) DO UPDATE SET cursor = excluded.cursor`, tenantName, after)
		return err
	})
	if err != nil {
		return 0, err
	}
	return added, nil
}

// RelayCursors implements tenant.InstallationFeed.
func (m *Master) RelayCursors(ctx context.Context) (map[string]string, error) {
	out := map[string]string{}
	err := m.feed().readTx(ctx, "where the tenants' changes are copied cannot be read", func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT tenant, cursor FROM event_relays`)
		type row struct{ tenant, cursor string }
		list, err := collect(rows, err, func(r interface{ Scan(...any) error }) (row, error) {
			var v row
			return v, r.Scan(&v.tenant, &v.cursor)
		})
		for _, v := range list {
			out[v.tenant] = v.cursor
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ExpiredThrough implements tenant.InstallationFeed.
func (m *Master) ExpiredThrough(ctx context.Context) (time.Time, error) {
	var through sql.NullInt64
	err := m.feed().readTx(ctx, "up to when keys expired are told cannot be read", func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT told_through FROM key_expiry_marks WHERE one = 1`).Scan(&through)
	})
	if err != nil || !through.Valid {
		return time.Time{}, err
	}
	return fromMicros(through.Int64), nil
}

// TellExpired implements tenant.InstallationFeed.
func (m *Master) TellExpired(ctx context.Context, through time.Time, notices []tenant.EventAppend) error {
	if err := master.ValidateTime("expiry mark", through); err != nil {
		return err
	}
	if err := tenant.ValidateInstallationAppends(notices); err != nil {
		return err
	}
	return m.feed().write(ctx, "the keys expired cannot be told", func(tx *sql.Tx) error {
		var mark sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT told_through FROM key_expiry_marks WHERE one = 1`).Scan(&mark); err != nil {
			return err
		}
		if mark.Valid && micros(through) < mark.Int64 {
			return tenant.Precondition("the keys expired are told up to a later time; the clock that tells them went back")
		}
		if _, err := appendIn(ctx, tx, notices); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE key_expiry_marks SET told_through = ? WHERE one = 1`, micros(through))
		return err
	})
}

// webhooks returns the installation's webhooks, changed by by (nil for
// the server's own writes of a delivery and for reads, which check none): package
// sqlkit's implementation on the master's transactions.
func (m *Master) webhooks(by *master.Actor) sqlkit.Webhooks {
	return sqlkit.Webhooks{Host: masterHost{m: m, by: by}, D: sendingDialect, History: m.EventCursorHistory}
}

// masterHost runs the installation webhooks' transactions on the master:
// a change checks by inside its transaction, before it reads or writes
// anything else, as every change of the master does (checkActor).
type masterHost struct {
	m  *Master
	by *master.Actor
}

// Write implements sqlkit.SendingHost.
func (h masterHost) Write(ctx context.Context, message string, fn func(sqlkit.SendingTx) error) error {
	if h.by != nil {
		if err := h.by.Validate(); err != nil {
			return err
		}
	}
	return h.m.write(ctx, message, func(tx *sql.Tx, s *statements) error {
		if err := checkHostActor(ctx, tx, s, h.by); err != nil {
			return err
		}
		return fn(masterTx{sendingTx: sendingTx{tx: tx}, s: s})
	})
}

// Read implements sqlkit.SendingHost.
func (h masterHost) Read(ctx context.Context, message string, fn func(sqlkit.SendingTx) error) error {
	return h.m.feed().readTx(ctx, message, func(tx *sql.Tx) error { return fn(masterTx{sendingTx: sendingTx{tx: tx}}) })
}

// Binding implements sqlkit.SendingHost.
func (masterHost) Binding(parts ...string) string {
	return sqlkit.Binding(append([]string{installationBinding}, parts...)...)
}

// masterTx is one of the master's transactions as the webhooks' code runs
// it: a tenant's statements but for what the master holds otherwise (no
// work, its own audit log and feed); s is nil in a read.
type masterTx struct {
	sendingTx
	s *statements
}

// errNoWork is the master's answer to what only a tenant holds.
var errNoWork = errors.New("the master holds no units of work")

// Enqueue implements sqlkit.SendingTx: the master holds no work.
func (masterTx) Enqueue(context.Context, tenant.Work, time.Time) (tenant.Work, bool, error) {
	return tenant.Work{}, false, fault.Wrap(fault.Internal, errNoWork, "the master holds no units of work")
}

// CheckFence implements sqlkit.SendingTx: the master holds no work.
func (masterTx) CheckFence(context.Context, tenant.WorkFence) error {
	return fault.Wrap(fault.Internal, errNoWork, "the master holds no units of work")
}

// Audited implements sqlkit.SendingTx: the entry in the master's log and
// the config_changed event of a change of the installation's webhooks in
// its feed (tenant.ConfigEvent). The caller was checked at the start of the
// transaction (masterHost.Write); the guard the shared code hands is nil.
func (x masterTx) Audited(ctx context.Context, audit master.AuditEntry, _ tenant.Guard) error {
	return auditConfig(ctx, x.tx, x.s, audit)
}

// auditConfig writes the audit entry of a change of the installation's
// configuration and its config_changed event (tenant.ConfigEvent).
func auditConfig(ctx context.Context, tx *sql.Tx, s *statements, audit master.AuditEntry) error {
	if err := insertAudit(ctx, tx, s, audit); err != nil {
		return err
	}
	e, ok, err := tenant.ConfigEvent(audit)
	if err != nil || !ok {
		return err
	}
	_, err = writeEvent(ctx, tx, e, nil)
	return err
}

// AddInstallationWebhook implements tenant.InstallationWebhooks.
func (m *Master) AddInstallationWebhook(ctx context.Context, w tenant.NewWebhook, audit master.AuditEntry, by master.Actor) (tenant.Webhook, error) {
	return m.webhooks(&by).AddWebhook(ctx, w, audit, nil)
}

// Webhook implements tenant.InstallationWebhooks.
func (m *Master) Webhook(ctx context.Context, name string) (tenant.Webhook, error) {
	return m.webhooks(nil).Webhook(ctx, name)
}

// ListWebhooks implements tenant.InstallationWebhooks.
func (m *Master) ListWebhooks(ctx context.Context, page master.Page) ([]tenant.Webhook, string, error) {
	return m.webhooks(nil).ListWebhooks(ctx, page)
}

// SetInstallationWebhook implements tenant.InstallationWebhooks.
func (m *Master) SetInstallationWebhook(ctx context.Context, c tenant.WebhookChange, audit master.AuditEntry, by master.Actor) (tenant.Webhook, error) {
	out, err := m.webhooks(&by).SetWebhook(ctx, c, audit, nil)
	if err == nil {
		m.forgetLog(ctx)
	}
	return out, err
}

// RemoveInstallationWebhook implements tenant.InstallationWebhooks.
func (m *Master) RemoveInstallationWebhook(ctx context.Context, name string, audit master.AuditEntry, by master.Actor) (tenant.Webhook, error) {
	out, err := m.webhooks(&by).RemoveWebhook(ctx, name, audit, nil)
	if err == nil {
		m.forgetLog(ctx)
	}
	return out, err
}

// RotateInstallationWebhookSecret implements tenant.InstallationWebhooks.
func (m *Master) RotateInstallationWebhookSecret(ctx context.Context, r tenant.WebhookRotation, audit master.AuditEntry, by master.Actor) (tenant.Webhook, error) {
	out, err := m.webhooks(&by).RotateWebhookSecret(ctx, r, audit, nil)
	if err == nil {
		m.forgetLog(ctx)
	}
	return out, err
}

// PauseInstallationWebhook implements tenant.InstallationWebhooks.
func (m *Master) PauseInstallationWebhook(ctx context.Context, name string, now time.Time, audit master.AuditEntry, by master.Actor) (tenant.Webhook, error) {
	return m.webhooks(&by).PauseWebhook(ctx, name, now, audit, nil)
}

// ResumeInstallationWebhook implements tenant.InstallationWebhooks.
func (m *Master) ResumeInstallationWebhook(ctx context.Context, name, fromNow string, now time.Time, audit master.AuditEntry, by master.Actor) (tenant.Webhook, error) {
	return m.webhooks(&by).ResumeWebhook(ctx, name, fromNow, now, audit, nil)
}

// SkipInstallationWebhookEvent implements tenant.InstallationWebhooks.
func (m *Master) SkipInstallationWebhookEvent(ctx context.Context, name, from, to string, skipped tenant.EventType, now time.Time, audit master.AuditEntry, by master.Actor) (tenant.Webhook, error) {
	return m.webhooks(&by).SkipWebhookEvent(ctx, name, from, to, skipped, now, audit, nil)
}

// WebhookSecrets implements tenant.WebhookDeliveries.
func (m *Master) WebhookSecrets(ctx context.Context, name string, now time.Time) ([]tenant.WebhookSecret, error) {
	return m.webhooks(nil).WebhookSecrets(ctx, name, now)
}

// RecordWebhookDelivery implements tenant.WebhookDeliveries: the server's
// own write, which no person makes.
func (m *Master) RecordWebhookDelivery(ctx context.Context, d tenant.WebhookDelivery) (tenant.Webhook, error) {
	return m.webhooks(nil).RecordWebhookDelivery(ctx, d)
}

// ListWebhookAttempts implements tenant.WebhookDeliveries.
func (m *Master) ListWebhookAttempts(ctx context.Context, name string, page master.Page) ([]tenant.WebhookAttempt, string, error) {
	return m.webhooks(nil).ListWebhookAttempts(ctx, name, page)
}

// checkHostActor checks by inside a change of the installation's webhooks;
// nil is the server's own write of a delivery, which no person makes.
func checkHostActor(ctx context.Context, tx *sql.Tx, s *statements, by *master.Actor) error {
	if by == nil {
		return nil
	}
	return checkActor(ctx, tx, s, *by)
}

// forgetLog copies the write-ahead log into the database and truncates it
// to nothing (sqlite.org/pragma.html#pragma_wal_checkpoint, TRUNCATE) after
// a change that let a sealed secret go (an installation webhook's secret
// or credential removed, rotated away or replaced): secure_delete zeroes
// the database's pages, but the frames that wrote the secret stay in the
// -wal file until an automatic checkpoint resets the log, which a quiet
// installation may not reach for days. The change is committed whatever
// the checkpoint does; a failed one is done by the next.
//
// A revoked key keeps its hash in its row by design, so a revoke is not
// such a change.
func (m *Master) forgetLog(ctx context.Context) {
	var busy, logged, copied int
	_ = m.p.write.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &logged, &copied)
}
