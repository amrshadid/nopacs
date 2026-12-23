// SPDX-License-Identifier: Apache-2.0

package registry

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// ErrCreationUndoing is the case, inside the unavailable kind, of a creation
// refused because a failed creation of the same name, or at the same
// database location, is still being undone: its open outlived its deadline
// and was still running when the request was answered, and what it made is
// removed once it ends (discardLater). Trying again after
// CreationUndoingRetryAfter may succeed.
var ErrCreationUndoing = errors.New("a failed creation of this tenant is still being undone")

// CreationUndoingRetryAfter is the delay a creation refused with
// ErrCreationUndoing is told to wait before it tries again: an open on a slow
// disk that outlived its deadline and the undoing's own wait (lateOpenWait)
// most often ends within it.
const CreationUndoingRetryAfter = 10 * time.Second

// checkUndoing refuses, with ErrCreationUndoing, a creation of name or at
// place (the database type and Driver.Location) while the remains of a
// failed creation of either are still to be removed. Without it the
// creation would find them and be refused as TENANT_DATA_LEFT, asking a
// person to move aside what this server made and will remove itself.
func (r *Registry) checkUndoing(name, place string) error {
	r.mu.Lock()
	pending := r.undoing[undoingName(name)] || r.undoing[undoingPlace(place)]
	r.mu.Unlock()
	if !pending {
		return nil
	}
	return fault.Wrap(fault.Unavailable, ErrCreationUndoing, "a failed creation of the tenant "+name+
		" is still being undone: its database's open outlived its deadline, and what it made is removed when that open ends; try again shortly")
}

// undoingName and undoingPlace are the keys of r.undoing for a name and a
// location, kept apart so a name never matches a location.
func undoingName(name string) string   { return "name\x00" + name }
func undoingPlace(place string) string { return "place\x00" + place }

// discardLater leaves the removal of what the failed creation of e made to a
// goroutine that does it once the open that outlived its deadline ends,
// with discard's rules: nothing is removed when found says the location was
// occupied (undo never calls it then), what was there before (found.Before)
// is kept, and the driver removes nothing another tenant claimed. Until it
// is done a creation of e's name or at place is told to try again shortly
// (checkUndoing). The goroutine lives no longer than the registry: when it
// is closed first, the remains are left in place, logged and recorded, and
// a creation of the name after the next start is refused as
// TENANT_DATA_LEFT, whose message says how to move them aside; nothing
// keeps the removal across a restart. failed is the request's entry, which
// the record of the removal names. The caller holds e.op and the name's and
// place's locks, and has removed the row and retired e.
func (r *Registry) discardLater(e *entry, drv Driver, address, place string, found Found, failed master.AuditEntry) {
	r.mu.Lock()
	if r.undoing == nil {
		r.undoing = map[string]bool{}
	}
	r.undoing[undoingName(e.name)] = true
	r.undoing[undoingPlace(place)] = true
	r.mu.Unlock()
	r.log.Warn("a failed creation's database is left in place until its open, still running, ends; it is removed then", "tenant", e.name)
	r.goOwned("discard", func() { r.discardWhenOpenEnds(e, drv, address, place, found, failed) })
}

// discardWhenOpenEnds is discardLater's goroutine. It takes the name's and
// the place's locks, as Create does, so the removal never runs beside a
// creation of either, and clears the marks before it lets them go and
// before it records the outcome, so a caller who reads the record and tries
// again is never told to wait, and the next creation finds the location as
// the removal left it.
func (r *Registry) discardWhenOpenEnds(e *entry, drv Driver, address, place string, found Found, failed master.AuditEntry) {
	if !openEnded(r.ctx, e, 50*time.Millisecond) {
		r.endUndoing(e.name, place)
		r.log.Warn("a failed creation's database is left in place: the server stopped before its open ended", "tenant", e.name)
		r.recordDiscard(e, failed, false, "the server stopped before the database's open ended; what it made is left in place")
		return
	}
	defer r.names.lock(e.name)()
	defer r.locations.lock(place)()
	ctx, cancel := context.WithTimeout(r.ctx, r.cfg.OpenTimeout)
	defer cancel()
	err := drv.Discard(ctx, e.id, e.name, address, found.Before)
	r.endUndoing(e.name, place)
	if err != nil {
		r.log.Warn("a failed creation's database could not be removed after its open ended", "tenant", e.name,
			"kind", fault.KindOf(err).String(), "message", fault.Message(err))
		r.recordDiscard(e, failed, false, "what the creation made could not be removed after its open ended: "+fault.Message(err))
		return
	}
	r.log.Info("a failed creation's database was removed after its open ended", "tenant", e.name)
	r.recordDiscard(e, failed, true, "")
}

// endUndoing clears discardLater's marks of name and place.
func (r *Registry) endUndoing(name, place string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.undoing, undoingName(name))
	delete(r.undoing, undoingPlace(place))
}

// recordDiscard writes the system's entry (DiscardMethod) of how the later
// removal of a failed creation's remains ended, joined to the request's
// entry failed by its request id and DetailRequestEntry. It is written also
// while the registry closes, which waits for it, under a deadline of its
// own; an entry the master does not take is logged.
func (r *Registry) recordDiscard(e *entry, failed master.AuditEntry, done bool, reason string) {
	outcome := master.OutcomeDone
	if !done {
		outcome = master.OutcomeFailed
	}
	entry := master.AuditEntry{
		ID:         r.cfg.NewID(),
		Time:       r.cfg.Now(),
		Method:     DiscardMethod,
		TenantName: e.name,
		Object:     "tenant/" + e.name,
		Outcome:    outcome,
		Reason:     fitAuditReason(reason),
		RequestID:  failed.RequestID,
		Details: map[string]string{
			DetailActor:        ActorSystem,
			DetailDatabaseType: e.driver,
			DetailRequestEntry: failed.ID,
			DetailDiscarded:    strconv.FormatBool(done),
		},
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.ctx), r.cfg.OpenTimeout)
	defer cancel()
	if err := r.cfg.Master.AppendAudit(ctx, entry); err != nil {
		r.log.Warn("the later removal of a failed creation's database could not be recorded", "tenant", e.name,
			"kind", fault.KindOf(err).String(), "message", fault.Message(err))
	}
}
