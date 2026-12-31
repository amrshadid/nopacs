// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"context"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	connect "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/encoding/protojson"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// startsBackups stands for the part of the server that makes backups: it
// records a run as that part does, and writes no file.
type startsBackups struct {
	m     master.Store
	begun atomic.Int32
}

// StartBackup records a running run by by, with the entry opened returns.
func (s *startsBackups) StartBackup(ctx context.Context, by master.Actor, opened func(string, map[string]string) master.AuditEntry) (master.BackupRun, error) {
	n := strconv.Itoa(int(s.begun.Add(1)))
	run := master.BackupRun{ID: "backup-now-" + n, State: master.BackupRunning, Started: time.Now(),
		Directory: "/srv/backups-of-this-server", File: "nopacs-" + n + ".backup"}
	return run, s.m.BeginBackupRun(ctx, run, opened(run.ID, map[string]string{"file": run.File}), by)
}

func runBackup(c clients) outcome {
	ctx, info := connect.NewClientContext(context.Background())
	res, err := c.backups.RunBackup(ctx, &v1.RunBackupRequest{})
	return outcome{res: res, err: err, requestID: info.ResponseHeader().Get(api.RequestIDHeader)}
}

func listBackupRuns(c clients, req *v1.ListBackupRunsRequest) (*v1.ListBackupRunsResponse, error) {
	return c.backups.ListBackupRuns(context.Background(), req)
}

// testRunBackup guards who may ask for a backup into the server's directory:
// an admin of the installation alone, a lesser key beginning nothing; a
// server that makes none says so; the run is recorded with the request's
// entry.
func testRunBackup(t *testing.T) {
	f := newFixture(t)
	if res := runBackup(f.as(f.instAdmin)); res.code() != connect.CodeUnavailable {
		t.Fatalf("with nothing that makes backups: %v", res.err)
	}
	starter := &startsBackups{m: f.master}
	api.SetBackupStarter(f.handlers, starter)
	for name, who := range map[string]struct {
		as   caller
		code connect.Code
	}{
		"no key":                   {nobody, connect.CodeUnauthenticated},
		"just below the role":      {f.instOperator, connect.CodePermissionDenied},
		"admin of the tenant only": {f.lab1Admin, connect.CodePermissionDenied},
	} {
		if res := runBackup(f.as(who.as)); res.code() != who.code {
			t.Errorf("%s: %v, want %v", name, res.err, who.code)
		}
	}
	if n := starter.begun.Load(); n != 0 {
		t.Fatalf("%d backups begun by refused callers", n)
	}

	res := runBackup(f.as(f.instAdmin))
	if res.err != nil {
		t.Fatalf("a backup: %v", res.err)
	}
	run := res.res.(*v1.RunBackupResponse).GetRun()
	if run.GetId() != "backup-now-1" || run.GetState() != v1.BackupRunState_BACKUP_RUN_STATE_RUNNING || run.GetSlotTime() != nil ||
		run.GetEndTime() != nil || run.GetFile() != "nopacs-1.backup" {
		t.Fatalf("the run answered: %v", run)
	}
	entries := entriesOf(f.masterLog(), res.requestID)
	if len(entries) != 1 {
		t.Fatalf("the request's entries: %+v", entries)
	}
	if e := entries[0]; e.Object != "backup-now-1" || e.KeyID != f.instAdminID || e.Outcome != master.OutcomeDone || e.Details["file"] != "nopacs-1.backup" {
		t.Errorf("the entry: %+v", e)
	}
}

// testListBackupRuns guards the list of the server's backups: an admin of the
// installation alone reads it; it is newest first, filtered by state and
// paged, a page token refused with another filter; a run that ends is told by
// an event that names neither its directory nor its file.
func testListBackupRuns(t *testing.T) {
	f := newFixture(t)
	for name, who := range map[string]struct {
		as   caller
		code connect.Code
	}{
		"no key":              {nobody, connect.CodeUnauthenticated},
		"just below the role": {f.instOperator, connect.CodePermissionDenied},
	} {
		if _, err := listBackupRuns(f.as(who.as), &v1.ListBackupRunsRequest{}); connect.CodeOf(err) != who.code {
			t.Errorf("%s: %v, want %v", name, err, who.code)
		}
	}
	starter := &startsBackups{m: f.master}
	api.SetBackupStarter(f.handlers, starter)
	begin, err := f.master.(tenant.InstallationFeed).ReadEvents(context.Background(), "", nil, 1000)
	if err != nil {
		t.Fatal(err)
	}
	start := begin.Cursor
	if res := runBackup(f.as(f.instAdmin)); res.err != nil {
		t.Fatal(res.err)
	}
	// The reason a run failed holds no path; the record keeps it as given.
	end := master.BackupRunEnd{State: master.BackupFailed, Time: time.Now(), Reason: "the disk is full"}
	entry := master.AuditEntry{ID: "end-1", Time: end.Time, Method: "backup.schedule", Object: "backup-now-1", Outcome: master.OutcomeFailed}
	if err := f.master.EndBackupRun(context.Background(), "backup-now-1", end, entry); err != nil {
		t.Fatal(fault.Message(err))
	}
	if res := runBackup(f.as(f.instAdmin)); res.err != nil {
		t.Fatal(res.err)
	}
	c := f.as(f.instAdmin)
	page, err := listBackupRuns(c, &v1.ListBackupRunsRequest{PageSize: 1})
	if err != nil || len(page.GetRuns()) != 1 || page.GetRuns()[0].GetId() != "backup-now-2" || page.GetNextPageToken() == "" {
		t.Fatalf("the first page: %v, %v", page, err)
	}
	next, err := listBackupRuns(c, &v1.ListBackupRunsRequest{PageSize: 1, PageToken: page.GetNextPageToken()})
	if err != nil || len(next.GetRuns()) != 1 || next.GetRuns()[0].GetId() != "backup-now-1" ||
		next.GetRuns()[0].GetReason() != "the disk is full" || next.GetRuns()[0].GetEndTime() == nil {
		t.Fatalf("the second page: %v, %v", next, err)
	}
	if _, err := listBackupRuns(c, &v1.ListBackupRunsRequest{State: v1.BackupRunState_BACKUP_RUN_STATE_FAILED, PageToken: page.GetNextPageToken()}); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("a token made with another filter: %v", err)
	}
	failed, err := listBackupRuns(c, &v1.ListBackupRunsRequest{State: v1.BackupRunState_BACKUP_RUN_STATE_FAILED})
	if err != nil || len(failed.GetRuns()) != 1 || failed.GetRuns()[0].GetId() != "backup-now-1" {
		t.Errorf("only the failed: %v, %v", failed, err)
	}

	// The feed from its first event, read as a platform reads it.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	st, err := f.asOwnDeadline(f.instAdmin).monitor.Watch(ctx, &v1.WatchRequest{Scope: installation(), InstallationFeed: true,
		Cursor: start, Types: []v1.EventType{v1.EventType_EVENT_TYPE_BACKUP_ENDED}})
	if err != nil {
		t.Fatal(err)
	}
	ev := nextEvent(t, st)
	b := ev.GetBackupEnded()
	if b.GetRun() != "backup-now-1" || b.GetState() != v1.BackupRunState_BACKUP_RUN_STATE_FAILED || b.GetReason() != "the disk is full" {
		t.Errorf("the event: %v", ev)
	}
	body, err := protojson.Marshal(ev)
	if err != nil || strings.Contains(string(body), "backups-of-this-server") || strings.Contains(string(body), ".backup") {
		t.Errorf("the event names the directory or the file: %s %v", body, err)
	}
}
