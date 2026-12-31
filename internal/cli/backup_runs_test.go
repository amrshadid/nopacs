// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/fault"
)

// TestBackupRunsCommand guards "backup runs": an empty record is said in
// words with the way to make a backup; the runs are listed with who asked,
// the reason of a failed one and the removal of an old one's file; --state is
// sent to the server and an unknown one refused before any request.
func TestBackupRunsCommand(t *testing.T) {
	r := newRig(t)
	if res := r.run("backup", "runs"); res.code != 0 || !strings.Contains(res.stdout, `"nopacs backup run" makes one now`) {
		t.Fatalf("no runs: %+v", res)
	}
	at := timestamppb.New(fixedNow)
	r.fake.AddBackupRun(&v1.BackupRun{Id: "backup-1", State: v1.BackupRunState_BACKUP_RUN_STATE_WHOLE, SlotTime: at, StartTime: at,
		EndTime: at, File: "one.backup", SizeBytes: 2048, RemovedTime: at})
	r.fake.AddBackupRun(&v1.BackupRun{Id: "backup-2", State: v1.BackupRunState_BACKUP_RUN_STATE_FAILED, StartTime: at,
		EndTime: at, File: "two.backup", Reason: "the disk is full"})
	res := r.run("backup", "runs")
	lines := strings.Split(strings.TrimRight(res.stdout, "\n"), "\n")
	if res.code != 0 || len(lines) != 3 {
		t.Fatalf("backup runs: %+v", res)
	}
	for i, want := range [][]string{{"STARTED", "STATE", "BY", "SIZE", "FILE", "NOTE"},
		{"failed", "request", "two.backup", "the disk is full"}, {"whole", "schedule", "2.0 KiB", "one.backup", "file removed"}} {
		for _, w := range want {
			if !strings.Contains(lines[i], w) {
				t.Errorf("line %d lacks %q: %q", i, w, lines[i])
			}
		}
	}
	res = r.run("backup", "runs", "--state", "failed")
	if res.code != 0 || strings.Contains(res.stdout, "one.backup") {
		t.Errorf("--state failed: %+v", res)
	}
	if got, _ := r.fake.LastRequest(nopacsv1connect.BackupServiceListBackupRunsProcedure).(*v1.ListBackupRunsRequest); got.GetState() != v1.BackupRunState_BACKUP_RUN_STATE_FAILED {
		t.Errorf("sent %v", got)
	}
	before := r.fake.Requests()
	if res := r.run("backup", "runs", "--state", "done"); res.code != 2 || r.fake.Requests() != before {
		t.Errorf("--state done: %+v", res)
	}
}

// TestBackupRunCommand guards "backup run": without --wait it says the run
// is begun; with --wait it follows the run to its end and exits 1, with the
// reason, unless the run is whole; a server that refuses is said.
func TestBackupRunCommand(t *testing.T) {
	r := newRig(t)
	res := r.run("backup", "run")
	if res.code != 0 || !strings.Contains(res.stdout, "running") || !strings.Contains(res.stdout, "the server goes on with it") {
		t.Fatalf("backup run: %+v", res)
	}
	r.fake.SetBackupOutcome(&v1.BackupRun{State: v1.BackupRunState_BACKUP_RUN_STATE_WHOLE, EndTime: timestamppb.New(fixedNow), SizeBytes: 4096})
	res = r.run("backup", "run", "--wait")
	if res.code != 0 || !strings.Contains(res.stdout, "whole") || !strings.Contains(res.stdout, "4.0 KiB") {
		t.Errorf("--wait on a whole run: %+v", res)
	}
	r.fake.SetBackupOutcome(&v1.BackupRun{State: v1.BackupRunState_BACKUP_RUN_STATE_FAILED, Reason: "the disk is full"})
	res = r.run("backup", "run", "--wait")
	if res.code != 1 || !strings.Contains(res.stderr, "the backup failed: the disk is full") {
		t.Errorf("--wait on a failed run: %+v, want exit 1 and the reason", res)
	}
	r.fake.RefuseBackupRun(fault.New(fault.Precondition, "no backup directory is set"))
	if res := r.run("backup", "run"); res.code == 0 || !strings.Contains(res.stderr, "no backup directory is set") {
		t.Errorf("a refused run: %+v", res)
	}
}
