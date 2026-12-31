// SPDX-License-Identifier: Apache-2.0

package fakeserver

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"time"

	connect "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
)

// backupScript is what the fake's CreateBackup streams: the bytes, then the
// summary unless it is to end without one.
type backupScript struct {
	data    []byte
	summary *v1.BackupSummary
	noEnd   bool
}

// SetBackup makes CreateBackup stream data in messages of at most 1 MiB and
// then a summary that describes it: its size and SHA-256 as data has them,
// unless sizeBytes or sha256 are given, which the summary states instead,
// as a summary that does not describe the bytes sent would. With withoutEnd
// the stream ends after the data, without its summary.
func (s *Server) SetBackup(data []byte, withoutEnd bool, sizeBytes int64, sha []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sum := sha256.Sum256(data)
	summary := &v1.BackupSummary{Format: "nopacs-backup", FormatVersion: 1, InstallationId: "inst-fake-1", SizeBytes: int64(len(data)),
		Sha256: sum[:], KeyVersion: 1, Sections: []*v1.BackupSection{{SchemaVersion: 1, Tables: 7, Rows: 10}}}
	if sizeBytes != 0 {
		summary.SizeBytes = sizeBytes
	}
	if sha != nil {
		summary.Sha256 = sha
	}
	s.backup = backupScript{data: data, summary: summary, noEnd: withoutEnd}
}

// backupRuns is the fake's list of backups and what RunBackup does.
type backupRuns struct {
	runs    []*v1.BackupRun // newest first
	outcome *v1.BackupRun
	refusal error
}

// AddBackupRun puts a backup on the list ListBackupRuns answers; the one
// added last is listed first, as the newest.
func (s *Server) AddBackupRun(r *v1.BackupRun) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.backupRuns.runs = slices.Insert(s.backupRuns.runs, 0, proto.CloneOf(r))
}

// SetBackupOutcome says how a backup that RunBackup begins ends: at the
// ListBackupRuns after it, the run has outcome's state, end, size, checksum
// and reason. With none it stays running.
func (s *Server) SetBackupOutcome(outcome *v1.BackupRun) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.backupRuns.outcome = proto.CloneOf(outcome)
}

// RefuseBackupRun makes RunBackup answer err, as a server with no backup
// directory, or one already writing a backup, does.
func (s *Server) RefuseBackupRun(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.backupRuns.refusal = err
}

// RunBackup begins a backup: a running run at the head of the list.
func (h backupHandler) RunBackup(_ context.Context, _ *v1.RunBackupRequest) (*v1.RunBackupResponse, error) {
	s := h.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.backupRuns.refusal != nil {
		return nil, s.backupRuns.refusal
	}
	id := fmt.Sprintf("backup-now-%d", len(s.backupRuns.runs)+1)
	run := &v1.BackupRun{Id: id, State: v1.BackupRunState_BACKUP_RUN_STATE_RUNNING, StartTime: timestamppb.New(time.Date(2026, 12, 31, 9, 0, 0, 0, time.UTC)),
		Directory: "/var/backups/nopacs", File: id + ".backup", TargetType: v1.BackupTargetType_BACKUP_TARGET_TYPE_DIRECTORY}
	if b := s.backupBucket.bucket; b != nil {
		run.TargetType, run.Directory = v1.BackupTargetType_BACKUP_TARGET_TYPE_BUCKET, b.GetEndpoint()+"/"+b.GetBucket()+"/"+b.GetPrefix()
	}
	s.backupRuns.runs = slices.Insert(s.backupRuns.runs, 0, run)
	return &v1.RunBackupResponse{Run: proto.CloneOf(run)}, nil
}

// ListBackupRuns answers the runs, newest first, filtered and paged, and
// then ends the running ones as SetBackupOutcome said.
func (h backupHandler) ListBackupRuns(_ context.Context, req *v1.ListBackupRunsRequest) (*v1.ListBackupRunsResponse, error) {
	s := h.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if o := s.backupRuns.outcome; o != nil {
		for _, r := range s.backupRuns.runs {
			if r.GetState() == v1.BackupRunState_BACKUP_RUN_STATE_RUNNING {
				r.State, r.EndTime, r.SizeBytes, r.Sha256, r.Reason = o.GetState(), o.GetEndTime(), o.GetSizeBytes(), o.GetSha256(), o.GetReason()
			}
		}
	}
	var runs []*v1.BackupRun
	for _, r := range s.backupRuns.runs {
		if req.GetState() == v1.BackupRunState_BACKUP_RUN_STATE_UNSPECIFIED || r.GetState() == req.GetState() {
			runs = append(runs, proto.CloneOf(r))
		}
	}
	from, to, next, err := pageOf(len(runs), req.GetPageSize(), req.GetPageToken())
	if err != nil {
		return nil, err
	}
	return &v1.ListBackupRunsResponse{Runs: runs[from:to], NextPageToken: next}, nil
}

// backupHandler is BackupService.
type backupHandler struct{ s *Server }

var _ nopacsv1connect.BackupServiceHandler = backupHandler{}

// CreateBackup streams what SetBackup set.
func (h backupHandler) CreateBackup(_ context.Context, _ *v1.CreateBackupRequest, stream nopacsv1connect.BackupServiceCreateBackupServerStream) error {
	h.s.mu.Lock()
	script := h.s.backup
	h.s.mu.Unlock()
	for data := script.data; len(data) > 0; {
		n := min(len(data), 1<<20)
		if err := stream.Send(&v1.CreateBackupResponse{Kind: &v1.CreateBackupResponse_Data{Data: data[:n]}}); err != nil {
			return err
		}
		data = data[n:]
	}
	if script.noEnd || script.summary == nil {
		return nil
	}
	return stream.Send(&v1.CreateBackupResponse{Kind: &v1.CreateBackupResponse_Summary{Summary: script.summary}})
}

// ExportTenant is not served by the fake.
func (backupHandler) ExportTenant(context.Context, *v1.ExportTenantRequest, nopacsv1connect.BackupServiceExportTenantServerStream) error {
	return connect.NewError(connect.CodeUnimplemented, "no such method")
}
