// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/registry"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// One writer per storage. Two installations writing one storage would each
// hold only their own in-process locks, and each would hide the other's
// writes. The owner record on each storage (record.Owner) names the
// installation, the tenant and a generation; an import and a restore write
// it one generation further before the tenant opens, an export before its
// snapshot and a reclaim before the tenant is writable again (Advance). A running server reads
// it when a tenant starts, on each check of its tenants, and before each
// purge, relabel and replace step; a record that names another
// installation or tenant, a later generation than the tenant's database
// holds, or that names this installation without a MAC its key file makes,
// fences the tenant (read only). The check is between writes, not a lock,
// so two servers started within one check of each other could both write
// until the next; taking the record is a lock: each write of it is held to
// the version read (registry.WriteOwnerIf), so two installations that take
// one storage at once cannot both succeed.

// OwnerCheck reads and judges the owner records of a tenant's storages for
// a running server.
type OwnerCheck struct {
	// Installation is this installation's id.
	Installation string
	// Keys is the installation key file, which checks a record's MAC.
	Keys *secret.Keys
	// Opener opens a tenant's storages: for reading, and to write an owner
	// record taken one generation further. A server gives it its record of
	// cleaned storages (place.Opener.Cleanups).
	Opener place.Opener
}

// ownerFinding is what one storage's owner record says.
type ownerFinding struct {
	storage string
	// row is the storage's row, to open it again for writing.
	row tenant.Storage
	// found is whether the storage holds a record.
	found bool
	// pending is whether the database holds its generation marked pending
	// (tenant.StorageOwner.Pending): an advance recorded it and its record's
	// write is not yet known done.
	pending bool
	// written is the time the database holds with its generation.
	written time.Time
	// foreign is why the record does not let this installation write at
	// the generation held: "" when it does.
	foreign string
	// retake is whether the storage may still be the tenant's own place, so
	// its reason ends with how to take it back (why).
	retake bool
	// record is the record read, when it could be.
	record record.Owner
	// read is the record with its version, for a conditional write over it.
	read registry.OwnerRead
}

// inspect reads every storage's owner record of the tenant whose id is id
// and judges each against the generations its database holds. An error is
// a storage that could not be opened or read.
//
// The records are read first and the database's generations after. An
// advance (Advance) writes the database's generation before the record, so
// a record read here is at or below the generation read after it, even
// when an export's or a reclaim's advance runs beside this check (the
// registry's fence check runs every 30 s, under its own lock, not the
// export's). Read the other way round, an advance landing between the two
// reads would show a record one generation past the database, and fence a
// tenant this installation is exporting, as if another had taken it over.
//
// A pass that finds a record not letting this installation write is made
// again (settled): an advance that wrote its record and recorded the write
// between the two reads left a record the first read missed or read at the
// generation before, and the mark cleared only after the record was
// written, so the pass again sees the record the advance wrote, unless
// someone removed it or it is not this tenant's place.
func (c OwnerCheck) inspect(ctx context.Context, id, name string, st tenant.Store) ([]ownerFinding, map[string]int64, error) {
	ps, err := c.settled(ctx, id, name, st)
	if err != nil {
		return nil, nil, err
	}
	for _, e := range ps.errs {
		if e != nil {
			return nil, nil, e
		}
	}
	generations := map[string]int64{}
	for n, o := range ps.held {
		generations[n] = o.Generation
	}
	return ps.findings, generations, nil
}

// ownerRereads bounds how many times a pass over the owner records is made
// again while one of them does not let this installation write.
const ownerRereads = 3

// ownerPass is one pass over a tenant's owner records, in the order every
// pass keeps: its storages listed, each storage's record read, then the
// database's rows, and each record judged against its storage's row.
type ownerPass struct {
	storages []tenant.Storage
	// errs is, by storage, why its record could not be read; nil when it
	// was, and findings[i] is then its judgment.
	errs     []error
	findings []ownerFinding
	held     map[string]tenant.StorageOwner
}

// foreign reports whether a record read in the pass does not let this
// installation write.
func (p ownerPass) foreign() bool {
	for i, f := range p.findings {
		if p.errs[i] == nil && f.foreign != "" {
			return true
		}
	}
	return false
}

// settled makes passes over the tenant's owner records until one finds
// every record readable lets this installation write, at most ownerRereads
// times more than once, and returns the last. Anything another writer of
// this installation does beside a pass (an export's or a reclaim's advance
// finishing between a record's read and the database's, a storage switch
// swapping two places and their rows between the listing and the reads)
// can make one pass see a record missing, behind, or at another place;
// each pass lists the storages again and reads in the same order, so the
// pass after it sees the writer's finished work, while a record that truly
// does not let this installation write is found by every pass. A storage
// that cannot be read ends the passes: there is nothing to settle.
func (c OwnerCheck) settled(ctx context.Context, id, name string, st tenant.Store) (ownerPass, error) {
	var ps ownerPass
	var err error
	for try := 0; try <= ownerRereads; try++ {
		if ps, err = c.pass(ctx, id, name, st); err != nil {
			return ps, err
		}
		if slices.ContainsFunc(ps.errs, func(e error) bool { return e != nil }) || !ps.foreign() {
			break
		}
	}
	return ps, nil
}

// pass makes one pass over the tenant's owner records (ownerPass). The
// records are read before the database's rows: an advance writes the row
// first, so a record read is at or below the row read after it. An error
// is the database's, or a record that cannot be checked.
func (c OwnerCheck) pass(ctx context.Context, id, name string, st tenant.Store) (ownerPass, error) {
	var ps ownerPass
	p, ok := st.(tenant.Pipeline)
	rs, ok2 := st.(tenant.Restoring)
	if !ok || !ok2 {
		return ps, fault.New(fault.Internal, "backup: this database type keeps no owner generations")
	}
	storages, err := listStorages(ctx, p)
	if err != nil {
		return ps, err
	}
	pt := place.TenantOf(id, name, st)
	ps.storages = storages
	ps.errs = make([]error, len(storages))
	read := make([]ownerRead, len(storages))
	for i, s := range storages {
		bs, err := c.Opener.OpenForReading(ctx, pt, s)
		if err != nil {
			ps.errs[i] = fault.Wrap(fault.Unavailable, err, "the storage "+s.Name+" cannot be opened: "+fault.Message(err))
			continue
		}
		read[i], ps.errs[i] = readOwner(ctx, bs, s.Name)
		_ = bs.Close()
	}
	if ps.held, err = heldOwners(ctx, rs); err != nil {
		return ps, err
	}
	ps.findings = make([]ownerFinding, len(storages))
	for i, s := range storages {
		ps.findings[i] = ownerFinding{storage: s.Name, row: s}
		if ps.errs[i] != nil {
			continue
		}
		f, err := c.judge(read[i], id, s.Name, ps.held[s.Name])
		if err != nil {
			return ps, err
		}
		f.row = s
		ps.findings[i] = f
	}
	return ps, nil
}

// heldOwners returns the row the tenant's database holds for each
// storage's owner record, by storage name.
func heldOwners(ctx context.Context, rs tenant.Restoring) (map[string]tenant.StorageOwner, error) {
	held, err := rs.StorageOwners(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]tenant.StorageOwner{}
	for _, o := range held {
		out[o.Storage] = o
	}
	return out, nil
}

// ownerRead is one storage's owner record as read, before it is judged.
type ownerRead struct {
	// found is whether the storage holds a record.
	found bool
	// record is the record, when it decoded; decodeErr why it did not.
	record    record.Owner
	decodeErr error
	// read is the record with the version it was read at, which a write
	// over it is guarded by (registry.WriteOwnerIf).
	read registry.OwnerRead
}

// readOwner reads one storage's owner record.
func readOwner(ctx context.Context, bs blob.Store, storage string) (ownerRead, error) {
	r, err := registry.ReadOwner(ctx, bs)
	if err != nil {
		return ownerRead{}, fault.Wrap(fault.Unavailable, err, "the owner record of the storage "+storage+" cannot be read: "+fault.Message(err))
	}
	return ownerRead{found: r.Found, record: r.Record, decodeErr: r.DecodeErr, read: r}, nil
}

// judge says whether one storage's owner record, as read, lets this
// installation write the tenant at the generation of row, the database's
// row for the storage (its generation, the time it recorded, its pending
// mark).
func (c OwnerCheck) judge(r ownerRead, tenantID, storage string, row tenant.StorageOwner) (ownerFinding, error) {
	held, pending := row.Generation, row.Pending
	f := ownerFinding{storage: storage, read: r.read, pending: pending, written: row.Written}
	if !r.found {
		// A tenant whose database holds a generation wrote a record on this
		// storage: none there means it is not the storage the tenant took
		// over (a copy, or a path pointed elsewhere), or the record was
		// removed. Served as its own, the tenant would write beside another
		// installation's archive with nothing to stop it, so it is fenced,
		// as a reclaim already refuses it. Not while the generation is
		// marked pending over no record: an advance recorded it and its first
		// record's write failed (a read-only storage, an S3 error), so no
		// record is what this installation left, and its next advance writes
		// it. An advance that found a record kept its time, and its write
		// replaces the record in one step, so none there is another place.
		if why := registry.MissingRecord(row); why != "" {
			f.foreign = "the storage " + storage + " holds no owner record, and " + why + ": it is not the storage the tenant took over, or " +
				"someone removed the record"
			f.retake = true
		}
		return f, nil
	}
	o := r.record
	f.found = true
	prefix := "the storage " + storage + "'s owner record "
	standing := registry.StandingOf(o, row)
	// A record naming this installation and tenant that was not written
	// under its key file is said so first: its generation and time are
	// whatever its writer put there.
	unverified := false
	if r.decodeErr == nil && o.Installation == c.Installation && o.Tenant == tenantID && standing != registry.OwnerPast {
		if err := record.VerifyOwner(o, c.Keys); err != nil {
			if !errors.Is(err, record.ErrUnauthenticated) {
				return f, fault.Wrap(fault.Internal, err, "the owner record cannot be checked")
			}
			unverified = true
		}
	}
	switch {
	case r.decodeErr != nil:
		f.foreign = prefix + "is not one this installation writes"
		return f, nil
	case o.Installation != c.Installation:
		f.foreign = prefix + "names installation " + output.Clean(o.Installation) + " at generation " + strconv.FormatInt(o.Generation, 10) +
			": that installation took the storage over"
	case o.Tenant != tenantID:
		f.foreign = prefix + "names another tenant, " + output.Clean(o.Tenant)
	case standing == registry.OwnerPast:
		f.foreign = prefix + "is at generation " + strconv.FormatInt(o.Generation, 10) + ", past the " + strconv.FormatInt(held, 10) +
			" this tenant's database holds: a restore or an import since took the storage over"
	case unverified:
		f.foreign = prefix + "names this installation but its MAC does not verify under this key file: this installation did not write it"
	case standing == registry.OwnerBehind:
		// Only an advance interrupted between its database write and its
		// record's write leaves a record behind the database: the one its
		// write was to replace, whose time is kept beside the pending mark.
		// Any other record
		// behind names this installation at a generation it has moved past
		// elsewhere: most often a restore that took a copy of the storage one
		// generation further now reaches the original, which the live
		// installation still writes at the generation the backup held.
		// Served as its own, the tenant would write beside that installation
		// with nothing to stop it.
		f.foreign, f.retake = behindReason(storage, o, row), true
	case standing == registry.OwnerElsewhere:
		// The same generation written at another time: the live
		// installation advanced the original once after the backup, and the
		// restore took its copy to that same generation.
		f.foreign, f.retake = elsewhereReason(storage, o, row), true
	}
	f.record = o
	return f, nil
}

// takeBack says how a registered tenant gets such a storage back: the
// reconcile writes the owner records and leaves the fence, which only the
// reclaim lifts. It is no advice for a removed tenant, which neither command
// reaches while every other tenant's storages would be taken (Survey).
const takeBack = "; only if this is the place it must write, and no other installation writes it, backup restore --reconcile-only " +
	"--take-over takes it back, and nopacs tenant reclaim then lifts the fence"

// why is the reason a registered tenant may not write the storage, with how
// to take it back where that may be right; "" when it may.
func (f ownerFinding) why() string {
	if f.retake {
		return f.foreign + takeBack
	}
	return f.foreign
}

// behindReason is the reason a tenant is fenced for the owner record o of
// the storage, behind the generation of row, the database's.
func behindReason(storage string, o record.Owner, row tenant.StorageOwner) string {
	found, held := o.Generation, row.Generation
	why := "and no write of generation " + strconv.FormatInt(held, 10) + " is pending"
	switch {
	case row.Pending && row.Previous.Equal(tenant.OwnerPreviousUnknown):
		return "the storage " + storage + "'s owner record is at generation " + strconv.FormatInt(found, 10) + ", behind the " +
			strconv.FormatInt(held, 10) + " this tenant's database holds, whose write an earlier version left unfinished without keeping " +
			"which record it was to replace: this may be the place the tenant took over, or the original storage a restored installation " +
			"reaches, which another copy of this installation may still write"
	case row.Pending && found < held-1:
		why = "more than the one generation an advance stopped before its record's write leaves"
	case row.Pending:
		why = "and it is not the record the stopped write of generation " + strconv.FormatInt(held, 10) + " was to replace"
	}
	return "the storage " + storage + "'s owner record is at generation " + strconv.FormatInt(found, 10) + ", behind the " +
		strconv.FormatInt(held, 10) + " this tenant's database holds, " + why + ": this is not the place the tenant took over (a " +
		"restored installation that reaches the original storage, which another copy of this installation may still write), or an " +
		"older record was put back. Point the storage at the place the tenant took over"
}

// elsewhereReason is the reason a tenant is fenced for the owner record o
// of the storage at the generation of row, the database's, written at
// another time than row says.
func elsewhereReason(storage string, o record.Owner, row tenant.StorageOwner) string {
	ts := func(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }
	return "the storage " + storage + "'s owner record is at generation " + strconv.FormatInt(o.Generation, 10) + ", the generation this " +
		"tenant's database holds, but was written at " + ts(o.Written) + ", not at the " + ts(row.Written) + " the database recorded: " +
		"another copy of this installation wrote it, so this is not the place the tenant took over (a restored installation that " +
		"reaches the original storage, which another copy of this installation may still write). Point the storage at the place the " +
		"tenant took over"
}

// Fence implements the registry's fence check: the reason the tenant is
// fenced, naming the first storage whose owner record does not let this
// installation write it, or "" when none.
func (c OwnerCheck) Fence(ctx context.Context, id, name string, st tenant.Store) (string, error) {
	found, _, err := c.inspect(ctx, id, name, st)
	if err != nil {
		return "", err
	}
	for _, f := range found {
		if f.foreign != "" {
			return f.why(), nil
		}
	}
	return "", nil
}

// Reclaimable returns nil when a hand-off of the tenant may be undone: every
// storage's owner record still names this installation, this tenant and
// the generation its database holds, and verifies (or, for a storage this
// tenant never wrote a record on, there is still none). A record one
// generation behind the database is accepted too while the database holds
// its generation marked pending: it is what an Advance that recorded the
// next generation in the database and then failed to write the record
// leaves. Without the mark the database recorded that write done, so a
// record behind it is another place's, such as the original storage a
// restored installation reaches, which another copy of this installation
// may still write. No record is accepted while the database holds its
// generation marked pending, which such an Advance leaves on a storage that
// had none. Any other is a Precondition error naming the
// storage: an import, or a restore, has taken it over. A storage that
// cannot be read is Unavailable.
func (c OwnerCheck) Reclaimable(ctx context.Context, id, name string, st tenant.Store) error {
	found, held, err := c.inspect(ctx, id, name, st)
	if err != nil {
		return err
	}
	return reclaimable(found, held)
}

// reclaimable is Reclaimable's judgment of what inspect found.
func reclaimable(found []ownerFinding, held map[string]int64) error {
	for _, f := range found {
		if why := notReclaimable(f, held[f.storage]); why != "" {
			return fault.New(fault.Precondition, why+"; the tenant is not taken back")
		}
	}
	return nil
}

// notReclaimable says why one storage's owner record, as inspect found it,
// does not let the tenant be taken back at the generation gen its database
// holds, or "" when it does.
func notReclaimable(f ownerFinding, gen int64) string {
	switch {
	case f.foreign != "":
		return f.why()
	case !f.found && gen > 0 && !f.pending:
		return "the storage " + f.storage + " holds no owner record, and this tenant wrote one at generation " +
			strconv.FormatInt(gen, 10) + ": someone removed it"
	case f.found && f.record.Generation != gen && f.record.Generation != gen-1:
		return "the storage " + f.storage + "'s owner record is at generation " + strconv.FormatInt(f.record.Generation, 10) +
			", not the " + strconv.FormatInt(gen, 10) + " this tenant holds"
	}
	return ""
}

// StorageSurvey is what Survey found on one storage of a tenant.
type StorageSurvey struct {
	// Storage is the storage's name.
	Storage string
	// Answers is whether the storage opened and its owner record could be
	// read.
	Answers bool
	// Problem is why the storage stops the tenant from being taken back
	// (Reclaim's rule): it does not answer, or its owner record names
	// another installation, tenant or generation. "" when it does not.
	Problem string
	// Generation is the generation of the owner record found; 0 for none.
	Generation int64
}

// Survey reads the owner record of each of the tenant's storages, as
// Reclaim does, and says of each whether it answered and what, by
// Reclaim's rule, would stop the tenant being taken back, without
// stopping at the first: a person deciding a restore sees every storage.
// It writes nothing. Its passes are made again as inspect's are (settled),
// so an export or a reclaim landing beside it does not show a storage as
// stopping the tenant. An error is the tenant's database not answering.
func (c OwnerCheck) Survey(ctx context.Context, id, name string, st tenant.Store) ([]StorageSurvey, error) {
	ps, err := c.settled(ctx, id, name, st)
	if err != nil {
		return nil, err
	}
	out := make([]StorageSurvey, len(ps.storages))
	for i, s := range ps.storages {
		out[i].Storage = s.Name
		if ps.errs[i] != nil {
			out[i].Problem = fault.Message(ps.errs[i])
			continue
		}
		f := ps.findings[i]
		out[i].Answers = true
		if f.found {
			out[i].Generation = f.record.Generation
		}
		f.retake = false // The tenant is a removed one (takeBack).
		out[i].Problem = notReclaimable(f, ps.held[s.Name].Generation)
	}
	return out, nil
}

// Advance takes every storage's owner record of the tenant one generation
// past both the record found and the generation its database holds,
// naming this installation and signed with its key file, and returns the
// generations written. An export calls it before its snapshot, so the
// export holds the newest generation and no storage is left without a
// record; a reclaim calls it before the tenant is writable again, so any
// export made before meets a later generation than it holds and its import
// is refused (takeOwner) unless the operator takes the storage over. A
// record that does not let this installation write (OwnerCheck.Fence) is a
// Precondition error, and nothing is written.
//
// The database is written before the record, marked pending
// (tenant.Restoring.SetStorageOwnerPending), and the mark is cleared once
// the record is written; the time of the record found is kept beside the
// mark, so only that record is accepted behind it. A failure between the
// two leaves the record one generation behind, at the generation the last
// whole advance wrote, still past every export made before that advance,
// which Fence and Reclaimable accept while the mark is held; or, on a
// storage that held none, no record, which they accept only while the mark
// is held, so the tenant stays writable and the next Advance writes it.
//
// The next Advance over a generation marked pending whose record is not
// there writes that generation, not one past it, with the time first
// written. No export holds it, since the database moved on without the
// record; a record taken one further would leave two generations between
// the record and the database at a second failure, which the check
// refuses; and a stopped write that lands late (a request whose answer was
// lost) is then the very record the database describes, not one that
// fences the tenant. Writing the record before the database would leave a
// record past the database, which fences the tenant.
func (c OwnerCheck) Advance(ctx context.Context, id, name string, st tenant.Store) ([]Owner, error) {
	found, held, err := c.inspect(ctx, id, name, st)
	if err != nil {
		return nil, err
	}
	return c.advance(ctx, id, name, st, found, held)
}

// Reclaim is Reclaimable, then Advance on what it read: the owner records
// a hand-off no import followed left, taken one generation further before
// the tenant is writable again.
func (c OwnerCheck) Reclaim(ctx context.Context, id, name string, st tenant.Store) ([]Owner, error) {
	found, held, err := c.inspect(ctx, id, name, st)
	if err != nil {
		return nil, err
	}
	if err := reclaimable(found, held); err != nil {
		return nil, err
	}
	return c.advance(ctx, id, name, st, found, held)
}

// advanced returns the generation an advance writes on the storage of f,
// whose generation held its database holds, and the time it writes it with:
// the generation held and its own time when the database holds it marked
// pending and the storage does not hold its record (Advance), and otherwise
// one past both the record found and the generation held, now.
func advanced(f ownerFinding, held int64, now time.Time) (int64, time.Time, error) {
	if f.pending && (!f.found || f.record.Generation < held) {
		return held, f.written, nil
	}
	gen := held
	if f.found {
		gen = max(gen, f.record.Generation)
	}
	gen, err := nextGeneration(f.storage, gen)
	return gen, now, err
}

// advance is Advance on what inspect found.
func (c OwnerCheck) advance(ctx context.Context, id, name string, st tenant.Store, found []ownerFinding, held map[string]int64) ([]Owner, error) {
	for _, f := range found {
		if f.foreign != "" {
			return nil, fault.New(fault.Precondition, f.why()+"; its owner record is not taken further")
		}
	}
	rs, ok := st.(tenant.Restoring)
	if !ok {
		return nil, fault.New(fault.Internal, "backup: this database type keeps no owner generations")
	}
	pt := place.TenantOf(id, name, st)
	out := make([]Owner, 0, len(found))
	for _, f := range found {
		gen, now, err := advanced(f, held[f.storage], time.Now().UTC().Truncate(time.Microsecond))
		if err != nil {
			return out, err
		}
		if err := rs.SetStorageOwnerPending(ctx, f.storage, gen, now, f.record.Written); err != nil {
			return out, err
		}
		// A store the server opened earlier may still be open on the
		// storage with a Put in flight, which a cleanup of the temporary
		// directory would remove. With the server's record of cleaned
		// storages, Open removes what a crash left only at the first open
		// of the process, before any Put there, and opens beside
		// otherwise; without one, the open is beside.
		open := c.Opener.OpenBeside
		if c.Opener.Cleanups != nil {
			open = c.Opener.Open
		}
		bs, err := open(ctx, pt, f.row)
		if err != nil {
			return out, fault.Wrap(fault.Unavailable, err, "the storage "+f.storage+" cannot be opened: "+fault.Message(err))
		}
		err = registry.WriteOwnerIf(ctx, bs, record.Owner{Format: record.Format, Installation: c.Installation, Tenant: id, Generation: gen,
			Written: now}, c.Keys, f.read)
		_ = bs.Close()
		if err != nil {
			return out, fault.Wrap(fault.KindOf(err), err, "the storage "+f.storage+"'s owner record cannot be written: "+fault.Message(err))
		}
		// The record is written: a storage that loses it from here on is
		// fenced (judge).
		if err := rs.SetStorageOwner(ctx, f.storage, gen, now); err != nil {
			return out, err
		}
		out = append(out, Owner{Storage: f.storage, Generation: gen})
	}
	return out, nil
}
