// SPDX-License-Identifier: Apache-2.0

package registry

import (
	"context"
	"crypto/subtle"
	"errors"
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// NewTenant is a tenant to create.
type NewTenant struct {
	// ID is the tenant's id, made by the caller, so a repeated request
	// names the same tenant.
	ID string
	// Name is the tenant's name (master.ValidateTenantName).
	Name string
	// Driver is the database type, one of Config.Drivers.
	Driver string
	// Address is the database's address with its password; empty for a
	// type that needs none (SQLite). It is sealed before it is stored and
	// appears in nothing the registry returns, logs or records.
	Address string
	// Restore registers again a tenant Remove removed, from the database
	// it left at its location: the location must hold a tenant's database
	// (the reverse of a new tenant's rule), its areas are not checked
	// (their files are the tenant's own), and a creation that fails never
	// discards what is there. ID is the id the tenant had, which its
	// database's secrets are sealed under (OpenRemoved, ProveRemoved).
	Restore bool
	// Anchor, with Restore, is the master's anchor of the tenant's audit
	// log its removal found (LogHead.Anchor): written again once the row
	// is, before the tenant opens, so the master goes on checking the log
	// from where it did. A zero To writes none.
	Anchor master.AuditAnchor
}

// Create creates a tenant, whole or not at all, as the API contract's
// CreateTenant says, and audits the request by how it ended.
//
// It writes the tenant's row as upgrading together with a system audit
// entry saying the creation started (StartMethod), which carries the
// request's id so the two can be joined; then it opens and migrates the
// tenant's database. When the tenant is ready, the state write that records
// it carries the request's own entry, audit, with outcome done. When the
// database cannot be opened or upgraded, the removal of the row carries the
// request's entry with outcome failed, the reason (the registry's phrases and
// the driver's safe message) and the detail undone; the tenant is
// unregistered and the failure returned: Unavailable when the database does
// not answer or its tables cannot be made, Invalid when it refuses the
// address or its file, Internal for the rest (an address that does not open
// with this key file, a driver that panicked). So the request's entry is
// written once, with its real outcome, in the same transaction as the change
// that settles the creation. Create sets the entry's outcome and reason, the
// caller's being replaced, and its tenant name when the caller left it
// empty. If the row cannot be removed (the master does not answer), the
// tenant stays registered in the state the master has, the request's entry
// is not written, and the error says so.
//
// by is who asks for the creation. The master checks it in the transaction
// that writes the row (master.Store), so a key revoked, expired or stripped
// of its role since the request was checked writes nothing, and Create
// returns the master's refusal (master.RefusalOf finds it). Once the row is
// written the creation is under way, and the writes that settle it (ready
// with the request's entry, or the removal that undoes it) are the server's
// own, as they are when a start finishes a creation a crash interrupted: a
// revocation while the database is being opened does not leave a creation
// half made. A repeat, which writes no row, has by checked in the state write
// that records it ready, when there is one.
//
// It reports whether it wrote the request's entry, with whatever outcome, so
// the caller records the request itself exactly when Create did not: a
// creation refused or failing before anything was written, a refusal of by,
// or an entry the master could not take.
//
// It is safe to repeat. Only a crash after the row is written leaves an
// upgrading row and the started entry, and the next start finishes it with a
// system entry naming the request that began it (DetailCreationRequest). A
// Create again with the same id, name, database type and address finishes
// the first one's work, or finds it done, and records its own request (with
// the state write that makes the tenant ready, or with AppendAudit when
// there is nothing to write). A tenant of that name with another id, type or
// address is Conflict. A repeat that cannot open the database records its
// request as failed and leaves the row, which it did not write.
//
// A new tenant, one whose row does not exist yet, is refused as
// Precondition before anything is written when its database location
// already holds a database or one of its areas holds a file (CheckUnused):
// what a removed tenant of the same name left is never taken over. A
// creation of a name, or at a location, whose failed creation's remains are
// still to be removed once its late open ends (discardLater) is refused
// first, as Unavailable with ErrCreationUndoing, so a retry is told to wait
// rather than to clean up by hand what this server made.
func (r *Registry) Create(ctx context.Context, nt NewTenant, audit master.AuditEntry, by master.Actor) (master.Tenant, bool, error) {
	if err := r.enter(); err != nil {
		return master.Tenant{}, false, err
	}
	defer r.wg.Done()
	if err := master.ValidateID("tenant id", nt.ID); err != nil {
		return master.Tenant{}, false, err
	}
	if err := master.ValidateTenantName(nt.Name); err != nil {
		return master.Tenant{}, false, err
	}
	if err := by.Validate(); err != nil {
		return master.Tenant{}, false, err
	}
	drv, ok := r.cfg.Drivers[nt.Driver]
	if !ok {
		return master.Tenant{}, false, fault.New(fault.Invalid, "this server has no driver for the database type "+nt.Driver)
	}
	// The address is checked by its driver before anything is written, so
	// an address the driver refuses never leaves a row behind. The driver's
	// error is replaced by a fixed message of its kind: whatever it says,
	// it was handed the address.
	loc, err := drv.Location(nt.Name, nt.Address)
	if err != nil {
		return master.Tenant{}, false, fault.New(fault.KindOf(err), "the database address is not one the database type "+nt.Driver+" takes")
	}
	audit = withDetails(audit, map[string]string{DetailDatabaseType: nt.Driver})
	audit.Outcome, audit.Reason = master.OutcomeDone, ""
	if audit.TenantName == "" {
		audit.TenantName = nt.Name
	}
	// The request's entry is written later, with a state change or a
	// removal that add their details; it is checked now, at its largest, so
	// nothing is written for an entry the master would refuse at the end.
	if err := audit.ValidateWith(master.DetailOldState, master.DetailNewState, DetailUndone, DetailDiscarded); err != nil {
		return master.Tenant{}, false, err
	}
	r.listing.RLock()
	defer r.listing.RUnlock()
	defer r.names.lock(nt.Name)()
	// Held to the end, the undoing of a failure included: a creation of
	// another name on the same database waits, so it neither finds the
	// location free while this one migrates nor has its tables dropped
	// when this one fails.
	place := nt.Driver + "\x00" + loc
	defer r.locations.lock(place)()
	// Checked under both locks, which the later removal of a failed
	// creation's remains also takes, so the answer cannot be stale.
	if err := r.checkUndoing(nt.Name, place); err != nil {
		return master.Tenant{}, false, err
	}

	row, wrote, found, err := r.findOrWrite(ctx, nt, audit, by, drv)
	if err != nil {
		return master.Tenant{}, false, err
	}
	if nt.Restore && wrote && nt.Anchor.To > 0 {
		r.keepAnchor(ctx, nt)
	}
	if r.afterRow != nil {
		if err := r.afterRow(); err != nil {
			return master.Tenant{}, false, err
		}
	}

	e := r.register(row)
	if e == nil {
		if r.closed.Load() {
			return master.Tenant{}, false, fault.New(fault.Unavailable, "the server is shutting down")
		}
		return master.Tenant{}, false, fault.New(fault.Conflict, "a tenant named "+nt.Name+" is being replaced; try again")
	}
	e.op.Lock()
	defer e.op.Unlock()
	if e.removed {
		return master.Tenant{}, false, fault.New(fault.NotFound, "the tenant was removed while it was being created")
	}
	// The state write that settles the creation is this call's, with the
	// request's entry, so the open does not write one of its own.
	e.holdWrite = true
	e.openBound = r.createOpenBound(ctx)
	if e.store == nil || e.view.Load().state != master.StateReady {
		r.refresh(e, true)
	}
	e.holdWrite = false
	e.openBound = 0
	v := e.view.Load()
	if v.state == master.StateReady {
		// The row this call wrote was checked against by; the write that
		// settles it is the server's. A repeat wrote no row, so its own
		// state write is where by is checked.
		settleBy := master.Server()
		if !wrote {
			settleBy = by
		}
		err := r.recordReady(ctx, e, audit, settleBy)
		if err == nil {
			row.State, row.StateReason = v.state, v.reason
			return row, true, nil
		}
		if fault.KindOf(err) == fault.NotFound {
			r.unregister(e)
			r.retireLocked(e)
			return master.Tenant{}, false, fault.New(fault.NotFound, "the tenant was removed while it was being created")
		}
		if _, refused := master.RefusalOf(err); refused {
			// The repeat may no longer act: the request is the caller's to
			// record. The master's state follows the view, as on any check.
			r.settle(e, v.state, v.reason)
			return master.Tenant{}, false, err
		}
		// The master did not record it ready: the creation did not settle,
		// so it is undone as a failure.
		e.lastKind = fault.Unavailable
		v = &view{state: master.StateUnreachable, reason: fitReason("the master did not record the tenant as ready: " + fault.Message(err))}
	}
	kind := e.lastKind
	if kind == fault.Internal && v.state == master.StateUnreachable {
		kind = fault.Unavailable
	}
	failed := audit
	failed.Outcome, failed.Reason = master.OutcomeFailed, fitAuditReason(v.reason)
	if !wrote {
		// A repeat leaves the row it did not write; the master's state
		// follows the view as on any check.
		r.settle(e, v.state, v.reason)
		recorded := true
		if err := r.recordRequest(ctx, failed); err != nil {
			recorded = false
			r.log.Warn("a failed creation's request could not be recorded", "tenant", e.name,
				"kind", fault.KindOf(err).String(), "message", fault.Message(err))
		}
		return master.Tenant{}, recorded, fault.New(kind, "the tenant's database cannot be used: "+v.reason)
	}
	recorded, err := r.undo(ctx, e, failed.WithDetails(DetailUndone, "true"), drv, nt.Address, place, found)
	if err != nil {
		return master.Tenant{}, false, fault.New(kind, "the tenant was not created, and its row could not be removed ("+
			fault.Message(err)+"); it is "+string(v.state)+": "+v.reason)
	}
	return master.Tenant{}, recorded, fault.New(kind, "the tenant was not created: "+v.reason)
}

// findOrWrite returns the tenant nt names, and whether this call wrote its
// row. A new row is written as upgrading with a system entry saying the
// creation started, carrying the request's id and its entry's id; the
// request's own entry is written when the creation settles. A tenant that
// exists with the same id, type and address is a repeat: its row is
// returned. A row whose write returned an error but committed (the master
// answered late) is found by reading the master again, so it is not left
// behind unopened. The row is written by by, whom the master checks in the
// same transaction; a refusal is returned as it is. Before a new row is
// written, the tenant's database location (by drv) and its areas are
// checked to hold nothing a tenant left (CheckUnused), and what the check
// found is returned for the undoing of a creation that fails; a repeat,
// whose row exists, is not checked, since its database is its own.
func (r *Registry) findOrWrite(ctx context.Context, nt NewTenant, audit master.AuditEntry, by master.Actor, drv Driver) (master.Tenant, bool, Found, error) {
	row, err := r.cfg.Master.TenantByName(ctx, nt.Name)
	switch {
	case err == nil:
		if err := r.repeat(row, nt); err != nil {
			return master.Tenant{}, false, Found{}, err
		}
		return row, false, Found{}, nil
	case fault.KindOf(err) != fault.NotFound:
		return master.Tenant{}, false, Found{}, err
	}
	var found Found
	if nt.Restore {
		// The database the removal left is the tenant's, so it is required,
		// and found occupied keeps the undoing of a failure from discarding
		// it.
		if found, err = r.removedAt(ctx, drv, nt); err != nil {
			return master.Tenant{}, false, Found{}, err
		}
	} else {
		var areas []Area
		if r.cfg.Areas != nil {
			areas = r.cfg.Areas(nt.Name)
		}
		cctx, cancel := context.WithTimeout(ctx, r.cfg.OpenTimeout)
		found, err = CheckUnused(cctx, drv, nt.Name, nt.Address, areas)
		cancel()
		if err != nil {
			return master.Tenant{}, false, Found{}, err
		}
	}
	sealed, err := r.cfg.Keys.Seal(addressContext(nt.ID), []byte(nt.Address))
	if err != nil {
		return master.Tenant{}, false, Found{}, err
	}
	row = master.Tenant{
		ID:            nt.ID,
		Name:          nt.Name,
		Driver:        nt.Driver,
		SealedAddress: sealed,
		State:         master.StateUpgrading,
		Created:       r.cfg.Now(),
	}
	started := master.AuditEntry{
		ID:         r.cfg.NewID(),
		Time:       r.cfg.Now(),
		Method:     StartMethod,
		TenantName: nt.Name,
		Object:     "tenant/" + nt.Name,
		Outcome:    master.OutcomeDone,
		RequestID:  audit.RequestID,
		Details: map[string]string{
			DetailActor:        ActorSystem,
			DetailDatabaseType: nt.Driver,
			DetailRequestEntry: audit.ID,
		},
	}
	werr := r.cfg.Master.CreateTenant(ctx, row, started, by)
	if werr == nil {
		return row, true, found, nil
	}
	if _, refused := master.RefusalOf(werr); refused {
		// Refused before anything was written: there is no row to find.
		return master.Tenant{}, false, Found{}, werr
	}
	existing, rerr := r.cfg.Master.TenantByName(ctx, nt.Name)
	if rerr != nil {
		return master.Tenant{}, false, Found{}, werr
	}
	if fault.KindOf(werr) == fault.Conflict {
		// Another creation of the same name wrote first.
		if err := r.repeat(existing, nt); err != nil {
			return master.Tenant{}, false, Found{}, err
		}
		return existing, false, Found{}, nil
	}
	if existing.ID == nt.ID {
		// The write committed although the call failed: this call wrote it.
		return existing, true, found, nil
	}
	return master.Tenant{}, false, Found{}, werr
}

// repeat returns nil when row is the tenant nt asks for, so a creation that
// finds it is a repeat, and Conflict otherwise. The addresses are compared
// in constant time, after the stored one is opened, so a repeat with another
// address is refused instead of silently keeping the old one.
func (r *Registry) repeat(row master.Tenant, nt NewTenant) error {
	if row.ID != nt.ID || row.Driver != nt.Driver {
		return fault.New(fault.Conflict, "a tenant named "+nt.Name+" exists")
	}
	stored, err := r.cfg.Keys.Open(addressContext(row.ID), row.SealedAddress)
	if err != nil {
		return fault.New(fault.Internal, "the database address of the tenant "+nt.Name+" does not open with this key file")
	}
	defer clear(stored)
	if subtle.ConstantTimeCompare(stored, []byte(nt.Address)) != 1 {
		return fault.New(fault.Conflict, "a tenant named "+nt.Name+" exists with another database address")
	}
	return nil
}

// recordReady writes the tenant's state as ready with the request's entry,
// by by, in one master transaction, or, when the master already holds ready
// (a repeat of a finished creation), records the request alone. The caller
// holds e.op.
func (r *Registry) recordReady(ctx context.Context, e *entry, audit master.AuditEntry, by master.Actor) error {
	if e.written == master.StateReady && e.writtenReason == "" {
		return r.recordRequest(ctx, audit)
	}
	if err := r.cfg.Master.SetTenantState(ctx, e.id, master.StateReady, "", audit, by); err != nil {
		return err
	}
	e.written, e.writtenReason, e.lastWrite = master.StateReady, "", r.cfg.Now()
	return nil
}

// recordRequest writes a request's entry that goes with no change. An entry
// whose id is taken was written by the request being repeated
// (master.ErrDuplicateAuditID), so it is already recorded.
func (r *Registry) recordRequest(ctx context.Context, audit master.AuditEntry) error {
	err := r.cfg.Master.AppendAudit(ctx, audit)
	if errors.Is(err, master.ErrDuplicateAuditID) {
		return nil
	}
	return err
}

// undo removes the row a failed creation wrote, in one master transaction
// with the request's entry (outcome failed, the reason, the detail undone),
// as the server, and retires the entry. A row already gone has its request
// recorded alone. It reports whether the request's entry was written. The
// caller holds e.op. On another error the entry stays registered, as the
// master still has its row.
//
// Before the row goes, what the creation made at the tenant's location is
// removed (discard), and the entry's detail discarded says whether it was:
// the location held no tenant's database when the creation began (found),
// so nothing a tenant used is removed, and a retry of the name is not
// refused over the remains of this attempt. When an open that outlived its
// deadline still runs, the removal is left to discardLater, started once the
// row is gone; place is the location's key Create locked.
func (r *Registry) undo(ctx context.Context, e *entry, failed master.AuditEntry, drv Driver, address, place string, found Found) (bool, error) {
	done, late := r.discard(e, drv, address, found)
	failed = failed.WithDetails(DetailDiscarded, strconv.FormatBool(done))
	recorded := true
	err := r.cfg.Master.DeleteTenant(ctx, e.id, failed, master.Server())
	switch {
	case err == nil:
	case fault.KindOf(err) == fault.NotFound:
		if rerr := r.recordRequest(ctx, failed); rerr != nil {
			recorded = false
			r.log.Warn("a failed creation's request could not be recorded", "tenant", e.name,
				"kind", fault.KindOf(rerr).String(), "message", fault.Message(rerr))
		}
	default:
		// The row stays, so its database is not removed later either: it
		// is the registered tenant's while the master holds the row.
		r.log.Warn("a failed creation could not be undone", "tenant", e.name,
			"kind", fault.KindOf(err).String(), "message", fault.Message(err))
		return false, err
	}
	r.unregister(e)
	r.retireLocked(e)
	if late {
		r.discardLater(e, drv, address, place, found, failed)
	}
	return recorded, nil
}

// discard closes the store of a creation that failed, if it is open, and has
// the driver remove what the creation made at the tenant's location,
// keeping what was there when found was taken; the driver removes nothing
// that another tenant claimed or that was there before. It reports whether
// that was done (done). An open that outlived its deadline may still be
// writing there, so it is waited for, up to lateOpenWait: on a slow disk it
// ends with the write it was in. Nothing is removed while it still runs
// after that, and late says so: the caller leaves the removal to
// discardLater, which does it when that open ends. The caller holds e.op.
func (r *Registry) discard(e *entry, drv Driver, address string, found Found) (done, late bool) {
	if found.Occupied {
		return false, false
	}
	if !r.lateOpenEnded(e) {
		return false, true
	}
	if err := e.closeStore(); err != nil {
		r.log.Warn("a failed creation's database did not close cleanly", "tenant", e.name, "message", fault.Message(err))
	}
	e.view.Store(&view{state: master.StateUnreachable, reason: "the creation failed and is being undone", since: r.cfg.Now()})
	ctx, cancel := context.WithTimeout(r.ctx, r.cfg.OpenTimeout)
	defer cancel()
	if err := drv.Discard(ctx, e.id, e.name, address, found.Before); err != nil {
		r.log.Warn("a failed creation's database could not be removed", "tenant", e.name,
			"kind", fault.KindOf(err).String(), "message", fault.Message(err))
		return false, false
	}
	return true, false
}

// A creation opens a database file it has just made, which takes longer
// than opening one that exists, and on a loaded machine longer than
// Config.OpenTimeout, which is sized for a server's start and checks: a new
// SQLite file is written and synced several times as it is switched to
// write-ahead mode, and SQLite's own wait for a lock another process holds
// on it is as long as the server's open timeout, so one such wait used the
// whole of it and the creation was undone while SQLite still waited within
// its bound. The person who asked chose how long they wait (the request's
// deadline), so the open of a creation may use that time, less what the
// answer itself needs: the undoing's wait for an open that outlived its
// deadline (lateWait) and createAnswerMargin for the master's writes. It is
// never more than maxCreateOpen, so a request's deadline of hours does not
// hold one of the opening slots for hours. A request with no deadline, or
// too short a one, keeps Config.OpenTimeout.
const (
	createAnswerMargin = 5 * time.Second
	maxCreateOpen      = 2 * time.Minute
)

// createOpenBound returns the deadline of a creation's open under the
// request's ctx, or zero to keep Config.OpenTimeout (see maxCreateOpen).
func (r *Registry) createOpenBound(ctx context.Context) time.Duration {
	dl, ok := ctx.Deadline()
	if !ok {
		return 0
	}
	return max(0, min(time.Until(dl)-r.lateWait-createAnswerMargin, maxCreateOpen))
}

// lateOpenWait is how long the undoing of a failed creation waits, in the
// request, for an open that outlived its deadline: enough for a slow disk to
// finish a write, short enough that the request for a database that hangs is
// still answered.
const lateOpenWait = 5 * time.Second

// lateOpenEnded waits until no open of e that outlived its deadline is
// running, at most r.lateWait, and reports whether none is.
func (r *Registry) lateOpenEnded(e *entry) bool {
	ctx, cancel := context.WithTimeout(r.ctx, r.lateWait)
	defer cancel()
	return openEnded(ctx, e, 10*time.Millisecond)
}

// openEnded waits until no open of e that outlived its deadline is running,
// looking every interval, and reports whether none is; false when ctx ends
// first.
func openEnded(ctx context.Context, e *entry, every time.Duration) bool {
	tick := time.NewTicker(every)
	defer tick.Stop()
	for e.opening.Load() {
		select {
		case <-ctx.Done():
			return !e.opening.Load()
		case <-tick.C:
		}
	}
	return true
}

// fitAuditReason cuts a text to the length an audit entry's reason may have.
func fitAuditReason(s string) string {
	if len(s) <= master.MaxAuditReasonLength {
		return s
	}
	return fitReason(s[:master.MaxAuditReasonLength])
}

// Remove unregisters the tenant named name and removes its row and grants
// from the master, with the caller's audit entry, to which it adds the
// tenant's id (DetailTenantID), the database type and the data's location. It leaves the tenant's data where it
// is, so a mistaken removal loses no data, and says where. Its store is
// closed after the row is gone; a request holding it fails as Unavailable
// from then on. When the master has no tenant of that name, which a removal
// that committed and then failed leaves behind, any entry of that name is
// unregistered and closed too, and the answer is NotFound. by is who asks for
// the removal; the master checks it in the removal's transaction, and a
// refusal removes nothing.
func (r *Registry) Remove(ctx context.Context, name string, audit master.AuditEntry, by master.Actor) (Removed, error) {
	if err := r.enter(); err != nil {
		return Removed{}, err
	}
	defer r.wg.Done()
	if err := master.ValidateTenantName(name); err != nil {
		return Removed{}, err
	}
	if err := by.Validate(); err != nil {
		return Removed{}, err
	}
	r.listing.RLock()
	defer r.listing.RUnlock()
	defer r.names.lock(name)()
	row, err := r.cfg.Master.TenantByName(ctx, name)
	if err != nil {
		if fault.KindOf(err) == fault.NotFound {
			r.retireName(name)
		}
		return Removed{}, err
	}
	out := Removed{Driver: row.Driver}
	if drv, ok := r.cfg.Drivers[row.Driver]; ok {
		if address, err := r.cfg.Keys.Open(addressContext(row.ID), row.SealedAddress); err == nil {
			if loc, err := drv.Location(name, string(address)); err == nil {
				out.Location = loc
			}
			clear(address)
		}
	}
	// The id, so RestoreTenant finds the tenant again from this entry: its
	// database's secrets are sealed under it. Where its audit log stands,
	// so a restore refuses an older copy of its database (LogHead); a
	// tenant whose database does not answer is removed all the same, and
	// its entry keeps no head.
	details := map[string]string{DetailDatabaseType: row.Driver, DetailTenantID: row.ID}
	if st, err := r.Reader(name); err == nil {
		if h, err := r.readLogHead(ctx, row.ID, st); err == nil {
			for k, v := range h.details() {
				details[k] = v
			}
		} else {
			r.log.Warn("the removed tenant's audit log head could not be read; a restore will not check it",
				"tenant", name, "kind", fault.KindOf(err).String(), "message", fault.Message(err))
		}
	}
	if len(out.Location) <= master.MaxAuditDetailValueLength {
		details[DetailLocation] = out.Location
	}
	if err := r.cfg.Master.DeleteTenant(ctx, row.ID, withDetails(audit, details), by); err != nil {
		if fault.KindOf(err) == fault.NotFound {
			r.retireName(name)
		}
		return Removed{}, err
	}
	r.retireName(name)
	return out, nil
}

// withDetails returns a copy of audit whose details also hold add, without
// replacing a detail the caller set and without going past the bounds of an
// entry, so the master never refuses the change for a detail the registry
// added.
func withDetails(audit master.AuditEntry, add map[string]string) master.AuditEntry {
	details := make(map[string]string, len(audit.Details)+len(add))
	for k, v := range audit.Details {
		details[k] = v
	}
	for k, v := range add {
		if _, set := details[k]; !set && len(details) < master.MaxAuditDetails {
			details[k] = v
		}
	}
	audit.Details = details
	return audit
}

// keepAnchor writes nt.Anchor, the master's anchor of a restored tenant's
// log, again. The master removed it with the removal and with the row
// written now; a failure is logged and the restore goes on, since the
// sealer anchors the log anew at its next pass.
func (r *Registry) keepAnchor(ctx context.Context, nt NewTenant) {
	w, ok := r.cfg.Master.(master.AuditSealWrites)
	if !ok {
		return
	}
	a := nt.Anchor
	a.Log = nt.ID
	if err := w.SetAuditAnchor(ctx, a); err != nil {
		r.log.Warn("the restored tenant's audit anchor could not be kept again", "tenant", nt.Name,
			"kind", fault.KindOf(err).String(), "message", fault.Message(err))
	}
}
