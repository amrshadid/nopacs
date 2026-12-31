// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/amrshadid/nopacs/internal/driver/sqlkit"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The installation's event feed (tenant.InstallationFeed), on the events,
// event_marks, event_checkpoints, event_history and event_relays tables of
// migrations/master/0001_baseline.sql: the code of a tenant's feed (feed.go)
// on the master's database, so its commit order, cursors, retention and
// histories are a tenant's. Every change of the master writes its event
// with its audit entry, taking the feed's lock last (auditWithEvent): the
// acting key's row, and the rows a change locks, are always taken before
// it, so two changes never wait on each other in a cycle. The installation's
// webhooks are package sqlkit's one implementation, run in the master's
// transactions.

var _ tenant.InstallationFeed = (*Master)(nil)

// listInstallationEvents names the installation's feed in its cursors,
// apart from a tenant's feed and every other list.
const listInstallationEvents = "installation-events"

// installationBinding is what the installation's cursors and lists are
// bound to: there is one installation per master.
var installationBinding = sqlkit.Binding("installation")

// feed returns the installation's event feed (feed.go).
func (m *Master) feed() feed {
	return feed{b: &m.base, write: m.write, list: listInstallationEvents, binding: installationBinding}
}

// auditWithEvent writes the audit entry of a change of the master and the
// event it makes, in the change's transaction: both or neither.
func (m *Master) auditWithEvent(ctx context.Context, tx pgx.Tx, audit master.AuditEntry, e tenant.EventRecord) error {
	if err := insertAudit(ctx, tx, m.red, audit); err != nil {
		return err
	}
	return writeEvents(ctx, tx, e)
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
	err := m.write(ctx, "the tenant's changes cannot be copied", func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO event_relays (tenant, cursor) VALUES ($1, $2)
			ON CONFLICT (tenant) DO UPDATE SET cursor = EXCLUDED.cursor`, tenantName, after); err != nil {
			return err
		}
		n, err := appendIn(ctx, tx, copies)
		added = n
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
	err := m.feed().read(ctx, "where the tenants' changes are copied cannot be read", func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT tenant, cursor FROM event_relays`)
		type row struct{ tenant, cursor string }
		list, err := collect(rows, err, func(r scanner) (row, error) {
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
	var through *time.Time
	err := m.feed().read(ctx, "up to when keys expired are told cannot be read", func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT told_through FROM key_expiry_marks WHERE only_row`).Scan(&through)
	})
	if err != nil || through == nil {
		return time.Time{}, err
	}
	return through.UTC(), nil
}

// TellExpired implements tenant.InstallationFeed. The mark's row is locked
// before the feed's, as every writer of this feed takes the feed's last.
func (m *Master) TellExpired(ctx context.Context, through time.Time, notices []tenant.EventAppend) error {
	if err := master.ValidateTime("expiry mark", through); err != nil {
		return err
	}
	if err := tenant.ValidateInstallationAppends(notices); err != nil {
		return err
	}
	return m.write(ctx, "the keys expired cannot be told", func(tx pgx.Tx) error {
		var mark *time.Time
		if err := tx.QueryRow(ctx, `SELECT told_through FROM key_expiry_marks WHERE only_row FOR UPDATE`).Scan(&mark); err != nil {
			return err
		}
		if mark != nil && micros(through).Before(*mark) {
			return tenant.Precondition("the keys expired are told up to a later time; the clock that tells them went back")
		}
		if _, err := tx.Exec(ctx, `UPDATE key_expiry_marks SET told_through = $1 WHERE only_row`, micros(through)); err != nil {
			return err
		}
		_, err := appendIn(ctx, tx, notices)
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
// a change checks by inside its transaction, first, as every change of the
// master does (checkActor), so the check holds to the commit and no second
// connection is asked while the change holds the feed's lock.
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
	return h.m.write(ctx, message, func(tx pgx.Tx) error {
		if err := checkHostActor(ctx, tx, h.by); err != nil {
			return err
		}
		return fn(masterTx{sendingTx: sendingTx{tx: tx}, m: h.m})
	})
}

// Read implements sqlkit.SendingHost: one snapshot, read only.
func (h masterHost) Read(ctx context.Context, message string, fn func(sqlkit.SendingTx) error) error {
	return h.m.feed().read(ctx, message, func(tx pgx.Tx) error { return fn(masterTx{sendingTx: sendingTx{tx: tx}, m: h.m}) })
}

// Binding implements sqlkit.SendingHost.
func (masterHost) Binding(parts ...string) string {
	return sqlkit.Binding(append([]string{installationBinding}, parts...)...)
}

// masterTx is one of the master's transactions as the webhooks' code runs
// it: a tenant's statements but for what the master holds otherwise (no
// work, its own audit log and feed).
type masterTx struct {
	sendingTx
	m *Master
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
// its feed (tenant.ConfigEvent), taking the feed's lock last. The caller
// was checked at the start of the transaction (masterHost.Write); the
// guard the shared code hands is nil.
func (x masterTx) Audited(ctx context.Context, audit master.AuditEntry, _ tenant.Guard) error {
	return x.m.auditConfig(ctx, x.tx, audit)
}

// auditConfig writes the audit entry of a change of the installation's
// configuration and its config_changed event (configEvent).
func (m *Master) auditConfig(ctx context.Context, tx pgx.Tx, audit master.AuditEntry) error {
	if err := insertAudit(ctx, tx, m.red, audit); err != nil {
		return err
	}
	return configEvent(ctx, tx, audit)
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
	return m.webhooks(&by).SetWebhook(ctx, c, audit, nil)
}

// RemoveInstallationWebhook implements tenant.InstallationWebhooks.
func (m *Master) RemoveInstallationWebhook(ctx context.Context, name string, audit master.AuditEntry, by master.Actor) (tenant.Webhook, error) {
	return m.webhooks(&by).RemoveWebhook(ctx, name, audit, nil)
}

// RotateInstallationWebhookSecret implements tenant.InstallationWebhooks.
func (m *Master) RotateInstallationWebhookSecret(ctx context.Context, r tenant.WebhookRotation, audit master.AuditEntry, by master.Actor) (tenant.Webhook, error) {
	return m.webhooks(&by).RotateWebhookSecret(ctx, r, audit, nil)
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

// checkHostActor checks by inside a change of the installation's webhooks,
// first in its transaction; nil is the server's own write of a delivery,
// which no person makes.
func checkHostActor(ctx context.Context, tx pgx.Tx, by *master.Actor) error {
	if by == nil {
		return nil
	}
	return checkActor(ctx, tx, *by, tenantLock{})
}
