// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"sync"

	"github.com/amrshadid/nopacs/internal/fault"
)

// Slot orders the hand-offs of one server: one backup or export at a time,
// as the API's contract says, and no reclaim of a tenant beside an export of
// it, which would make it writable while the export still hands out its
// transfer key. A server has one, held by the backups its API answers and
// by those it makes by itself, so neither runs beside the other. Its zero
// value is ready to use.
type Slot struct {
	mu sync.Mutex
	// exporting is the tenant an export runs for; "" for none.
	exporting string
	// backingUp is set while a backup runs.
	backingUp bool
	// reclaiming are the tenants a reclaim is taking back.
	reclaiming map[string]bool
	// restoring are the removed tenants a restore is bringing back.
	restoring map[string]bool
}

// ErrOneAtATime is the refusal of a backup or an export asked while another
// runs: it passes by itself once that one ends.
var ErrOneAtATime = fault.New(fault.Exhausted, "a backup or an export is running on this server; one runs at a time")

// TakeBackup holds the slot for a backup. One backup or export runs at a
// time, as the contract says: each holds a read transaction open on the
// databases it reads for as long as its client takes, and two would only
// double that cost for no gain, the second holding what the first holds.
// A reclaim may run beside a backup: the backup reads whatever state the
// tenant is in.
func (s *Slot) TakeBackup() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.exporting != "" || s.backingUp {
		return ErrOneAtATime
	}
	s.backingUp = true
	return nil
}

// EndBackup lets the slot go after a backup.
func (s *Slot) EndBackup() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.backingUp = false
}

// TakeExport holds the slot for an export of the tenant named name.
func (s *Slot) TakeExport(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.exporting != "" || s.backingUp:
		return ErrOneAtATime
	case s.reclaiming[name]:
		return fault.New(fault.Precondition, "a reclaim of the tenant "+name+" is running; export it once the reclaim has ended")
	}
	s.exporting = name
	return nil
}

// EndExport lets the slot go after an export.
func (s *Slot) EndExport() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.exporting = ""
}

// TakeReclaim holds the tenant named name for a reclaim.
func (s *Slot) TakeReclaim(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.exporting == name:
		return fault.New(fault.Precondition, "an export of the tenant "+name+" is running; take it back once the export has ended, "+
			"and only if no import followed")
	case s.reclaiming[name]:
		return fault.New(fault.Precondition, "a reclaim of the tenant "+name+" is running already")
	}
	if s.reclaiming == nil {
		s.reclaiming = map[string]bool{}
	}
	s.reclaiming[name] = true
	return nil
}

// TakeRestore holds the removed tenant named name for a restore, so two
// restores of one name do not check and advance its owner records at once.
func (s *Slot) TakeRestore(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.restoring[name] {
		return fault.New(fault.Conflict, "a restore of the tenant "+name+" is running already")
	}
	if s.restoring == nil {
		s.restoring = map[string]bool{}
	}
	s.restoring[name] = true
	return nil
}

// EndRestore lets the tenant named name go after its restore.
func (s *Slot) EndRestore(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.restoring, name)
}

// EndReclaim lets the tenant named name go after its reclaim.
func (s *Slot) EndReclaim(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.reclaiming, name)
}
