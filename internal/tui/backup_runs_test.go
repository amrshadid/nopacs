// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// openBackupRuns opens the list of the server's backups from the bar.
func openBackupRuns(r *rig) {
	r.key("/")
	r.typeText("backup runs")
	r.key("enter")
}

// TestBackupRunsAreListedAndOneIsAskedFor guards the screen of the server's
// backups: a failed one is listed with its reason, and a backup is asked of
// the server only once the form that explains it is sent.
func TestBackupRunsAreListedAndOneIsAskedFor(t *testing.T) {
	r := newRig(t, 120, 40, func(f *fakeserver.Server) {
		f.AddBackupRun(&v1.BackupRun{Id: "backup-1", State: v1.BackupRunState_BACKUP_RUN_STATE_FAILED,
			SlotTime: timestamppb.Now(), StartTime: timestamppb.Now(), Reason: "the disk is full", File: "one.backup", Directory: "/var/backups"})
	})
	openBackupRuns(r)
	r.expect("Backups in the server's directory", "failed", "schedule", "the disk is full", "one.backup", "$ nopacs backup runs")
	r.chooseAction("n")
	r.expect("Back up into the server's directory", "Keep the installation key", "$ nopacs backup run")
	if got := r.calls("RunBackup"); got != 0 {
		t.Fatalf("RunBackup was called %d times before the form was sent", got)
	}
	r.submit()
	if got := r.calls("RunBackup"); got != 1 {
		t.Fatalf("RunBackup was called %d times, want once:\n%s", got, r.screen())
	}
	r.expect("begun", "running", "request")
}

// TestBackupRunRefusalStaysOnTheForm guards a server that cannot begin a
// backup: its reason is shown where the person asked.
func TestBackupRunRefusalStaysOnTheForm(t *testing.T) {
	r := newRig(t, 120, 40, func(f *fakeserver.Server) {
		f.RefuseBackupRun(fault.New(fault.Precondition, "no backup directory is set"))
	})
	openBackupRuns(r)
	r.chooseAction("n")
	r.submit()
	if _, ok := r.m.top().(formScreen); !ok || !strings.Contains(r.screen(), "no backup directory is set") {
		t.Errorf("the refusal is not on the form:\n%s", r.screen())
	}
}
