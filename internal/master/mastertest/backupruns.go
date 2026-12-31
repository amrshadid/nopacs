// SPDX-License-Identifier: Apache-2.0

package mastertest

import (
	"bytes"
	"strings"
	"sync"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// backupRun returns a new valid run due at slot and begun a minute later.
func (e *env) backupRun(slot time.Time) master.BackupRun {
	id := e.id("backup-")
	return master.BackupRun{ID: id, Slot: slot, Started: slot.Add(time.Minute), Directory: "/srv/Zoë/backups", File: id + ".backup"}
}

// mustBegin begins a run due at slot and returns it.
func (e *env) mustBegin(slot time.Time) master.BackupRun {
	e.Helper()
	r := e.backupRun(slot)
	e.ok("BeginBackupRun", e.s.BeginBackupRun(e.ctx, r, e.audit(), master.Server()))
	return r
}

// wholeEnd is the end of a whole run at at.
func wholeEnd(at time.Time) master.BackupRunEnd {
	return master.BackupRunEnd{State: master.BackupWhole, Time: at, Size: 1 << 40, SHA256: digest("a backup")}
}

// run reads the run id, failing the test when it cannot.
func (e *env) run(id string) master.BackupRun {
	e.Helper()
	r, err := e.s.BackupRun(e.ctx, id)
	e.ok("BackupRun "+id, err)
	return r
}

// testBackupRuns guards a run read back exactly at each step of its life:
// begun, ended whole with its size and digest, its file recorded gone; and
// that each step wrote its audit entry.
func testBackupRuns(e *env) {
	r := e.backupRun(T0)
	begun, ended, removed := e.audit(), e.audit(), e.audit()
	e.ok("BeginBackupRun", e.s.BeginBackupRun(e.ctx, r, begun, master.Server()))
	got := e.run(r.ID)
	if got.ID != r.ID || got.Seq < 1 || got.State != master.BackupRunning || got.Directory != r.Directory || got.File != r.File ||
		got.Size != 0 || got.SHA256 != nil || got.Reason != "" || !got.Ended.IsZero() || !got.Removed.IsZero() {
		e.Errorf("a run begun reads %+v", got)
	}
	if !SameTime(got.Slot, r.Slot) || !SameTime(got.Started, r.Started) {
		e.Errorf("times %v %v, want %v %v", got.Slot, got.Started, r.Slot, r.Started)
	}
	end := wholeEnd(T0.Add(time.Hour))
	e.ok("EndBackupRun", e.s.EndBackupRun(e.ctx, r.ID, end, ended))
	got = e.run(r.ID)
	if got.State != master.BackupWhole || got.Size != end.Size || !bytes.Equal(got.SHA256, end.SHA256) || !SameTime(got.Ended, end.Time) {
		e.Errorf("a run ended whole reads %+v", got)
	}
	e.ok("MarkBackupRemoved", e.s.MarkBackupRemoved(e.ctx, r.ID, T0.Add(2*time.Hour), false, removed))
	if got = e.run(r.ID); !SameTime(got.Removed, T0.Add(2*time.Hour)) || got.State != master.BackupWhole {
		e.Errorf("a run whose file is gone reads %+v", got)
	}
	if got.Missing {
		e.Error("a file the server removed reads as missing")
	}
	away := e.mustBegin(T0.Add(12 * time.Hour))
	e.ok("EndBackupRun", e.s.EndBackupRun(e.ctx, away.ID, wholeEnd(T0), e.audit()))
	e.ok("MarkBackupRemoved missing", e.s.MarkBackupRemoved(e.ctx, away.ID, T0, true, e.audit()))
	if got = e.run(away.ID); !got.Missing || !SameTime(got.Removed, T0) {
		e.Errorf("a run whose file is missing reads %+v", got)
	}
	found := e.audit()
	e.ok("MarkBackupFound", e.s.MarkBackupFound(e.ctx, away.ID, found))
	if got = e.run(away.ID); got.Missing || !got.Removed.IsZero() || !e.auditIDs()[found.ID] {
		e.Errorf("a run whose file is there again reads %+v, its entry written %v", got, e.auditIDs()[found.ID])
	}
	failed := e.mustBegin(T0.Add(24 * time.Hour))
	e.ok("EndBackupRun failed", e.s.EndBackupRun(e.ctx, failed.ID,
		master.BackupRunEnd{State: master.BackupFailed, Time: T0.Add(25 * time.Hour), Reason: "the disk is full"}, e.audit()))
	if got = e.run(failed.ID); got.State != master.BackupFailed || got.Reason != "the disk is full" || got.Size != 0 || got.SHA256 != nil {
		e.Errorf("a run that failed reads %+v", got)
	}
	ids := e.auditIDs()
	for what, a := range map[string]master.AuditEntry{"begin": begun, "end": ended, "removal": removed} {
		if !ids[a.ID] {
			e.Errorf("the %s wrote no audit entry", what)
		}
	}
	// Each end was told in the installation's feed with the run's own words,
	// and no directory or file.
	told := map[string]*tenant.BackupEnded{}
	for _, ev := range e.readAll("") {
		if p, ok := ev.Payload.(*tenant.BackupEnded); ok {
			told[p.Run] = p
		}
	}
	if len(told) != 3 || told[r.ID].State != master.BackupWhole || told[r.ID].Size != end.Size ||
		told[failed.ID].State != master.BackupFailed || told[failed.ID].Reason != "the disk is full" {
		e.Errorf("the feed tells of %d ended runs: %+v %+v", len(told), told[r.ID], told[failed.ID])
	}
	manual := e.backupRun(T0)
	manual.Slot = time.Time{}
	e.ok("BeginBackupRun with no slot", e.s.BeginBackupRun(e.ctx, manual, e.audit(), master.LocalOperator()))
	if got = e.run(manual.ID); !got.Slot.IsZero() {
		e.Errorf("a run with no slot reads %v", got.Slot)
	}
}

// testBackupRunRefusals guards what no run may do, each writing neither the
// change nor its entry: take an id already used (a slot run twice), run
// beside another, end twice, end when it is unknown, lose a file it does not
// have; and that an entry that cannot be written undoes its change.
func testBackupRunRefusals(e *env) {
	refuse := func(what string, kind fault.Kind, call func(master.AuditEntry) error) {
		e.Helper()
		a := e.audit()
		e.wantKind(what, call(a), kind)
		if e.auditIDs()[a.ID] {
			e.Errorf("%s wrote its audit entry", what)
		}
	}
	first := e.mustBegin(T0)
	refuse("a second run beside a running one", fault.Precondition, func(a master.AuditEntry) error {
		return e.s.BeginBackupRun(e.ctx, e.backupRun(T0.Add(24*time.Hour)), a, master.Server())
	})
	refuse("the removal of a running run's file", fault.Precondition, func(a master.AuditEntry) error {
		return e.s.MarkBackupRemoved(e.ctx, first.ID, T0, false, a)
	})
	taken := e.audit()
	e.ok("an entry whose id is used again", e.s.SetSetting(e.ctx, "audit.reads", "counted", taken, master.LocalOperator()))
	if e.s.EndBackupRun(e.ctx, first.ID, wholeEnd(T0.Add(time.Hour)), taken) == nil || e.run(first.ID).State != master.BackupRunning {
		e.Error("a run ended without its audit entry")
	}
	e.ok("EndBackupRun", e.s.EndBackupRun(e.ctx, first.ID, wholeEnd(T0.Add(time.Hour)), e.audit()))
	refuse("a second run of one slot", fault.Conflict, func(a master.AuditEntry) error {
		return e.s.BeginBackupRun(e.ctx, first, a, master.Server())
	})
	refuse("a second end", fault.Precondition, func(a master.AuditEntry) error {
		return e.s.EndBackupRun(e.ctx, first.ID, master.BackupRunEnd{State: master.BackupFailed, Time: T0, Reason: "again"}, a)
	})
	refuse("the end of an unknown run", fault.NotFound, func(a master.AuditEntry) error {
		return e.s.EndBackupRun(e.ctx, "none", wholeEnd(T0), a)
	})
	refuse("the removal of an unknown run's file", fault.NotFound, func(a master.AuditEntry) error {
		return e.s.MarkBackupRemoved(e.ctx, "none", T0, false, a)
	})
	e.ok("MarkBackupRemoved", e.s.MarkBackupRemoved(e.ctx, first.ID, T0, false, e.audit()))
	refuse("a second removal", fault.Precondition, func(a master.AuditEntry) error {
		return e.s.MarkBackupRemoved(e.ctx, first.ID, T0, false, a)
	})
	refuse("a file found again that the server removed", fault.Precondition, func(a master.AuditEntry) error {
		return e.s.MarkBackupFound(e.ctx, first.ID, a)
	})
	refuse("the file of an unknown run found again", fault.NotFound, func(a master.AuditEntry) error {
		return e.s.MarkBackupFound(e.ctx, "none", a)
	})
	refuse("another try of a slot that has a whole run", fault.Conflict, func(a master.AuditEntry) error {
		return e.s.BeginBackupRun(e.ctx, e.backupRun(T0), a, master.Server())
	})
	_, err := e.s.BackupRun(e.ctx, "none")
	e.wantKind("BackupRun of an unknown id", err, fault.NotFound)

	bad := func(change func(*master.BackupRun)) master.BackupRun {
		r := e.backupRun(T0.Add(48 * time.Hour))
		change(&r)
		return r
	}
	for what, r := range map[string]master.BackupRun{
		"no id":             bad(func(r *master.BackupRun) { r.ID = "" }),
		"no start":          bad(func(r *master.BackupRun) { r.Started = time.Time{} }),
		"no directory":      bad(func(r *master.BackupRun) { r.Directory = "" }),
		"no file":           bad(func(r *master.BackupRun) { r.File = "" }),
		"a file name NUL":   bad(func(r *master.BackupRun) { r.File = "a\x00b" }),
		"a directory past":  bad(func(r *master.BackupRun) { r.Directory = strings.Repeat("d", master.MaxBackupDirectoryLength+1) }),
		"a slot past times": bad(func(r *master.BackupRun) { r.Slot = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC) }),
	} {
		e.wantKind("a run with "+what, e.s.BeginBackupRun(e.ctx, r, e.audit(), master.Server()), fault.Invalid)
	}
	running := e.mustBegin(T0.Add(24 * time.Hour))
	for what, end := range map[string]master.BackupRunEnd{
		"running":             {State: master.BackupRunning, Time: T0, Reason: "x"},
		"whole with no size":  {State: master.BackupWhole, Time: T0, SHA256: digest("x")},
		"whole and a reason":  {State: master.BackupWhole, Time: T0, Size: 1, SHA256: digest("x"), Reason: "x"},
		"failed, no reason":   {State: master.BackupFailed, Time: T0},
		"failed with a size":  {State: master.BackupFailed, Time: T0, Size: 1, Reason: "x"},
		"interrupted, no end": {State: master.BackupInterrupted, Reason: "x"},
	} {
		e.wantKind("an end "+what, e.s.EndBackupRun(e.ctx, running.ID, end, e.audit()), fault.Invalid)
	}
}

// testBackupRunsListed guards the list, the last begun first whatever the
// clock said, by state and in pages whose cursors are bound to the state;
// and the last scheduled run at or before a time, the later of two tries,
// which passes over a run no
// schedule asked for and one from when the clock stood ahead.
func testBackupRunsListed(e *env) {
	_, err := e.s.LastScheduledBackup(e.ctx, T0)
	e.wantKind("LastScheduledBackup of none", err, fault.NotFound)
	day := 24 * time.Hour
	// The clock stood ten years ahead for the second run and was set back.
	slots := []time.Time{T0, T0.Add(3650 * day), T0.Add(day), {}, T0.Add(2 * day)}
	var ids []string
	for i, slot := range slots {
		r := e.backupRun(T0.Add(time.Duration(i) * time.Minute))
		r.Slot = slot
		e.ok("BeginBackupRun", e.s.BeginBackupRun(e.ctx, r, e.audit(), master.Server()))
		end := wholeEnd(T0)
		if i == 2 {
			end = master.BackupRunEnd{State: master.BackupInterrupted, Time: T0, Reason: "stopped"}
		}
		e.ok("EndBackupRun", e.s.EndBackupRun(e.ctx, r.ID, end, e.audit()))
		ids = append([]string{r.ID}, ids...)
	}
	// Two tries of one slot: the last is the later begun.
	var tries [2]master.BackupRun
	for i := range tries {
		tries[i] = e.mustBegin(T0.Add(5000 * day))
		e.ok("EndBackupRun", e.s.EndBackupRun(e.ctx, tries[i].ID, master.BackupRunEnd{State: master.BackupFailed, Time: T0, Reason: "x"}, e.audit()))
	}
	if r, err := e.s.LastScheduledBackup(e.ctx, T0.Add(5000*day)); err != nil || r.ID != tries[1].ID {
		e.Errorf("the last of two tries is %s, %v; want %s", r.ID, err, tries[1].ID)
	}
	list := func(f master.BackupRunFilter) string {
		var got []string
		cursor := ""
		for {
			page, next, err := e.s.ListBackupRuns(e.ctx, f, master.Page{Limit: 2, Cursor: cursor})
			e.ok("ListBackupRuns", err)
			for _, r := range page {
				got = append(got, r.ID)
			}
			if cursor = next; next == "" {
				return strings.Join(got, " ")
			}
		}
	}
	if got, want := list(master.BackupRunFilter{}), tries[1].ID+" "+tries[0].ID+" "+strings.Join(ids, " "); got != want {
		e.Errorf("the list is %s, want %s", got, want)
	}
	if got := list(master.BackupRunFilter{State: master.BackupInterrupted}); got != ids[2] {
		e.Errorf("the interrupted runs are %s, want %s", got, ids[2])
	}
	_, next, err := e.s.ListBackupRuns(e.ctx, master.BackupRunFilter{State: master.BackupWhole}, master.Page{Limit: 1})
	e.ok("ListBackupRuns", err)
	_, _, err = e.s.ListBackupRuns(e.ctx, master.BackupRunFilter{}, master.Page{Limit: 1, Cursor: next})
	e.wantKind("a cursor of another state", err, fault.Invalid)
	_, _, err = e.s.ListBackupRuns(e.ctx, master.BackupRunFilter{State: "done"}, master.Page{Limit: 1})
	e.wantKind("a state that is none", err, fault.Invalid)
	for at, want := range map[time.Time]string{
		T0:                        ids[4],
		T0.Add(day - time.Second): ids[4],
		T0.Add(day):               ids[2],
		T0.Add(30 * day):          ids[0],
		T0.Add(3650 * day):        ids[3],
	} {
		if r, err := e.s.LastScheduledBackup(e.ctx, at); err != nil || r.ID != want {
			e.Errorf("the last scheduled run at %v is %s, %v; want %s", at, r.ID, err, want)
		}
	}
}

// testBackupRunRace guards the one running backup when several are begun at
// once: exactly one is, and it alone wrote its entry.
func testBackupRunRace(e *env) {
	const n = 8
	runs, entries, errs := make([]master.BackupRun, n), make([]master.AuditEntry, n), make([]error, n)
	for i := range runs {
		runs[i], entries[i] = e.backupRun(T0.Add(time.Duration(i)*24*time.Hour)), e.audit()
	}
	var wg sync.WaitGroup
	for i := range runs {
		wg.Go(func() { errs[i] = e.s.BeginBackupRun(e.ctx, runs[i], entries[i], master.Server()) })
	}
	wg.Wait()
	begun, ids := 0, e.auditIDs()
	for i, err := range errs {
		if err == nil {
			begun++
		} else {
			e.wantKind("a run begun beside another", err, fault.Precondition)
		}
		if ids[entries[i].ID] != (err == nil) {
			e.Errorf("run %d: begun %v, its entry written %v", i, err == nil, ids[entries[i].ID])
		}
	}
	if begun != 1 {
		e.Errorf("%d runs were begun at once, want 1", begun)
	}
}
