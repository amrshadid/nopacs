// SPDX-License-Identifier: Apache-2.0

package master

import (
	"context"
	"strconv"
	"time"
)

// BackupRuns is the master's record of the backups the server makes by
// itself into a directory of its own: when each was due, where it stands and
// the file it left. Store includes it. The server reads it to know which
// backup is due next, so a restart neither makes one twice nor forgets one;
// to know which files are its own to remove; and to say when the last whole
// one was made.
//
// EndBackupRun, MarkBackupRemoved and MarkBackupFound take no Actor: each is
// the server recording what it already did to a file, or saw of one.
// BeginBackupRun takes one, as Store says.
//
// The rows are never pruned: one a day is a few hundred a year, and each
// tells what became of a backup.
type BackupRuns interface {
	// BeginBackupRun adds r as running, with its audit entry. In one
	// transaction it checks that no run has its id, and none of its slot
	// ended whole (Conflict), and that no other run is running
	// (Precondition), and gives it the next Seq. r's
	// State, Seq and the fields of its end are not read.
	BeginBackupRun(ctx context.Context, r BackupRun, audit AuditEntry, by Actor) error
	// EndBackupRun ends the running run id as end says, with its audit
	// entry and, in the installation's event feed, the event that tells of
	// it. An unknown run is NotFound; one that ended already is
	// Precondition, and writes nothing.
	EndBackupRun(ctx context.Context, id string, end BackupRunEnd, audit AuditEntry) error
	// BackupRun returns the run with this id, or NotFound.
	BackupRun(ctx context.Context, id string) (BackupRun, error)
	// ListBackupRuns returns a page of the runs the filter keeps, the one
	// begun last first.
	ListBackupRuns(ctx context.Context, filter BackupRunFilter, page Page) ([]BackupRun, string, error)
	// LastScheduledBackup returns the run with the latest slot at or before
	// notAfter, the one begun last of several of one slot, whatever became
	// of it, or NotFound when there is none. A
	// run made when the clock stood later than notAfter is not one: a clock
	// once far ahead would otherwise hold back every backup until that time
	// came.
	LastScheduledBackup(ctx context.Context, notAfter time.Time) (BackupRun, error)
	// MarkBackupRemoved records that the file of the whole run id is gone
	// since at, with its audit entry: removed by the server, or, with
	// missing, found gone. An unknown run is NotFound; one that is not
	// whole, or whose file is recorded gone already, is Precondition.
	MarkBackupRemoved(ctx context.Context, id string, at time.Time, missing bool, audit AuditEntry) error
	// MarkBackupFound records that the file of the whole run id, recorded
	// missing, is there again (its disk was away), with its audit entry. An
	// unknown run is NotFound; one whose file is not recorded missing is
	// Precondition, one the server removed itself among them.
	MarkBackupFound(ctx context.Context, id string, audit AuditEntry) error
}

// BackupRunState is where a backup run stands.
type BackupRunState string

// The states of a backup run. Only a running one changes; the other three
// are its end.
const (
	// BackupRunning is a backup being written or verified.
	BackupRunning BackupRunState = "running"
	// BackupWhole is a backup whose file was read back and proven whole.
	BackupWhole BackupRunState = "whole"
	// BackupFailed is a backup that could not be made, or was not whole
	// when it was read back; it left no file, but for one a stop left under
	// its final name that was not proven whole since, which is kept.
	BackupFailed BackupRunState = "failed"
	// BackupInterrupted is a backup the server stopped in the middle of; it
	// left no file, unless its directory was away when the server looked.
	BackupInterrupted BackupRunState = "interrupted"
)

// Valid reports whether s is one of the four states.
func (s BackupRunState) Valid() bool {
	return s == BackupRunning || s.ended()
}

// ended reports whether s is one of the three ends.
func (s BackupRunState) ended() bool {
	return s == BackupWhole || s == BackupFailed || s == BackupInterrupted
}

// The bounds of a backup run's text.
const (
	// MaxBackupDirectoryLength bounds a run's directory, the bound of the
	// setting that names it.
	MaxBackupDirectoryLength = 4096
	// MaxBackupFileLength bounds the name of a run's file, the bound of a
	// name on the common file systems.
	MaxBackupFileLength = 255
	// MaxBackupReasonLength bounds why a run did not end whole.
	MaxBackupReasonLength = MaxAuditReasonLength
	// backupDigestLength is the length of a SHA-256.
	backupDigestLength = 32
)

// BackupRun is one backup the server made, or tried to make, by itself.
type BackupRun struct {
	// ID names the run. A scheduled run's id is made from its slot and which
	// try of it this is, so no try is ever made twice.
	ID string
	// Seq is the run's place among all runs, growing with each: the order
	// they were begun in, which a clock set back does not change.
	Seq int64
	// Slot is the time the schedule had the run due at; zero for a run no
	// schedule asked for.
	Slot time.Time
	// State is where the run stands.
	State BackupRunState
	// Started is when the run began, and Ended when it ended, zero while it
	// runs.
	Started, Ended time.Time
	// Directory is the absolute path the file is in, as the installation
	// set it. It is a path of the server's own disks: shown only to whoever
	// may set it, never in an audit entry or a log line.
	Directory string
	// File is the file's name in Directory.
	File string
	// Size and SHA256 are the file's, for a whole run.
	Size   int64
	SHA256 []byte
	// Reason is why the run did not end whole; empty for one that did.
	Reason string
	// Removed is when the file of a whole run was found gone or was removed
	// to make room; zero while it is there.
	Removed time.Time
	// Missing says the file was found gone, not removed by the server: it is
	// there again when its disk is.
	Missing bool
}

// Validate returns an Invalid error for a run BeginBackupRun would refuse.
func (r BackupRun) Validate() error {
	if err := ValidateID("backup run id", r.ID); err != nil {
		return err
	}
	if !r.Slot.IsZero() {
		if err := ValidateTime("backup run's slot", r.Slot); err != nil {
			return err
		}
	}
	if err := ValidateTime("backup run's start", r.Started); err != nil {
		return err
	}
	if err := validateText("backup run's directory", r.Directory, 1, MaxBackupDirectoryLength); err != nil {
		return err
	}
	return validateText("backup run's file", r.File, 1, MaxBackupFileLength)
}

// BackupRunEnd is how a backup run ended.
type BackupRunEnd struct {
	// State is BackupWhole, BackupFailed or BackupInterrupted.
	State BackupRunState
	// Time is when it ended.
	Time time.Time
	// Size and SHA256 are the file's, for a whole run only.
	Size   int64
	SHA256 []byte
	// Reason is why the run is not whole; empty for one that is.
	Reason string
}

// Validate returns an Invalid error for an end that is not one: a whole run
// has a size and a digest and no reason, any other a reason and neither.
func (e BackupRunEnd) Validate() error {
	if !e.State.ended() {
		return invalid("a backup run ends whole, failed or interrupted")
	}
	if err := ValidateTime("backup run's end", e.Time); err != nil {
		return err
	}
	if e.State == BackupWhole {
		if e.Size <= 0 || len(e.SHA256) != backupDigestLength || e.Reason != "" {
			return invalid("a whole backup run has its file's size and SHA-256 of " + strconv.Itoa(backupDigestLength) + " bytes, and no reason")
		}
		return nil
	}
	if e.Size != 0 || len(e.SHA256) != 0 {
		return invalid("only a whole backup run has a size and a SHA-256")
	}
	return validateText("backup run's reason", e.Reason, 1, MaxBackupReasonLength)
}

// BackupRunFilter narrows ListBackupRuns. The zero filter keeps every run.
type BackupRunFilter struct {
	// State keeps the runs in this state; empty for every state.
	State BackupRunState
}

// Validate returns an Invalid error for a state that is not one of the four.
func (f BackupRunFilter) Validate() error {
	if f.State != "" && !f.State.Valid() {
		return invalid("a backup run's state is running, whole, failed or interrupted")
	}
	return nil
}

// Binding is what a cursor of a list with the filter is bound to.
func (f BackupRunFilter) Binding() string { return string(f.State) }
