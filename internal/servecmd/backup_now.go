// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"maps"
	"sync"

	"github.com/amrshadid/nopacs/internal/backup"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// A backup asked for (BackupService.RunBackup) is one more backup into the
// backup directory or bucket, made by the schedule's own steps: the one maker, a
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
	target  backupTarget
}

// StartBackup begins a backup into the backup directory or bucket now and returns its
// run, running, without waiting for it: the backup goes on whatever becomes of
// ctx. The run is recorded by by, checked in the same transaction, with the
// entry opened returns for it. Refused, with nothing recorded, when neither
// is set or it cannot be used, when a backup or an export runs, and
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
		defer b.target.close()
		defer b.session.End()
		proven, err := s.produce(life, b.session, b.target, b.run.File)
		if s.finish(life, b.run, b.held, proven, err) {
			s.retain(life, b.target)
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
	at, err := s.backupPlace(ctx)
	if err != nil {
		return askedBackup{}, err
	}
	started := s.now()
	b := askedBackup{run: master.BackupRun{ID: "backup-now-" + s.newID(), State: master.BackupRunning, Started: started,
		Directory: at.where(), File: s.names().file(started)}}
	s.cleanStaging()
	if b.target, err = s.open(ctx, at); err != nil {
		return askedBackup{}, err
	}
	defer func() {
		if err != nil {
			b.target.close()
		}
	}()
	if err := b.target.clean(ctx); err != nil {
		return askedBackup{}, err
	}
	// Names are told apart to the second.
	if _, serr := b.target.size(ctx, b.run.File); serr == nil {
		return askedBackup{}, fault.New(fault.Conflict, "a backup was made in this same second; ask again")
	}
	if err := s.checkRoom(ctx, b.target.disk()); err != nil {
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
		s.notRecorded(b.run, b.held, err)
		return askedBackup{}, err
	}
	return b, nil
}
