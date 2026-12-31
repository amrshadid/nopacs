// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"maps"
	"os"
	"sync"

	"github.com/amrshadid/nopacs/internal/backup"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// A backup asked for (BackupService.RunBackup) is one more backup into the
// backup directory, made by the schedule's own steps: the one maker, a
// partial name, the file read back and proven, the record, and the removal of
// the older ones past backup.keep. It has no slot, so the schedule neither
// counts it as the backup of a time nor tries it again.

// askedRuns holds the backups asked for while the server runs: the context
// they are made under, which the server's stop ends, and the wait for them.
type askedRuns struct {
	mu sync.Mutex
	// ctx is nil until the runner starts and once it stops.
	ctx context.Context //nolint:containedctx // The life of the runner, which a request's backup outlives the request under.
	wg  sync.WaitGroup
}

// open lets backups be asked for, to be made under ctx.
func (a *askedRuns) open(ctx context.Context) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.ctx = ctx
}

// join counts one backup in, and returns the context it is made under and
// what counts it out. Unavailable when none may begin now.
func (a *askedRuns) join() (context.Context, func(), error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.ctx == nil || a.ctx.Err() != nil {
		return nil, nil, fault.New(fault.Unavailable, "the server is starting or stopping; ask again once it serves")
	}
	a.wg.Add(1)
	return a.ctx, a.wg.Done, nil
}

// closeAndWait refuses any further backup and waits for those being made.
func (a *askedRuns) closeAndWait() {
	a.mu.Lock()
	a.ctx = nil
	a.mu.Unlock()
	a.wg.Wait()
}

// askedBackup is a backup asked for that has begun: what its making needs.
type askedBackup struct {
	run     master.BackupRun
	held    map[string]string
	session *backup.Session
	dir     *os.Root
}

// StartBackup begins a backup into the backup directory now and returns its
// run, running, without waiting for it: the backup goes on whatever becomes of
// ctx. The run is recorded by by, checked in the same transaction, with the
// entry opened returns for it. Refused, with nothing recorded, when no
// directory is set or it cannot be used, when a backup or an export runs, and
// when a run a stop left is not settled yet.
func (s *backupSchedule) StartBackup(ctx context.Context, by master.Actor,
	opened func(run string, details map[string]string) master.AuditEntry,
) (master.BackupRun, error) {
	life, leave, err := s.asked.join()
	if err != nil {
		return master.BackupRun{}, err
	}
	if !s.busy.TryLock() {
		leave()
		return master.BackupRun{}, backup.ErrOneAtATime
	}
	release := func() {
		s.busy.Unlock()
		leave()
	}
	b, err := s.beginAsked(ctx, life, by, opened)
	if err != nil {
		release()
		return master.BackupRun{}, err
	}
	go func() {
		defer release()
		defer func() { _ = b.dir.Close() }()
		defer b.session.End()
		proven, err := s.produce(life, b.session, b.dir, b.run.File)
		if s.finish(life, b.run, b.held, proven, err) {
			s.retain(life, b.dir, b.run.Directory)
		}
	}()
	return b.run, nil
}

// beginAsked takes what the backup needs and records its run. On an error
// nothing is held and no run is on record.
func (s *backupSchedule) beginAsked(ctx, life context.Context, by master.Actor,
	opened func(run string, details map[string]string) master.AuditEntry,
) (_ askedBackup, err error) {
	// Looked at before anything in the directory is touched: an unfinished
	// file is how a run a stop left is judged, and the next step removes it.
	left, _, err := s.master.ListBackupRuns(ctx, master.BackupRunFilter{State: master.BackupRunning}, master.Page{Limit: 1})
	if err != nil {
		return askedBackup{}, err
	}
	if len(left) > 0 {
		return askedBackup{}, fault.New(fault.Precondition, "the backup run "+left[0].ID+" is still on record as running, left by a stop or an outage, "+
			"and is being looked at; ask again in a few minutes, or follow it in the list of backup runs")
	}
	path, err := s.values.BackupDirectory(ctx)
	if err != nil {
		return askedBackup{}, err
	}
	if path == "" {
		return askedBackup{}, fault.New(fault.Precondition, settings.BackupDirectory+" names no directory, so there is nowhere to write a backup: "+
			"set it on the installation first; it needs no "+settings.BackupInterval)
	}
	started := s.now()
	b := askedBackup{run: master.BackupRun{ID: "backup-now-" + s.newID(), State: master.BackupRunning, Started: started,
		Directory: path, File: s.names().file(started)}}
	if b.dir, err = s.openDirectory(ctx, path); err != nil {
		return askedBackup{}, err
	}
	defer func() {
		if err != nil {
			_ = b.dir.Close()
		}
	}()
	if err := s.names().removePartials(b.dir); err != nil {
		return askedBackup{}, err
	}
	// Names are told apart to the second.
	if _, serr := b.dir.Lstat(b.run.File); serr == nil {
		return askedBackup{}, fault.New(fault.Conflict, "a backup was made in this same second; ask again")
	}
	if err := s.checkRoom(ctx, path); err != nil {
		return askedBackup{}, err
	}
	if b.session, err = s.maker.Begin(life); err != nil {
		return askedBackup{}, err
	}
	b.held = backup.TenantDetails(b.session.Tenants())
	details := map[string]string{"file": b.run.File, "stream": "opened"}
	maps.Copy(details, b.held)
	if err := s.master.BeginBackupRun(ctx, b.run, opened(b.run.ID, details), by); err != nil {
		b.session.End()
		// A record that was made although its answer was lost is settled by
		// the schedule's next look.
		s.settled.Store(false)
		return askedBackup{}, err
	}
	return b, nil
}
