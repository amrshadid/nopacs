// SPDX-License-Identifier: Apache-2.0

package storageswitch

import (
	"context"
	"errors"
	"strconv"

	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/registry"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// takeOwner takes the owner record on the replica's place one generation
// past both the record found there and the generation the database holds
// for the replica's name, naming this installation and the tenant, signed
// with the owner keys: the swap moves that generation with the place to the
// primary's name, so the place every write goes to after it holds a record
// the database agrees with, and a server's check of its owner records does
// not fence the tenant. The database is written before the record, as every
// advance of a record is, marked pending (tenant.Restoring.
// SetStorageOwnerPending) until the record's write is recorded: a failure
// between the two leaves the record one generation behind, or none on a
// place that had none, which a check accepts while the mark is held, never
// a record past the database.
//
// A record on the place that names another installation or tenant, holds a
// later generation than the database, or names this installation without a
// MAC its keys make is not taken over: the place belongs to someone else.
func (s *Switcher) takeOwner(ctx context.Context, replica tenant.Storage) error {
	owners, err := s.cfg.DB.StorageOwners(ctx)
	if err != nil {
		return err
	}
	var row tenant.StorageOwner
	for _, o := range owners {
		if o.Storage == replica.Name {
			row = o
		}
	}
	held, pending := row.Generation, row.Pending
	bs, err := s.cfg.OpenPlace(ctx, replica)
	if err != nil {
		return err
	}
	defer func() { _ = bs.Close() }()
	gen := held
	read, err := registry.ReadOwner(ctx, bs)
	if err != nil {
		return err
	}
	if read.Found {
		if err := s.judgeOwner(read.Record, read.DecodeErr, row); err != nil {
			return err
		}
		gen = max(gen, read.Record.Generation)
	} else if why := registry.MissingRecord(row); why != "" {
		// None there is another place, or the record was removed, as a
		// server's check of its owner records fences.
		return fault.New(fault.Precondition, "the replica's place holds no owner record, and "+why+
			": it is not the place the tenant took over, or someone removed the record")
	}
	// A generation held marked pending whose record is not on the place is
	// one an earlier take left before its write: that generation is written
	// now with its own time, not one past it, so a second failure still
	// leaves the record only one generation behind, and the first write
	// landing late is the record the database describes.
	now := s.now()
	if pending && (!read.Found || read.Record.Generation < held) {
		now = row.Written
	} else {
		if gen >= record.MaxGeneration {
			return fault.New(fault.Invalid, "the replica's owner generation cannot grow past "+strconv.FormatInt(record.MaxGeneration, 10))
		}
		gen++
	}
	if err := s.cfg.DB.SetStorageOwnerPending(ctx, replica.Name, gen, now, read.Record.Written); err != nil {
		return err
	}
	// Conditional on the record read: an installation that took the place
	// between the read and this write is named in the refusal, and nothing
	// is overwritten.
	if err := registry.WriteOwnerIf(ctx, bs, record.Owner{Installation: s.cfg.Installation, Tenant: s.cfg.Tenant.ID, Generation: gen,
		Written: now}, s.cfg.OwnerKeys, read); err != nil {
		return err
	}
	return s.cfg.DB.SetStorageOwner(ctx, replica.Name, gen, now)
}

// judgeOwner returns an error unless the record o found on the replica's
// place (decodeErr when it did not decode) lets this installation write
// the tenant there at the generation of row, the database's row for the
// replica (registry.StandingOf). A record behind the generation held is
// accepted only while the row is marked pending and only when it is the
// record the pending write was to replace: only a take of the place stopped between its database write and its
// record's write leaves one. Any other, and a record at the generation held
// written at another time than the row says, was left by another copy of
// this installation, as on the original place a restored installation
// reaches, which that copy may still write.
func (s *Switcher) judgeOwner(o record.Owner, decodeErr error, row tenant.StorageOwner) error {
	held := row.Generation
	switch {
	case decodeErr != nil:
		return fault.Wrap(fault.Precondition, decodeErr, "the owner record on the replica's place is not one this installation writes")
	case o.Installation != s.cfg.Installation:
		return fault.New(fault.Precondition, "the owner record on the replica's place names another installation")
	case o.Tenant != s.cfg.Tenant.ID:
		return fault.New(fault.Precondition, "the owner record on the replica's place names another tenant")
	}
	notTaken := ": it is not the place the tenant took over (a restored installation that reaches the original, which another copy of " +
		"this installation may still write); point the replica at the place the tenant took over"
	switch registry.StandingOf(o, row) {
	case registry.OwnerPast:
		return fault.New(fault.Precondition, "the owner record on the replica's place is at generation "+strconv.FormatInt(o.Generation, 10)+
			", past the "+strconv.FormatInt(held, 10)+" this tenant's database holds")
	case registry.OwnerBehind:
		return fault.New(fault.Precondition, "the owner record on the replica's place is at generation "+strconv.FormatInt(o.Generation, 10)+
			", behind the "+strconv.FormatInt(held, 10)+" this tenant's database holds, and is not a record a stopped write of it was to replace"+notTaken)
	case registry.OwnerElsewhere:
		return fault.New(fault.Precondition, "the owner record on the replica's place is at the generation this tenant's database holds, "+
			strconv.FormatInt(held, 10)+", but written at another time than the database recorded"+notTaken)
	}
	if err := record.VerifyOwner(o, s.cfg.OwnerKeys); err != nil {
		if errors.Is(err, record.ErrUnauthenticated) {
			return fault.Wrap(fault.Precondition, err, "the owner record on the replica's place names this installation but was not written by it")
		}
		return fault.Wrap(fault.Internal, err, "the owner record on the replica's place cannot be checked")
	}
	return nil
}
