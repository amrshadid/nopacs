// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/driver"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/obs"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestOperationsWatchMeasuresWebhookLag guards the lag an operator alerts on:
// the age of the oldest event a webhook has not delivered is the time since
// that event, a webhook that is caught up reads 0, and a webhook the feed
// holds no event after reads 0 rather than the age of the feed.
func TestOperationsWatchMeasuresWebhookLag(t *testing.T) {
	r := newWorkRig(t)
	ev := r.db.(tenant.Events)
	// A store keeps times to the microsecond (tenant.NewEvent), so a clock
	// read to the nanosecond would add its fraction of a microsecond to
	// every lag measured from it.
	now := time.Now().Truncate(time.Microsecond)
	addHook := func(name string) {
		t.Helper()
		sec, err := secret.MakeWebhookSecret()
		if err != nil {
			t.Fatal(err)
		}
		sealed, err := place.SealWebhookSecret(r.keys, workTenantID, name, 1, sec)
		if err != nil {
			t.Fatal(err)
		}
		cursor, err := ev.EventCursor(r.ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.db.(tenant.Webhooks).AddWebhook(r.ctx, tenant.NewWebhook{Name: name, URL: "https://hooks.example.org/" + name,
			Cursor: cursor, Sealed: sealed, Now: now}, r.audit(), nil); err != nil {
			t.Fatal(err)
		}
	}
	addHook("behind")
	var batch []tenant.EventAppend
	for i, age := range []time.Duration{90 * time.Second, 30 * time.Second} {
		free := int64(i)
		e, err := tenant.NewEvent(&tenant.StorageSpaceChanged{Storage: "main", State: tenant.StorageNearlyFull, UsedBytes: 1 << 20, FreeBytes: &free}, now.Add(-age))
		if err != nil {
			t.Fatal(err)
		}
		batch = append(batch, tenant.EventAppend{Key: "k" + strconv.Itoa(i), Event: e})
	}
	if _, err := ev.AppendEvents(r.ctx, batch); err != nil {
		t.Fatal(err)
	}
	addHook("caught-up")

	w := &operationsWatch{name: "lab", store: r.db, now: func() time.Time { return now }, log: slog.New(slog.DiscardHandler)}
	if err := w.Check(r.ctx); err != nil {
		t.Fatal(err)
	}
	m, ok := w.measure()
	if !ok {
		t.Fatal("a look measured nothing")
	}
	got := map[string]time.Duration{}
	for _, h := range m.hooks {
		got[h.name] = h.lag
	}
	if got["behind"] != 90*time.Second || got["caught-up"] != 0 || len(got) != 2 {
		t.Errorf("the webhooks' lag is %v, want behind 90s and caught-up 0", got)
	}
}

// TestOperationsMetricsAreDescribedAndKeepToFixedLabels guards the text a
// scrape returns for the metrics an operator alerts on: each is described
// with its type and help, whatever the installation holds, and no label
// carries anything but a name an admin made (tenant, webhook) or a value of a
// fixed list of the server.
func TestOperationsMetricsAreDescribedAndKeepToFixedLabels(t *testing.T) {
	ops := &operationsWatches{}
	w := &operationsWatch{name: "lab", store: struct{}{}, measured: true, last: operationsMeasure{
		steps:  []tenant.StepCount{{Step: reception.State("archived"), Receptions: 3}},
		failed: 2,
		jobs:   []tenant.JobStateCount{{State: tenant.JobState("running"), Jobs: 2}},
		hooks:  []hookLag{{name: "platform", lag: 42 * time.Second}},
	}}
	ops.set("lab", w)
	backups := &backupWatch{}
	text := scrape(t, obs.Sources{
		Counters: func() []obs.Counter { return operationsCounters(&runningPipelines{}, ops, nil) },
		Gauges:   func() []obs.Gauge { return append(ops.gauges(nil), operationsGauges(nil, backups)...) },
	})
	want := map[string]string{
		"nopacs_receive_files_landed_total": "counter", "nopacs_receive_files_held_total": "counter",
		"nopacs_receive_files_dropped_total": "counter", "nopacs_receive_files_refused_total": "counter", "nopacs_receive_step_failures_total": "counter",
		"nopacs_send_failures_total": "counter", "nopacs_storage_errors_total": "counter",
		"nopacs_postgres_pool_waits_total": "counter", "nopacs_receptions_in_progress": "gauge",
		"nopacs_jobs_in_progress": "gauge", "nopacs_receptions_failed": "gauge", "nopacs_webhook_oldest_undelivered_seconds": "gauge",
		"nopacs_postgres_pool_connections": "gauge", "nopacs_incoming_free_bytes": "gauge",
		"nopacs_incoming_total_bytes": "gauge", "nopacs_last_backup_timestamp_seconds": "gauge",
	}
	for name, typ := range want {
		if !strings.Contains(text, "# HELP "+name+" ") || !strings.Contains(text, "# TYPE "+name+" "+typ+"\n") {
			t.Errorf("the scrape does not describe %s as a %s with a help:\n%s", name, typ, text)
		}
	}
	fixed := map[string][]string{
		"driver": {"directory", "s3"}, "class": {"unavailable", "internal"}, "tenant": {"lab"}, "step": {"archived"},
		"state": {"running"}, "kind": {"master", "tenant"}, "database": {"master"}, "webhook": {"platform"},
	}
	for _, line := range strings.Split(text, "\n") {
		_, rest, ok := strings.Cut(line, "{")
		if !ok || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "nopacs_request") || strings.HasPrefix(line, "nopacs_tenants") {
			continue
		}
		inside, _, _ := strings.Cut(rest, "}")
		for pair := range strings.SplitSeq(inside, ",") {
			k, v, _ := strings.Cut(pair, "=")
			v = strings.Trim(v, `"`)
			if allowed, ok := fixed[k]; !ok || !slices.Contains(allowed, v) {
				t.Errorf("the sample %q has the label %s=%q, which is not one of the fixed values %v", line, k, v, fixed[k])
			}
		}
	}
	if !strings.Contains(text, `nopacs_receptions_failed{tenant="lab"} 2`) {
		t.Errorf("the scrape lacks the failed receptions of the tenant:\n%s", text)
	}
	if !strings.Contains(text, `nopacs_webhook_oldest_undelivered_seconds{tenant="lab",webhook="platform"} 42`) {
		t.Errorf("the scrape lacks the webhook's lag:\n%s", text)
	}
}

// scrape writes the text a scrape of src returns.
func scrape(t *testing.T, src obs.Sources) string {
	t.Helper()
	var b bytes.Buffer
	if err := obs.NewMetrics(src).WriteText(&b); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// TestBackupWatchReadsTheLastBackupThatEndedWhole guards the time of the last
// backup: only the entry of a backup whose stream ended complete counts. A
// backup that opened and never ended, one that ended cut short, and a refused
// one are not backups; with none known the metric is described with no
// sample.
func TestBackupWatchReadsTheLastBackupThatEndedWhole(t *testing.T) {
	ctx := context.Background()
	m, err := driver.OpenMaster(ctx, driver.SQLiteScheme+filepath.Join(t.TempDir(), "master.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	if err := m.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Second)
	// The first looks happen before the entries made below, as a server
	// started earlier would see them: a look that finds none reads only
	// since itself the next time.
	clock := now.Add(-4 * time.Hour)
	b := &backupWatch{master: m, log: slog.New(slog.NewTextHandler(io.Discard, nil)), now: func() time.Time { return clock }}
	if g := b.gauges(); len(g) != 1 || !g[0].Empty {
		t.Fatalf("before any look the gauge is %+v, want described with no sample", g)
	}
	seq := 0
	entry := func(at time.Duration, outcome master.Outcome, details map[string]string) {
		t.Helper()
		seq++
		e := master.AuditEntry{ID: "bk-" + strconv.Itoa(seq), Time: now.Add(-at), LocalUser: "501", Method: nopacsv1connect.BackupServiceCreateBackupProcedure,
			Outcome: outcome, RequestID: "request-" + strconv.Itoa(seq), Details: details}
		if err := m.AppendAudit(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	entry(3*time.Hour, master.OutcomeDone, map[string]string{"stream": "opened"})
	if err := b.Check(ctx); err != nil {
		t.Fatal(err)
	}
	if g := b.gauges(); !g[0].Empty {
		t.Errorf("a backup that only opened gave %+v, want none", g)
	}
	clock = now
	entry(2*time.Hour, master.OutcomeDone, map[string]string{"stream": "ended", "ended": "complete"})
	entry(time.Hour, master.OutcomeFailed, map[string]string{"stream": "ended", "ended": "canceled"})
	entry(30*time.Minute, master.OutcomeDone, map[string]string{"stream": "opened"})
	if err := b.Check(ctx); err != nil {
		t.Fatal(err)
	}
	g := b.gauges()
	if g[0].Empty || g[0].Value != float64(now.Add(-2*time.Hour).Unix()) {
		t.Errorf("the last backup is %+v, want the complete one two hours ago (%d)", g, now.Add(-2*time.Hour).Unix())
	}
}

// fakePool is a store that reports a pool, as a Postgres store does.
type fakePool struct{ acquired int32 }

func (f fakePool) PoolStat() (acquired, idle, total, maxConns int32, waits int64) {
	return f.acquired, 1, 4, 10, 7
}

// TestPoolMetricsKeepAMasterAndATenantNamedMasterApart guards the pool
// series: a tenant an admin names "master" has a pool of its own, and its
// samples must not repeat the labels of the master's, or a scrape holds two
// series with one identity.
func TestPoolMetricsKeepAMasterAndATenantNamedMasterApart(t *testing.T) {
	ops := &operationsWatches{}
	ops.set("master", &operationsWatch{name: "master", store: fakePool{acquired: 3}})
	text := scrape(t, obs.Sources{
		Counters: func() []obs.Counter { return ops.poolCounters(fakePool{acquired: 1}) },
		Gauges:   func() []obs.Gauge { return ops.gauges(fakePool{acquired: 1}) },
	})
	seen := map[string]int{}
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "nopacs_postgres_pool") {
			id, _, _ := strings.Cut(line, " ")
			seen[id]++
			if seen[id] > 1 {
				t.Errorf("the series %s appears twice:\n%s", id, text)
			}
		}
	}
	for _, want := range []string{
		`nopacs_postgres_pool_connections{kind="master",database="master",state="acquired"} 1`,
		`nopacs_postgres_pool_connections{kind="tenant",database="master",state="acquired"} 3`,
		`nopacs_postgres_pool_waits_total{kind="master",database="master"} 7`,
		`nopacs_postgres_pool_waits_total{kind="tenant",database="master"} 7`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the scrape lacks %s:\n%s", want, text)
		}
	}
}

// auditLooks wraps a master store and records how far back each audit read
// began.
type auditLooks struct {
	master.Store
	since []time.Time
}

func (a *auditLooks) ListAudit(ctx context.Context, f master.AuditFilter, p master.Page) ([]master.AuditEntry, string, error) {
	a.since = append(a.since, f.Since)
	return a.Store.ListAudit(ctx, f, p)
}

// TestBackupWatchDoesNotRescanFortyDaysWhileNoneIsKnown guards the cost of
// the watch on an installation that makes no backup through the API: after a
// look that found none in every window, the next reads only since that look,
// not the forty days again.
func TestBackupWatchDoesNotRescanFortyDaysWhileNoneIsKnown(t *testing.T) {
	ctx := context.Background()
	m, err := driver.OpenMaster(ctx, driver.SQLiteScheme+filepath.Join(t.TempDir(), "master.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	if err := m.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	looks := &auditLooks{Store: m}
	now := time.Now().Truncate(time.Second)
	b := &backupWatch{master: looks, log: slog.New(slog.DiscardHandler), longest: func(context.Context) (time.Duration, error) { return time.Hour, nil }, now: func() time.Time { return now }}
	if err := b.Check(ctx); err != nil {
		t.Fatal(err)
	}
	if len(looks.since) != len(backupLookbacks) {
		t.Fatalf("the first look read %d windows, want %d", len(looks.since), len(backupLookbacks))
	}
	now = now.Add(5 * time.Minute)
	looks.since = nil
	if err := b.Check(ctx); err != nil {
		t.Fatal(err)
	}
	if len(looks.since) != 1 || now.Sub(looks.since[0]) > time.Hour+10*time.Minute {
		t.Errorf("the second look read since %v, want one window of minutes", looks.since)
	}
	// The window is the setting's one hour and a minute past the look, not
	// the seven days of the ceiling.
	if got := now.Sub(looks.since[0]); got > time.Hour+10*time.Minute {
		t.Errorf("the second look began %v before it, want about the setting's hour", got)
	}
	// A backup made after the first look is found by the narrow window.
	e := master.AuditEntry{ID: "bk-1", Time: now.Add(-time.Minute), LocalUser: "501", Method: nopacsv1connect.BackupServiceCreateBackupProcedure,
		Outcome: master.OutcomeDone, RequestID: "request-1", Details: map[string]string{"stream": "ended", "ended": "complete"}}
	if err := m.AppendAudit(ctx, e); err != nil {
		t.Fatal(err)
	}
	if err := b.Check(ctx); err != nil {
		t.Fatal(err)
	}
	if g := b.gauges(); g[0].Empty {
		t.Error("a backup made after a look that found none was not found")
	}
	// Once the backups stop, a look that finds none moves the window on from
	// the backup: the second look after it reads minutes, not the days
	// since the backup.
	for range 2 {
		now = now.Add(5 * time.Minute)
		looks.since = nil
		if err := b.Check(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if len(looks.since) != 1 || now.Sub(looks.since[0]) > time.Hour+10*time.Minute {
		t.Errorf("the look after a backup and two looks with none read since %v, want one window of minutes", looks.since)
	}
}

// TestBackupWatchFindsABackupThatRanLongerThanTheLooks guards the time of a
// backup that streams for a while: its entry is stamped when its request
// began, so looks made while it runs, which find nothing, must not move the
// window past that stamp. After a look, a backup stamped five minutes
// before it, and three more looks at five-minute steps, the gauge holds it.
func TestBackupWatchFindsABackupThatRanLongerThanTheLooks(t *testing.T) {
	ctx := context.Background()
	m, err := driver.OpenMaster(ctx, driver.SQLiteScheme+filepath.Join(t.TempDir(), "master.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	if err := m.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	start := time.Now().Truncate(time.Second)
	now := start
	b := &backupWatch{master: m, log: slog.New(slog.DiscardHandler), longest: func(context.Context) (time.Duration, error) { return 6 * time.Hour, nil }, now: func() time.Time { return now }}
	if err := b.Check(ctx); err != nil {
		t.Fatal(err)
	}
	e := master.AuditEntry{ID: "bk-1", Time: start.Add(-5 * time.Minute), LocalUser: "501", Method: nopacsv1connect.BackupServiceCreateBackupProcedure,
		Outcome: master.OutcomeDone, RequestID: "request-1", Details: map[string]string{"stream": "ended", "ended": "complete"}}
	if err := m.AppendAudit(ctx, e); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		now = now.Add(5 * time.Minute)
		if err := b.Check(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if g := b.gauges(); g[0].Empty || g[0].Value != float64(start.Add(-5*time.Minute).Unix()) {
		t.Errorf("the gauge is %+v, want the backup that started at %d", g, start.Add(-5*time.Minute).Unix())
	}
}
