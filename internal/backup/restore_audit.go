// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/randid"
)

// What a restore, and a reconcile of a site's own copy, write in the
// master's log.

// restoreMethod is the method of the audit entries a restore writes.
const restoreMethod = "nopacs backup restore"

// The local users of the audit entries a restore and a reconcile of a
// site's own copy write, and the start of their rebuild jobs' ids.
const (
	restoreUser   = "restore"
	reconcileUser = "reconcile"
)

// suspendKeys suspends every key the master holds, with an audit entry of
// method by user (a restore's, or a reconcile's of a site's own copy).
func suspendKeys(ctx context.Context, m master.Store, method, user string, now time.Time) (int64, error) {
	ks, ok := m.(master.KeySuspension)
	if !ok {
		return 0, fault.New(fault.Internal, "backup: this database type cannot suspend keys")
	}
	return ks.SuspendKeys(ctx, now, master.AuditEntry{ID: randid.ID(), Time: now, LocalUser: user, Method: method,
		Object: "keys", Outcome: master.OutcomeDone,
		Reason: "every key a restore brings back is suspended, since a key revoked after its recovery point would work again; the local operator reinstates each key to be used again"})
}

// scheduleWasOff is the backup.interval of an installation that schedules no
// backup.
const scheduleWasOff = "0"

// stopSchedule turns the installation's scheduled backups off in the
// restored master, with an audit entry of method by user, and returns the
// backup.interval it held: scheduleWasOff when it was off already though a
// directory is named or a bucket set, as after an earlier restore, and ""
// when there is no place for backups. A copy restored beside the installation
// it was made from has its id, its settings and its record of the backups: in
// the one directory or bucket it would remove the other's
// backups as its own old ones, and the one being written as a crash's. A
// person schedules them again once the copy is the only one, or writes
// elsewhere.
//
// The backup on record as running at the recovery point, most often the very
// one restored, is recorded interrupted for the same reason: the server's
// first look would otherwise settle it from what is in that place. Its
// file, if there is one, is left there.
func stopSchedule(ctx context.Context, m master.Store, method, user string, now time.Time) (string, error) {
	entry := func(object, reason string) master.AuditEntry {
		return master.AuditEntry{ID: randid.ID(), Time: now, LocalUser: user, Method: method, Object: object, Outcome: master.OutcomeDone, Reason: reason}
	}
	running, _, err := m.ListBackupRuns(ctx, master.BackupRunFilter{State: master.BackupRunning}, master.Page{Limit: 1})
	if err != nil {
		return "", err
	}
	for _, r := range running {
		reason := "the backup was being made at the recovery point the installation was restored to; what became of it is not on record here"
		if err := m.EndBackupRun(ctx, r.ID, master.BackupRunEnd{State: master.BackupInterrupted, Time: now, Reason: reason}, entry(r.ID, reason)); err != nil {
			return "", prefixed(err, "backup: the scheduled backup the master holds as running cannot be ended: ")
		}
	}
	was, err := settingOrEmpty(ctx, m, settings.BackupInterval)
	if err != nil {
		return "", err
	}
	if was == "" || was == scheduleWasOff {
		dir, err := settingOrEmpty(ctx, m, settings.BackupDirectory)
		if err != nil {
			return "", err
		}
		if dir == "" {
			if _, err := m.BackupBucket(ctx); fault.KindOf(err) == fault.NotFound {
				return "", nil
			} else if err != nil {
				return "", err
			}
		}
		return scheduleWasOff, nil
	}
	if err := m.SetSetting(ctx, settings.BackupInterval, scheduleWasOff, entry(settings.BackupInterval,
		"a restore turns scheduled backups off: beside the installation it was made from, a copy would remove that one's backups"), master.LocalOperator()); err != nil {
		return "", prefixed(err, "backup: the scheduled backups cannot be turned off: ")
	}
	return was, nil
}

// appendRestoreAudit writes the restore's own entry, with what it lost, the
// tenants it left fenced, the storages it read at copies given and what the
// check of the objects found, in the master's log. An entry holds at most
// master.MaxAuditDetails details of at most master.MaxAuditDetailValueLength
// bytes each, so the tenants share one detail per subject rather than
// taking a detail each, which an installation of a few tenants would pass:
// each value is cut to its bound, and the report holds every tenant whole.
func appendRestoreAudit(ctx context.Context, m master.Store, rep Report, now time.Time) error {
	e := master.AuditEntry{ID: randid.ID(), Time: now, LocalUser: restoreUser, Method: restoreMethod, Object: rep.Installation,
		Outcome: master.OutcomeDone, Reason: "the installation restored from a backup made at " + rep.BackupTime.Format(time.RFC3339)}
	pairs := []string{"backup_time", rep.BackupTime.Format(time.RFC3339Nano), "keys_suspended", strconv.FormatInt(rep.KeysSuspended, 10)}
	if rep.ReconcileOnly {
		e.LocalUser, e.Method = reconcileUser, reconcileMethod
		e.Reason = "the installation's databases, restored by the site's own point-in-time recovery, reconciled with its storages"
		pairs = []string{"keys_suspended", strconv.FormatInt(rep.KeysSuspended, 10)}
	}
	if rep.ScheduleOff != "" && rep.ScheduleOff != scheduleWasOff {
		pairs = append(pairs, "backup_interval_was", rep.ScheduleOff)
	}
	var fenced, lost, links, objects, skipped []string
	for _, t := range rep.Tenants {
		if t.StudyLinksEnded > 0 || t.PackageLinksEnded > 0 {
			links = append(links, t.Tenant+": "+strconv.FormatInt(t.StudyLinksEnded, 10)+" study links, "+
				strconv.FormatInt(t.PackageLinksEnded, 10)+" package links")
		}
		if t.Fenced != "" {
			fenced = append(fenced, t.Tenant)
		}
		var files, receptions int64
		for _, r := range t.Loss.Receptions {
			files += r.Files
			receptions += r.Receptions
		}
		if receptions > 0 || files > 0 || t.Loss.QuarantineFiles > 0 {
			lost = append(lost, t.Tenant+": "+strconv.FormatInt(receptions, 10)+" receptions, "+strconv.FormatInt(files, 10)+" files, "+
				strconv.FormatInt(t.Loss.QuarantineFiles, 10)+" quarantined files")
		}
		o := t.Objects
		switch {
		case o.Skipped || o.NotMade != "":
			skipped = append(skipped, t.Tenant)
		case t.Fenced == "":
			objects = append(objects, t.Tenant+": "+strconv.FormatInt(o.Checked, 10)+" checked, "+strconv.FormatInt(o.Missing, 10)+" missing, "+
				strconv.FormatInt(o.WrongSize, 10)+" of another size, "+strconv.FormatInt(o.Unanswered, 10)+" not answered, "+
				strconv.FormatInt(o.NotChecked, 10)+" not reached")
		}
	}
	var moved []string
	for _, x := range rep.Relocated {
		moved = append(moved, x.What+" "+x.Name+" at "+x.To)
	}
	for _, d := range []struct {
		key  string
		vals []string
	}{{"not_reconciled_fenced", fenced}, {"lost", lost}, {"links_revoked", links}, {"relocated", moved}, {"objects", objects}, {"objects_not_checked", skipped}} {
		if len(d.vals) > 0 {
			pairs = append(pairs, d.key, fitText(strings.Join(d.vals, "; "), master.MaxAuditDetailValueLength))
		}
	}
	return m.AppendAudit(ctx, e.WithDetails(pairs...))
}
