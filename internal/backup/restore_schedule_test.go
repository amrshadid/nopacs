// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/driver"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// TestRestoreTurnsScheduledBackupsOff guards the installation a copy was made
// from: a restore, and a reconcile of a site's own copy, turn the scheduled
// backups off, with an audit entry, and say so in the report, as the dry run
// does; and the backup on record as running, which the server's first look
// would settle in the directory both name, is recorded interrupted. The
// directory and the record of the whole backups come back as they were. One
// that finds them off already, as a second reconcile does, says so too.
func TestRestoreTurnsScheduledBackupsOff(t *testing.T) {
	onBoth(t, func(t *testing.T, pg bool) {
		r := newRig(t, pg)
		ctx := r.ctx
		const dir = "/srv/backups"
		for name, value := range map[string]string{settings.BackupDirectory: dir, settings.BackupInterval: "7d"} {
			if err := r.m.SetSetting(ctx, name, value, r.masterAudit(), master.LocalOperator()); err != nil {
				t.Fatal(err)
			}
		}
		slot := time.Date(2026, 5, 10, 2, 0, 0, 0, time.UTC)
		begin := func(id string, slot time.Time) {
			t.Helper()
			run := master.BackupRun{ID: id, Slot: slot, Started: slot, Directory: dir, File: id}
			if err := r.m.BeginBackupRun(ctx, run, r.masterAudit(), master.Server()); err != nil {
				t.Fatal(err)
			}
		}
		begin("whole", slot)
		if err := r.m.EndBackupRun(ctx, "whole", master.BackupRunEnd{State: master.BackupWhole, Time: slot, Size: 1, SHA256: make([]byte, 32)}, r.masterAudit()); err != nil {
			t.Fatal(err)
		}
		begin("running", slot.AddDate(0, 0, 7))
		path, _ := r.backup()

		check := func(what string, rep Report, err error) {
			t.Helper()
			if err != nil {
				t.Fatalf("%s: %v", what, err)
			}
			var out strings.Builder
			if err := rep.Print(&out); err != nil || rep.ScheduleOff != "7d" || !strings.Contains(out.String(), "Scheduled backups: turned OFF; one was made every 7d") {
				t.Errorf("%s: %v, the report says %q off:\n%s", what, err, rep.ScheduleOff, out.String())
			}
			for name, want := range map[string]string{settings.BackupInterval: "0", settings.BackupDirectory: dir} {
				if got, err := r.m.Setting(ctx, name); err != nil || got != want {
					t.Errorf("%s: %s is %q, %v; want %q", what, name, got, err, want)
				}
			}
			for id, want := range map[string]master.BackupRunState{"whole": master.BackupWhole, "running": master.BackupInterrupted} {
				if run, err := r.m.BackupRun(ctx, id); err != nil || run.State != want || !run.Removed.IsZero() {
					t.Errorf("%s: the run %s is %+v, %v; want it %s", what, id, run, err, want)
				}
			}
			log, _, err := r.m.ListAudit(ctx, master.AuditFilter{}, master.Page{Limit: 1000})
			if err != nil {
				t.Fatal(err)
			}
			said := map[string]bool{}
			for _, e := range log {
				if strings.HasPrefix(e.Method, restoreMethod) {
					said[e.Object] = true
				}
			}
			if !said[settings.BackupInterval] || !said["running"] {
				t.Errorf("%s: the audit log says %v, want an entry for the setting and one for the run", what, said)
			}
		}

		again := func(what string, rep Report, err error) {
			t.Helper()
			var out strings.Builder
			if err != nil || rep.Print(&out) != nil || rep.ScheduleOff != "0" || !strings.Contains(out.String(), "Scheduled backups: OFF") {
				t.Errorf("%s: %v, the report says %q off:\n%s", what, err, rep.ScheduleOff, out.String())
			}
		}

		cp := r.takeCopy()
		r.putBack(cp)
		rep, err := ReconcileOnly(ctx, r.reconcileConfig())
		r.openMaster()
		r.openTenant()
		check("a reconcile", rep, err)
		_ = r.st.Close()
		_ = r.m.Close()
		rep, err = ReconcileOnly(ctx, r.reconcileConfig())
		r.openMaster()
		r.openTenant()
		again("a second reconcile", rep, err)
		_ = r.st.Close()
		_ = r.m.Close()

		target := filepath.Join(filepath.Dir(r.dataDir), "restored")
		cfg := RestoreConfig{File: path, Keys: r.keys, KeyFile: r.keyPath, DataDir: target, TakeOver: true,
			MasterAddress: driver.SQLiteScheme + filepath.Join(target, "master.db"), seams: restoreSeams{checkNow: r.clock.Now}}
		if pg {
			r.emptyPostgres()
			cfg.MasterAddress = r.masterAddr
			cfg.Scratch, _ = testkit.PostgresScratch(t)
		}
		plan, err := DryRun(ctx, cfg)
		var said strings.Builder
		if err != nil || plan.Print(&said) != nil || !strings.Contains(said.String(), "would turn them off; one is made every 7d") {
			t.Errorf("the dry run: %v\n%s", err, said.String())
		}
		rep, err = Restore(ctx, cfg)
		if !pg {
			r.dataDir, r.masterAddr = target, cfg.MasterAddress
		}
		r.openMaster()
		check("a restore", rep, err)
	})
}
