// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/obs"
)

// backupWatchInterval is how often the master's audit log is read for the
// last backup that ended whole. The age of a backup is counted in hours, so
// five minutes is soon enough, and each look reads at most a few entries.
const backupWatchInterval = 5 * time.Minute

// backupLookbacks are how far back a look reads while no backup is known,
// each wider than the one before, so the first look after a start reads a
// small window when a backup is recent and the wide one only when it is not.
// A backup older than the last is reported as none, which an alert on the
// metric's absence treats as no backup at all.
var backupLookbacks = []time.Duration{time.Hour, 25 * time.Hour, 8 * 24 * time.Hour, 40 * 24 * time.Hour}

// backupLongest is the longest a backup over the API can run: the ceiling of
// the setting backup.max-duration, 7 days. A look uses it only when the
// setting cannot be read; otherwise it reads back the setting's value (6
// hours by default), so a look does not read days of the log every five
// minutes. A backup's audit entry is stamped when its request began, so a
// look reads back this far before the last time it read, or before the last
// backup.
const backupLongest = 7 * 24 * time.Hour

// backupLookEntries bounds the entries one window reads: a backup writes two
// (when its stream opens and when it ends), so this holds the last few.
const backupLookEntries = 20

// metricLastBackup is the name of the gauge of the last whole backup's time.
const metricLastBackup = "nopacs_last_backup_timestamp_seconds"

// backupWatch keeps the start time of the last backup that ended whole: one
// made through the API, read from the master's audit log, where CreateBackup
// writes an entry when its stream ends, or one the server made by itself,
// read from the master's record of those (master.BackupRuns). A backup that ended any other way (a client that left, the time
// limit) is no backup and is not counted. A runner: Start begins its looks
// and Stop ends them.
type backupWatch struct {
	master master.Store
	log    *slog.Logger
	now    func() time.Time
	// longest reads the installation's backup.max-duration; nil, or an error,
	// is backupLongest.
	longest func(ctx context.Context) (time.Duration, error)
	// interval is how often it looks; 0 is backupWatchInterval.
	interval time.Duration

	mu   sync.Mutex
	last time.Time
	// run is when the last whole backup the server made by itself began.
	run time.Time
	// missedAt is when a look last read the log through: the next reads only
	// since the later of that and the last backup, not the forty days again.
	missedAt time.Time

	cancel context.CancelFunc
	done   chan struct{}
}

// Start begins looking and returns at once.
func (b *backupWatch) Start(ctx context.Context) error {
	ctx, b.cancel = context.WithCancel(context.WithoutCancel(ctx))
	b.done = make(chan struct{})
	go func() {
		defer close(b.done)
		every := b.interval
		if every == 0 {
			every = backupWatchInterval
		}
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			if err := b.Check(ctx); err != nil && ctx.Err() == nil {
				b.log.Warn("backups: the time of the last backup could not be read; it is read again", "kind", fault.KindOf(err).String(),
					"reason", fault.Message(err))
			}
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
	return nil
}

// Stop ends the looks and waits for the one running.
func (b *backupWatch) Stop(ctx context.Context) error {
	if b.cancel == nil {
		return nil
	}
	b.cancel()
	select {
	case <-b.done:
	case <-ctx.Done():
	}
	return nil
}

// Check reads the record of the server's own backups, then the audit log,
// once. With a backup known it reads only after
// it; without, through the windows of backupLookbacks until one holds one,
// and after a look that found none only since that look.
func (b *backupWatch) Check(ctx context.Context) error {
	cctx, cancel := context.WithTimeout(ctx, operationsOpTimeout)
	defer cancel()
	now := b.now()
	runs, _, err := b.master.ListBackupRuns(cctx, master.BackupRunFilter{State: master.BackupWhole}, master.Page{Limit: 1})
	if err != nil {
		return err
	}
	b.mu.Lock()
	if len(runs) > 0 {
		b.run = runs[0].Started
	}
	known, missed := b.last, b.missedAt
	b.mu.Unlock()
	windows := backupLookbacks
	switch {
	case !known.IsZero() || !missed.IsZero():
		// Only since the later of the last backup and the last look that
		// found none: a window that began at an old backup would grow
		// without a cap once the backups stop.
		from := known
		if missed.After(from) {
			from = missed
		}
		// The entry of a backup carries the time its request began, and the
		// backup may run for as long as backup.max-duration allows (7 days
		// at most): a window that began at the last look could miss a
		// backup that ended after it.
		lookback := backupLongest
		if b.longest != nil {
			if d, err := b.longest(cctx); err == nil && d > 0 {
				lookback = d
			}
		}
		windows = []time.Duration{now.Sub(from) + lookback + time.Minute}
	}
	for _, back := range windows {
		at, ok, err := b.endedWhole(cctx, now.Add(-back))
		if err != nil {
			return err
		}
		if ok {
			b.mu.Lock()
			if at.After(b.last) {
				b.last = at
			}
			b.missedAt = now // everything up to now is read
			b.mu.Unlock()
			return nil
		}
	}
	b.mu.Lock()
	b.missedAt = now
	b.mu.Unlock()
	return nil
}

// endedWhole returns the time of the newest backup that ended whole at or
// after since.
func (b *backupWatch) endedWhole(ctx context.Context, since time.Time) (time.Time, bool, error) {
	entries, _, err := b.master.ListAudit(ctx, master.AuditFilter{
		Method: nopacsv1connect.BackupServiceCreateBackupProcedure, Outcome: master.OutcomeDone, Since: since,
	}, master.Page{Limit: backupLookEntries})
	if err != nil {
		return time.Time{}, false, err
	}
	for _, e := range entries {
		if e.Details["stream"] == "ended" && e.Details["ended"] == "complete" {
			return e.Time, true, nil
		}
	}
	return time.Time{}, false, nil
}

// gauges returns the time the last whole backup ended, in seconds since 1970,
// or the metric described with no sample while none is known.
func (b *backupWatch) gauges() []obs.Gauge {
	const help = "When the last backup that ended whole started, made through the API or into the backup directory or bucket, scheduled or asked for, in seconds since 1970; absent when the server made none and the master's audit log holds none in the last 40 days. Alert on time() less this."
	b.mu.Lock()
	last := b.last
	if b.run.After(last) {
		last = b.run
	}
	b.mu.Unlock()
	if last.IsZero() {
		return []obs.Gauge{{Name: metricLastBackup, Help: help, Empty: true}}
	}
	return []obs.Gauge{{Name: metricLastBackup, Help: help, Value: float64(last.Unix())}}
}
