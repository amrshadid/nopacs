// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/randid"
)

// scheduleWasOff is the backup.interval of an installation that schedules no
// backup.
const scheduleWasOff = "0"

// BackupsStopped is what a restore, or a reconcile of a site's own copy, took
// from the installation's own backups: the schedule, and the place they went
// to. It holds nothing of a bucket's credentials.
type BackupsStopped struct {
	// Interval is the backup.interval there was; "0" when it was off already,
	// as after an earlier restore; "" when no backup was ever set up here.
	Interval string
	// Directory is the backup.directory there was, "" for none.
	Directory string
	// Endpoint, Region, Bucket, Prefix and PathStyle are the backup bucket
	// there was; Bucket is "" for none.
	Endpoint, Region, Bucket, Prefix string
	PathStyle                        bool
}

// place says where the backups went, "" when nowhere was set. What it holds
// is cleaned for a terminal.
func (s BackupsStopped) place() string {
	c := output.Clean
	var places []string
	if s.Directory != "" {
		places = append(places, "the directory "+c(s.Directory))
	}
	if s.Bucket != "" {
		b := "the bucket " + c(s.Bucket) + " at " + c(s.Endpoint) + " (region " + c(s.Region) + ")"
		if s.Prefix != "" {
			b += ", prefix " + c(s.Prefix)
		}
		places = append(places, b)
	}
	return strings.Join(places, " and ")
}

// report is what a run's report says of it, "" when no backup was ever set up.
func (s BackupsStopped) report() string {
	if s.Interval == "" {
		return ""
	}
	var b strings.Builder
	if s.Interval == scheduleWasOff {
		b.WriteString("\nScheduled backups: OFF; backup.interval was 0 already.\n")
	} else {
		fmt.Fprintf(&b, "\nScheduled backups: turned OFF; one was made every %s.\n", output.Clean(s.Interval))
	}
	at := s.place()
	if at == "" {
		b.WriteString("Backup target: NONE is set, as an earlier restore or reconcile leaves it.\n")
		return b.String()
	}
	fmt.Fprintf(&b, "Backup target: REMOVED from the configuration; it was %s.\n"+
		"This installation has the id and the record of backups of the one it was restored from: writing into the same\n"+
		"place, it would remove that one's backups. Nothing there was touched.\n", at)
	return b.String()
}

// Commands are the lines that set the installation's own backups up again,
// "" when none ever were. A bucket's credentials are the person's to fill in,
// and so is an interval the run found off already: only the audit log of the
// run that turned it off, or the person, knows it.
func (s BackupsStopped) Commands() string {
	if s.Interval == "" {
		return ""
	}
	q := func(v string) string { return output.ShellQuote(output.Clean(v)) }
	var b strings.Builder
	switch {
	case s.Bucket != "":
		b.WriteString("  nopacs backup bucket set --endpoint " + q(s.Endpoint) + " --region " + q(s.Region) + " --bucket " + q(s.Bucket))
		if s.Prefix != "" {
			b.WriteString(" --prefix " + q(s.Prefix))
		}
		if s.PathStyle {
			b.WriteString(" --path-style")
		}
		b.WriteString(" --access-key-id ID --credential-file FILE\n")
	case s.Directory != "":
		b.WriteString("  nopacs setting set backup.directory " + q(s.Directory) + "\n")
	default:
		b.WriteString("  nopacs setting set backup.directory DIR    (or nopacs backup bucket set, for a bucket)\n")
	}
	every := s.Interval
	if every == scheduleWasOff {
		every = "1d"
	}
	b.WriteString("  nopacs setting set backup.interval " + q(every) + "\n")
	return b.String()
}

// stopBackups leaves the restored master with no backups of its own: the
// schedule off and no directory or bucket set, each with an audit entry of
// method by user. It returns what there was, on an error as far as it came. A
// copy restored beside the installation it was made from has its id, its
// settings and its record of the backups: in the one directory or bucket its
// first backup, scheduled or asked for by a person, would remove the other's
// backups as its own old ones, and the one being written as a crash's. A
// person names a place again once the copy is the only one, or names another.
//
// The schedule goes first and leaves backup.interval at 0 on record, so a run
// that stopped half way is repeated from any point, and one that finds all of
// it done still says so.
//
// The backup on record as running at the recovery point, most often the very
// one restored, is recorded interrupted for the same reason: the server's
// first look would otherwise settle it from what is in that place. Its
// file, if there is one, is left there.
func stopBackups(ctx context.Context, m master.Store, method, user string, now time.Time) (was BackupsStopped, err error) {
	entry := func(object, reason string) master.AuditEntry {
		return master.AuditEntry{ID: randid.ID(), Time: now, LocalUser: user, Method: method, Object: object, Outcome: master.OutcomeDone, Reason: reason}
	}
	running, _, err := m.ListBackupRuns(ctx, master.BackupRunFilter{State: master.BackupRunning}, master.Page{Limit: 1})
	if err != nil {
		return was, err
	}
	for _, r := range running {
		reason := "the backup was being made at the recovery point the installation was restored to; what became of it is not on record here"
		if err := m.EndBackupRun(ctx, r.ID, master.BackupRunEnd{State: master.BackupInterrupted, Time: now, Reason: reason}, entry(r.ID, reason)); err != nil {
			return was, prefixed(err, "backup: the scheduled backup the master holds as running cannot be ended: ")
		}
	}
	interval, err := settingOrEmpty(ctx, m, settings.BackupInterval)
	if err != nil {
		return was, err
	}
	dir, err := settingOrEmpty(ctx, m, settings.BackupDirectory)
	if err != nil {
		return was, err
	}
	bucket, err := m.BackupBucket(ctx)
	inBucket := err == nil
	if err != nil && fault.KindOf(err) != fault.NotFound {
		return was, err
	}
	if interval == "" && dir == "" && !inBucket {
		return was, nil
	}
	if interval != scheduleWasOff {
		if err := m.SetSetting(ctx, settings.BackupInterval, scheduleWasOff, entry(settings.BackupInterval,
			"a restore turns scheduled backups off: beside the installation it was made from, a copy would remove that one's backups"), master.LocalOperator()); err != nil {
			return was, prefixed(err, "backup: the scheduled backups cannot be turned off: ")
		}
	}
	was.Interval = interval
	if interval == "" {
		was.Interval = scheduleWasOff
	}
	const removed = "a restore leaves the installation no place for its own backups: beside the one it was made from, a copy would remove that one's backups"
	if inBucket {
		if err := m.DeleteBackupBucket(ctx, entry(master.BackupBucketName, removed), master.LocalOperator()); err != nil {
			return was, prefixed(err, "backup: the backup bucket cannot be removed from the configuration: ")
		}
		was.Endpoint, was.Region, was.Bucket, was.Prefix, was.PathStyle = bucket.Endpoint, bucket.Region, bucket.Bucket, bucket.Prefix, bucket.PathStyle
	}
	if dir != "" {
		if _, err := m.UnsetSetting(ctx, settings.BackupDirectory, entry(settings.BackupDirectory, removed), master.LocalOperator()); err != nil {
			return was, prefixed(err, "backup: the backup directory cannot be removed from the configuration: ")
		}
		was.Directory = dir
	}
	return was, nil
}
