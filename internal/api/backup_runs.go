// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// BackupStarter begins the backups RunBackup asks for: the part of the server
// that also makes the scheduled ones, so there is one way a backup is written
// into the backup directory or bucket.
type BackupStarter interface {
	// StartBackup begins a backup into the installation's backup directory or
	// bucket and returns its run, running, without waiting for its end, which does not
	// hang on ctx. The run's record is written for by, checked in the same
	// transaction, with the audit entry opened returns for the run's id and
	// details.
	StartBackup(ctx context.Context, by master.Actor, opened func(run string, details map[string]string) master.AuditEntry) (master.BackupRun, error)
}

// ListBackupRuns answers the runs on the master's record, the one begun last
// first (backup.proto).
func (s backupService) ListBackupRuns(ctx context.Context, req *v1.ListBackupRunsRequest) (*v1.ListBackupRunsResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.BackupServiceListBackupRunsProcedure)
	if err != nil {
		return nil, err
	}
	var filter master.BackupRunFilter
	if state := req.GetState(); state != v1.BackupRunState_BACKUP_RUN_STATE_UNSPECIFIED {
		if filter.State = backupRunStates[state]; filter.State == "" {
			return nil, c.fail(d, invalid("state", "is running, whole, failed or interrupted, or unspecified for every state"))
		}
	}
	page, err := pageOf(req.GetPageSize(), req.GetPageToken())
	if err != nil {
		return nil, c.fail(d, err)
	}
	runs, next, err := c.master.ListBackupRuns(ctx, filter, page)
	if err != nil {
		return nil, c.fail(d, listError(err, page.Cursor))
	}
	c.done(d, nil)
	out := &v1.ListBackupRunsResponse{Runs: make([]*v1.BackupRun, 0, len(runs)), NextPageToken: next}
	for _, r := range runs {
		out.Runs = append(out.Runs, backupRunMessage(r))
	}
	return out, nil
}

// RunBackup begins a backup into the backup directory or bucket now and answers
// its run (backup.proto). The entry of the request is written with the run's record,
// so there is no run without it.
func (s backupService) RunBackup(ctx context.Context, _ *v1.RunBackupRequest) (*v1.RunBackupResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.BackupServiceRunBackupProcedure)
	if err != nil {
		return nil, err
	}
	if c.backupRuns == nil {
		return nil, c.fail(d, fault.New(fault.Unavailable, "this server makes no backups by itself"))
	}
	run, err := c.backupRuns.StartBackup(ctx, d.Actor(master.Installation, master.RoleAdmin), func(id string, details map[string]string) master.AuditEntry {
		return changeEntry(d, access.Facts{Object: id, Details: details})
	})
	if err != nil {
		return nil, c.fail(d, err)
	}
	return &v1.RunBackupResponse{Run: backupRunMessage(run)}, nil
}

// backupRunStates maps the contract's states to the record's.
var backupRunStates = map[v1.BackupRunState]master.BackupRunState{
	v1.BackupRunState_BACKUP_RUN_STATE_RUNNING:     master.BackupRunning,
	v1.BackupRunState_BACKUP_RUN_STATE_WHOLE:       master.BackupWhole,
	v1.BackupRunState_BACKUP_RUN_STATE_FAILED:      master.BackupFailed,
	v1.BackupRunState_BACKUP_RUN_STATE_INTERRUPTED: master.BackupInterrupted,
}

// backupRunState is the contract's value of a record's state.
func backupRunState(s master.BackupRunState) v1.BackupRunState {
	return v1.BackupRunState(word("BACKUP_RUN_STATE_", string(s), v1.BackupRunState_value))
}

// backupRunMessage is r as the contract answers it.
func backupRunMessage(r master.BackupRun) *v1.BackupRun {
	target := v1.BackupTargetType_BACKUP_TARGET_TYPE_DIRECTORY
	if r.InBucket() {
		target = v1.BackupTargetType_BACKUP_TARGET_TYPE_BUCKET
	}
	return &v1.BackupRun{Id: r.ID, State: backupRunState(r.State), SlotTime: timestamp(r.Slot), StartTime: timestamp(r.Started),
		EndTime: timestamp(r.Ended), Directory: r.Directory, File: r.File, SizeBytes: r.Size, Sha256: r.SHA256, Reason: r.Reason,
		RemovedTime: timestamp(r.Removed), Missing: r.Missing, TargetType: target}
}
