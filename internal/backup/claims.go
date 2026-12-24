// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"bytes"
	"context"
	"errors"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/randid"
	"github.com/amrshadid/nopacs/internal/registry"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// What a restore and a reconcile read of the storages' owner records
// before they write anything of their own, and how they judge one.

// judge says whether the owner record r, as read, lets the claim take the
// storage, and returns the generation to write one past. A record that
// names another installation or tenant than the claim expects, or a
// generation past the one held, says someone took the storage over after
// the file was made (another installation it was handed to, or a restore
// since, which may still be writing to it). A record behind the one held,
// or at it but written at another time, is another copy's of the same
// installation (registry.StandingOf): the original storage a restored
// installation reaches, which the live one may still write, or a place put
// back from before the backup. So is a storage with no record where the
// database says the tenant wrote one (registry.MissingRecord): an original
// whose installation never advanced a record holds none. So is a record at a
// generation the database holds marked pending: the database was copied before
// that write was recorded done, so the one it was copied from wrote it, then
// or later. So does a record naming this installation
// whose MAC does not verify under its key file, which this
// installation did not write. Either is refused unless the claim says to
// take it over, since two installations writing one storage each hide the
// other's writes. other says the refusal is of a record, read whole,
// naming an installation that is neither the one the claim expects nor
// this one: that installation is the storage's writer now, so taking it
// over is offered only for a claim known to be stale.
func (c ownerClaim) judge(r ownerRead) (gen int64, other bool, err error) {
	gen = c.row.Generation
	from, what, again, command := c.from, c.what, c.againText(), c.commandName()
	if from == "" {
		from = c.installation
	}
	if what == "" {
		what = "the backup"
	}
	if !r.found {
		why := registry.MissingRecord(c.row)
		if why == "" || c.takeOver {
			return gen, false, nil
		}
		return 0, false, fault.New(fault.Conflict, "the storage "+c.storage+" holds no owner record, and by "+what+" "+why+
			": this is another copy of the storage, such as the original a restored installation reaches, which another copy of this "+
			"installation may still write, or a copy made without its records. Point the storage at the place it should read; only if this "+
			"is that place, and no other installation writes it, "+again)
	}
	if r.decodeErr != nil {
		if c.takeOver {
			return gen, false, nil
		}
		return 0, false, fault.Wrap(fault.Invalid, r.decodeErr, "the storage "+c.storage+"'s owner record cannot be read; "+again)
	}
	o := r.record
	forged := ""
	if o.Installation == c.installation && record.VerifyOwner(o, c.keys) != nil {
		forged = " (its MAC does not verify under this key file: this installation did not write it)"
	}
	names := "the storage " + c.storage + "'s owner record names installation " + output.Clean(o.Installation) + ", tenant " + output.Clean(o.Tenant) +
		", at owner generation " + strconv.FormatInt(o.Generation, 10) + forged + ", and " + what + " holds generation " +
		strconv.FormatInt(c.row.Generation, 10) + " for installation " + from + ", tenant " + c.tenantID
	switch {
	case c.takeOver:
	case o.Installation != from && o.Installation != c.installation:
		return 0, true, fault.New(fault.Conflict, names+": that installation took the storage over (a hand-off, or a restore of its "+
			"own) and writes it now. Leave the storage to it; only if you know its claim is stale (that installation is gone and will never "+
			"write the storage again), run "+command+" again with --take-over")
	case o.Installation == c.installation && from != c.installation && o.Tenant == c.tenantID && forged == "":
		// A load of another installation's export into this one finds a
		// record this installation wrote for the same tenant: the record
		// of an earlier load of it, almost always one stopped half way
		// after it took the storage, whose database is left beside.
		return 0, false, fault.New(fault.Conflict, names+": this installation wrote it, most likely in an import of this tenant that stopped "+
			"half way after it took the storage. Move aside the tenant's database file that import left in the data directory (or remove the "+
			"tenant, if that import finished), then "+again)
	case o.Installation != from || o.Tenant != c.tenantID || o.Generation > c.row.Generation || forged != "":
		return 0, false, fault.New(fault.Conflict, names+": another installation, or a restore made since, took it over. Stop whatever "+
			"uses it now, then "+again)
	case registry.StandingOf(o, c.row) != registry.OwnerAgrees:
		return 0, false, fault.New(fault.Conflict, names+", and it is not the record that database wrote there: this is another copy of "+
			"the storage, such as the original a restored installation reaches, which another copy of this installation may still write, or "+
			"one older than "+what+". Point the storage at the place it should read; only if this is that place, and no other "+
			"installation writes it, "+again)
	case c.row.Pending && o.Generation == c.row.Generation:
		return 0, false, fault.New(fault.Conflict, names+", whose write was not yet known done there: the record was written after "+what+
			" was made, or as it was, by the installation it was made from, which may still write the storage. Only if no other "+
			"installation writes it, "+again)
	}
	return max(gen, o.Generation), false, nil
}

// againText says how to run the command again to take the storage over.
func (c ownerClaim) againText() string {
	if c.again != "" {
		return c.again
	}
	return "run the restore again with --take-over, so this installation owns it (a restore interrupted after it took the storage " +
		"over is run again the same way)"
}

// commandName names the command: "the restore" unless the claim says.
func (c ownerClaim) commandName() string {
	if c.command != "" {
		return c.command
	}
	return "the restore"
}

// claimsOf reads the owner record of every storage of each tenant and
// judges it as takeOwner would, writing nothing, before a restore or a
// reconcile writes anything of its own (a key suspended, an owner record):
// a storage refused part way through the tenants would leave the storages
// before it taken over and the installation's keys suspended for a run
// that cannot end. It returns, by the tenants' order, the refusal of a
// record naming another installation (ownerClaim.judge's other), which
// leaves that tenant to the installation that writes it now; "" for a
// tenant whose every storage may be taken. Any other refusal, or a storage
// that cannot be read, is the error.
//
// A storage it would take silently, its record agreeing with the database's
// row or none there where the tenant wrote none, may still be written by a
// running copy of this installation, as the live storages a restore on
// another host reaches are: the record cannot tell that copy from the
// restore's own past. Unless the claim says to take it over, each such
// storage's liveness record is read, and every one of this installation
// and tenant not marked stopped, whatever its time, read again after
// aliveWatch (watchAlive); one that changed refuses the run.
//
// values answers the installation's storage settings the storages are
// opened by, and moves what a relocation not yet written changes of each S3
// storage's row (Relocation.storageMoves), so a reconcile reads its copies
// before it writes anything; nil moves none.
func claimsOf(ctx context.Context, cfg RestoreConfig, values place.Values, moves map[string]map[string]storageMove, installation string,
	tenants []openedTenant) ([]string, error) {
	opener := place.Opener{Values: values, Keys: cfg.Keys, StaleUploadAge: -1}
	out := make([]string, len(tenants))
	var watch []aliveWatched
	for i, t := range tenants {
		if err := claimOf(ctx, cfg, opener, installation, t, moves[t.row.Name], &out[i], &watch); err != nil {
			return out, prefixed(err, "backup: the tenant "+t.row.Name+" cannot be reconciled with its storages: ")
		}
	}
	return out, watchAlive(ctx, cfg, opener, installation, watch)
}

// aliveWatched is a storage a restore would take that holds a liveness
// record of this installation and tenant.
type aliveWatched struct {
	tenant openedTenant
	s      tenant.Storage
	seen   aliveSeen
}

// watchAlive waits aliveWatch once, when any storage of watch holds a
// liveness record, then reads each one's again: one whose bytes changed is
// written by a running server of this installation, and the run is refused
// as a Conflict naming the storage, the run and the times seen, before
// anything of the restore's own is written. One that did not change is a
// stopped server's, and its storage is taken as the claim allows.
func watchAlive(ctx context.Context, cfg RestoreConfig, opener place.Opener, installation string, watch []aliveWatched) error {
	if len(watch) == 0 {
		return nil
	}
	wait := cfg.seams.aliveWait
	if wait == nil {
		wait = sleepCtx
	}
	if err := wait(ctx, aliveWatch); err != nil {
		return err
	}
	for _, w := range watch {
		pt := place.TenantOf(w.tenant.row.ID, w.tenant.row.Name, w.tenant.store)
		bs, err := opener.OpenForReading(ctx, pt, w.s)
		if err != nil {
			return prefixed(err, "backup: the tenant "+w.tenant.row.Name+" cannot be reconciled with its storages: the storage "+w.s.Name+
				" cannot be opened: ")
		}
		again, err := readAlive(ctx, bs, installation, w.tenant.row.ID, cfg.Keys)
		_ = bs.Close()
		if err != nil {
			return fault.Wrap(fault.Unavailable, err, "backup: the tenant "+w.tenant.row.Name+" cannot be reconciled with its storages: the "+
				"liveness record of the storage "+w.s.Name+" cannot be read: "+fault.Message(err))
		}
		if bytes.Equal(again.raw, w.seen.raw) {
			continue
		}
		c := restoreClaim(cfg, installation, w.tenant.row.ID, w.s.Name, tenant.StorageOwner{})
		ts := func(t time.Time) string { return t.UTC().Format(time.RFC3339) }
		now := w.seen.record.Written
		if again.ok {
			now = again.record.Written
		}
		return fault.New(fault.Conflict, "backup: the tenant "+w.tenant.row.Name+" cannot be reconciled with its storages: the storage "+
			w.s.Name+" is written by a running server of this installation: its liveness record (run "+output.Clean(w.seen.record.Run)+
			", renewed at "+ts(w.seen.record.Written)+") was renewed again, at "+ts(now)+", while "+c.commandName()+" watched it for "+
			strconv.Itoa(int(aliveWatch.Seconds()))+" seconds. Taken, that server would fence its own tenant. Stop that server, or point "+
			c.commandName()+" at copies of the storages (--directory-root, --s3-endpoint, --s3-bucket); only if you know no server writes "+
			"the storage, "+c.againText()+". Nothing was written")
	}
	return nil
}

// sleepCtx waits d, or until ctx ends.
func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return fault.Wrap(fault.Unavailable, ctx.Err(), "backup: the run was stopped while it watched a storage's liveness record")
	case <-t.C:
		return nil
	}
}

// claimOf is claimsOf for one tenant, its S3 storages' rows moved as moves
// says, putting in other the refusal of a record naming another
// installation, and in watch each storage it would take that holds a
// liveness record of this installation and tenant.
func claimOf(ctx context.Context, cfg RestoreConfig, opener place.Opener, installation string, t openedTenant, moves map[string]storageMove,
	other *string, watch *[]aliveWatched) error {
	p, ok := t.store.(tenant.Pipeline)
	rs, ok2 := t.store.(tenant.Restoring)
	if !ok || !ok2 {
		return fault.New(fault.Internal, "backup: this database type cannot be reconciled")
	}
	held, err := heldOwners(ctx, rs)
	if err != nil {
		return err
	}
	storages, err := listStorages(ctx, p)
	if err != nil {
		return err
	}
	pt := place.TenantOf(t.row.ID, t.row.Name, t.store)
	for _, s := range storages {
		if mv, ok := moves[s.Name]; ok {
			s.S3.Endpoint, s.S3.Bucket = mv.endpointOr(s.S3.Endpoint), mv.bucketOr(s.S3.Bucket)
		}
		bs, err := opener.OpenForReading(ctx, pt, s)
		if err != nil {
			return prefixed(err, "the storage "+s.Name+" cannot be opened: ")
		}
		r, err := readOwner(ctx, bs, s.Name)
		if err != nil {
			_ = bs.Close()
			return err
		}
		_, isOther, err := restoreClaim(cfg, installation, t.row.ID, s.Name, held[s.Name]).judge(r)
		if err != nil {
			_ = bs.Close()
			if isOther {
				*other = fault.Message(err)
				return nil
			}
			return err
		}
		if !cfg.TakeOver {
			seen, err := readAlive(ctx, bs, installation, t.row.ID, cfg.Keys)
			if err != nil {
				_ = bs.Close()
				return fault.Wrap(fault.Unavailable, err, "the liveness record of the storage "+s.Name+" cannot be read: "+fault.Message(err))
			}
			// A record a server wrote as it stopped cleanly is taken at once:
			// no server of that run writes the storage, and one started
			// again writes a running record, which its own fence check
			// follows.
			if seen.ok && !seen.record.Stopped {
				*watch = append(*watch, aliveWatched{tenant: t, s: s, seen: seen})
			}
		}
		_ = bs.Close()
	}
	return nil
}

// fenceTenant leaves the tenant whose storage another installation writes
// fenced in the master (read only, serving no data) for why, with an audit
// entry of the restore's or the reconcile's, unless it is fenced already:
// neither takes its storages.
func fenceTenant(ctx context.Context, cfg RestoreConfig, m master.Store, row master.Tenant, why string, now time.Time) error {
	if row.State == master.StateFenced {
		return nil
	}
	user, method := restoreUser, restoreMethod
	if cfg.reconcileOnly {
		user, method = reconcileUser, reconcileMethod
	}
	reason := fitText(why, master.MaxStateReasonLength)
	e := master.AuditEntry{ID: randid.ID(), Time: now, LocalUser: user, Method: method, TenantName: row.Name,
		Object: "tenant/" + row.Name, Outcome: master.OutcomeDone,
		Reason: "the tenant left fenced, not reconciled: another installation's owner record is on one of its storages"}
	return m.SetTenantState(ctx, row.ID, master.StateFenced, reason, e, master.LocalOperator())
}

// fitText returns s cut to at most n bytes, at a character's start.
func fitText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// prefixed returns err with prefix put before its message, of its kind,
// wrapping what err wraps: wrapping err itself would repeat its message
// in the error's text (fault.Error.Error), once as the message and once
// as the cause's.
func prefixed(err error, prefix string) error {
	var e *fault.Error
	if errors.As(err, &e) {
		return fault.Wrap(e.Kind(), e.Unwrap(), prefix+e.Message())
	}
	return fault.Wrap(fault.Internal, err, prefix+fault.Message(err))
}

// endRebuilds ends every rebuild job the tenant's database holds not
// ended (tenant.Restoring.EndRebuilds) and drops the shadow of each, and
// of every rebuild ended before whose shadow is still there
// (tenant.Rebuilding.ShadowsLeft): a scratch schema still marked as
// another job's refuses the restore's rebuild, and its shadow is the whole
// catalog's UIDs and labels, left nowhere a restore does not know of.
func endRebuilds(ctx context.Context, rs tenant.Restoring, p tenant.Pipeline, now time.Time) error {
	ended, err := rs.EndRebuilds(ctx, now)
	if err != nil {
		return err
	}
	left, err := p.ShadowsLeft(ctx)
	if err != nil {
		return err
	}
	dropped := map[string]bool{}
	for _, id := range append(ended, left...) {
		if dropped[id] {
			continue
		}
		dropped[id] = true
		if err := p.DropShadow(ctx, id); err != nil {
			return prefixed(err, "the shadow of the rebuild job "+id+" cannot be removed: ")
		}
	}
	return nil
}
