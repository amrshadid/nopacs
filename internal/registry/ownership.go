// SPDX-License-Identifier: Apache-2.0

package registry

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// maxClaimTries bounds how many times a claim reads the owner record again
// after another writer changed it between its read and its write.
const maxClaimTries = 8

// OwnerClaim is one installation's claim on a storage for one tenant.
type OwnerClaim struct {
	// Installation is the id of the claiming installation and Tenant the id of
	// the tenant, as the owner record names them.
	Installation, Tenant string
	// Held is the generation the tenant's database holds for the storage: the
	// record written is one past it and one past the record found.
	// HeldWritten is the time the database recorded with it, and Pending
	// whether it holds it marked pending, with HeldPrevious the time of the
	// record the pending write replaces (StandingOf), and HeldTried the
	// times of the earlier tries of that pending write
	// (tenant.StorageOwner.Tried).
	Held         int64
	HeldWritten  time.Time
	Pending      bool
	HeldPrevious time.Time
	HeldTried    [tenant.MaxOwnerTried]time.Time
	// Keys authenticates the record written and the record found that names
	// this installation (secret.Keys).
	Keys record.OwnerKeyring
	// Judge decides whether the record found (decodeErr when it did not
	// decode) lets the claim go on; an error refuses it. Nil is the rule of
	// an installation that never takes another's storage: the record must
	// decode, name this installation and tenant, agree with Held
	// (StandingOf: at Held and written at HeldWritten, or one behind a Held
	// marked pending and written at HeldPrevious), and verify under Keys.
	Judge func(found record.Owner, decodeErr error) error
}

// ClaimOwner takes the owner record of the storage st for the claiming
// installation: it reads the record with its version (blob.ReadVersioned),
// judges it, and writes the record one generation past both it and Held with
// a conditional put (blob.Conditional.PutIf) guarded by the version read. Two
// installations that claim one storage at the same moment read the same
// version, so only one put goes through: the other is told the object
// changed, reads the winner's record, judges it again and, under the default
// rule, is refused because it names another installation. A storage that
// cannot write conditionally is refused, never claimed by a write that two
// installations could both make.
//
// A record is written only through this function, or by a writer that is also
// held to the record's version: a plain Put to the owner key is not excluded.
// It returns the record written.
func ClaimOwner(ctx context.Context, st blob.Store, c OwnerClaim, now time.Time) (record.Owner, error) {
	judge := c.Judge
	if judge == nil {
		judge = c.defaultJudge
	}
	for range maxClaimTries {
		read, err := ReadOwner(ctx, st)
		if err != nil {
			return record.Owner{}, err
		}
		gen := c.Held
		if read.Found {
			if err := judge(read.Record, read.DecodeErr); err != nil {
				return record.Owner{}, err
			}
			gen = max(gen, read.Record.Generation)
		}
		if gen >= record.MaxGeneration {
			return record.Owner{}, fault.New(fault.Invalid, "the storage's owner generation cannot grow past "+strconv.FormatInt(record.MaxGeneration, 10))
		}
		o := record.Owner{Format: record.Format, Installation: c.Installation, Tenant: c.Tenant, Generation: gen + 1, Written: now}
		err = WriteOwnerIf(ctx, st, o, c.Keys, read)
		switch {
		case err == nil:
			return o, nil
		case errors.Is(err, blob.ErrVersionChanged):
			continue
		}
		return record.Owner{}, err
	}
	return record.Owner{}, fault.New(fault.Conflict, "the storage's owner record kept changing while it was claimed")
}

// OwnerRead is a storage's owner record as read, with what a conditional
// write over it needs.
type OwnerRead struct {
	// Found is whether the storage holds a record; Record is it, when it
	// decoded, and DecodeErr why it did not.
	Found     bool
	Record    record.Owner
	DecodeErr error
	// Version is the version the record was read at (blob.NoVersion when
	// Found is false), and Versioned whether the store gave one: a store
	// that cannot (not a blob.Conditional) is read all the same, since a
	// check only reads, but is never written over (WriteOwnerIf).
	Version   blob.Version
	Versioned bool
}

// ReadOwner reads the owner record of st with its version. A record that
// does not decode is Found with DecodeErr; a record cannot be read is an
// error.
func ReadOwner(ctx context.Context, st blob.Store) (OwnerRead, error) {
	if _, ok := st.(blob.Conditional); !ok {
		rc, err := st.Read(ctx, layout.OwnerKey, 0, -1)
		if fault.KindOf(err) == fault.NotFound {
			return OwnerRead{}, nil
		}
		if err != nil {
			return OwnerRead{}, err
		}
		o, derr := record.DecodeOwner(rc)
		_ = rc.Close()
		return OwnerRead{Found: true, Record: o, DecodeErr: derr}, nil
	}
	b, v, err := blob.ReadVersioned(ctx, st, layout.OwnerKey)
	if fault.KindOf(err) == fault.Invalid {
		// An object over blob.MaxConditionalBytes is no owner record any
		// installation writes: it is a record that does not decode, which
		// fences and refuses a take, and never a read that failed and so
		// let a check pass.
		return OwnerRead{Found: true, DecodeErr: err}, nil
	}
	if err != nil {
		return OwnerRead{}, err
	}
	if v == blob.NoVersion {
		return OwnerRead{Versioned: true}, nil
	}
	o, derr := record.DecodeOwner(bytes.NewReader(b))
	return OwnerRead{Found: true, Record: o, DecodeErr: derr, Version: v, Versioned: true}, nil
}

// WriteOwnerIf writes o, authenticated under keys, as the owner record of st
// only if the record is still the version read (expect, from ReadOwner). A
// store that cannot write conditionally is refused as Invalid, never written
// over with a plain put: two installations could both do that. A record
// changed since it was read is a Precondition error with
// blob.ErrVersionChanged in its chain, naming the installation and generation
// the record now says, and nothing is written.
func WriteOwnerIf(ctx context.Context, st blob.Store, o record.Owner, keys record.OwnerKeyring, read OwnerRead) error {
	cs, ok := st.(blob.Conditional)
	if !ok || !read.Versioned {
		return fault.New(fault.Invalid, "the storage cannot write its owner record conditionally, so this installation cannot be told to own it")
	}
	o.Format = record.Format
	b, err := record.EncodeOwner(o, keys)
	if err != nil {
		return fault.Wrap(fault.Internal, err, "the owner record cannot be made")
	}
	_, err = cs.PutIf(ctx, layout.OwnerKey, bytes.NewReader(b), read.Version)
	if !errors.Is(err, blob.ErrVersionChanged) {
		return err
	}
	now, rerr := ReadOwner(ctx, st)
	switch {
	case rerr != nil || !now.Found || now.DecodeErr != nil:
		return fault.Wrap(fault.Precondition, err, "another writer changed the storage's owner record since it was read; ownership was not taken")
	}
	return fault.Wrap(fault.Precondition, err, "another writer took the storage's owner record since it was read: it now names installation "+
		now.Record.Installation+" at generation "+strconv.FormatInt(now.Record.Generation, 10)+"; ownership was not taken")
}

// OwnerStanding is how an owner record naming this installation and the
// tenant stands against the owner generation the tenant's database holds
// for its storage (StandingOf).
type OwnerStanding int

// How a record stands against the generation held.
const (
	// OwnerAgrees is a record this installation left there: at the
	// generation held and written at the time the database recorded (or,
	// while it is pending, at the time of one of its earlier tries), or
	// one generation behind a generation held marked pending and written at
	// the time kept beside the mark, which only a writer stopped between its
	// database write and its record's write leaves.
	OwnerAgrees OwnerStanding = iota
	// OwnerPast is a record past the generation held: a restore or an
	// import took the storage over since.
	OwnerPast
	// OwnerBehind is any other record behind the generation held: this
	// installation moved past it elsewhere, as on the original storage a
	// restored installation reaches, which another copy of this
	// installation may still write.
	OwnerBehind
	// OwnerElsewhere is a record at the generation held written at another
	// time than the database recorded: another copy of this installation
	// wrote that generation, as when the live installation advanced the
	// original once after the backup, and a restore took the copy to the
	// same generation.
	OwnerElsewhere
)

// StandingOf says how the record found, naming this installation and the
// tenant, stands against held, the database's row for the storage. Every
// writer of a record writes it and the row with one time, at microseconds,
// which both databases keep, so a record at the generation held written at
// another time is another writer's. The same holds one generation behind a
// pending one: the mark keeps the time of the record its write was to
// replace, so the original storage, left at that generation by another copy
// of this installation, is not taken for it.
func StandingOf(found record.Owner, held tenant.StorageOwner) OwnerStanding {
	switch {
	case found.Generation > held.Generation:
		return OwnerPast
	case found.Generation == held.Generation:
		if !sameTime(found.Written, held.Written) && !triedAt(found.Written, held) {
			return OwnerElsewhere
		}
		return OwnerAgrees
	case held.Pending && found.Generation == held.Generation-1 && !held.Previous.IsZero() && sameTime(found.Written, held.Previous):
		return OwnerAgrees
	}
	return OwnerBehind
}

// triedAt says whether held is a write left pending whose earlier tries of
// the same generation (tenant.StorageOwner.Tried) include one written at t:
// a try whose answer was lost and that landed after the next was tried.
func triedAt(t time.Time, held tenant.StorageOwner) bool {
	return held.Pending && slices.ContainsFunc(held.Tried[:], func(x time.Time) bool { return !x.IsZero() && sameTime(t, x) })
}

// sameTime says whether two times are one at microseconds, which both
// databases keep.
func sameTime(a, b time.Time) bool {
	return a.UTC().Truncate(time.Microsecond).Equal(b.UTC().Truncate(time.Microsecond))
}

// defaultJudge is the rule of a claim that takes no other installation's
// storage.
func (c OwnerClaim) defaultJudge(o record.Owner, decodeErr error) error {
	switch {
	case decodeErr != nil:
		return fault.Wrap(fault.Precondition, decodeErr, "the owner record on the storage is not one this installation writes")
	case o.Installation != c.Installation:
		return fault.New(fault.Precondition, "the owner record on the storage names another installation")
	case o.Tenant != c.Tenant:
		return fault.New(fault.Precondition, "the owner record on the storage names another tenant")
	}
	switch StandingOf(o, tenant.StorageOwner{Generation: c.Held, Written: c.HeldWritten, Pending: c.Pending, Previous: c.HeldPrevious, Tried: c.HeldTried}) {
	case OwnerPast:
		return fault.New(fault.Precondition, "the owner record on the storage is at generation "+strconv.FormatInt(o.Generation, 10)+
			", past the "+strconv.FormatInt(c.Held, 10)+" this tenant's database holds")
	case OwnerBehind:
		return fault.New(fault.Precondition, "the owner record on the storage is at generation "+strconv.FormatInt(o.Generation, 10)+
			", behind the "+strconv.FormatInt(c.Held, 10)+" this tenant's database holds, and is not the record a pending write of it was to replace")
	case OwnerElsewhere:
		return fault.New(fault.Precondition, "the owner record on the storage is at the generation this tenant's database holds, written at "+
			"another time: another copy of this installation wrote it")
	}
	if err := record.VerifyOwner(o, c.Keys); err != nil {
		if errors.Is(err, record.ErrUnauthenticated) {
			return fault.Wrap(fault.Precondition, err, "the owner record on the storage names this installation but was not written by it")
		}
		return fault.Wrap(fault.Internal, err, "the owner record on the storage cannot be checked")
	}
	return nil
}

// MissingRecord says why a storage that holds no owner record is not the
// place the database's row describes, as words to follow "holds no owner
// record, and ", or "" when none there is what this installation left: the
// tenant never wrote one there (no generation held), or its first record's
// write is still pending (a read-only storage, an S3 error). A write that
// found a record kept its time, and replaces that record in one step, so none
// there is another place or a record someone removed.
func MissingRecord(row tenant.StorageOwner) string {
	switch {
	case row.Generation == 0, row.Pending && row.Previous.IsZero():
		return ""
	case row.Pending && row.Previous.Equal(tenant.OwnerPreviousUnknown):
		return "an earlier version left this tenant's write of generation " + strconv.FormatInt(row.Generation, 10) +
			" there unfinished, without keeping whether a record was there before it"
	case row.Pending:
		return "this tenant wrote one at generation " + strconv.FormatInt(row.Generation-1, 10)
	}
	return "this tenant wrote one at generation " + strconv.FormatInt(row.Generation, 10)
}
