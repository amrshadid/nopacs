// SPDX-License-Identifier: Apache-2.0

package storageswitch

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// racedPlace is a replica's place where another installation takes the owner
// record at the moment this one writes it: before the write goes to the
// store, the other installation's record is put there.
type racedPlace struct {
	keepOpen
	rival func()
}

// PutIf lets the rival write first, then forwards.
func (p racedPlace) PutIf(ctx context.Context, key string, r io.Reader, current blob.Version) (blob.Written, error) {
	if key == layout.OwnerKey {
		p.rival()
	}
	return p.keepOpen.PutIf(ctx, key, r, current)
}

// failingPlace is a replica's place whose writes of the owner record fail
// while fail is set: a store that refuses the write.
type failingPlace struct {
	keepOpen
	fail *atomic.Bool
}

// PutIf fails the owner record's write while fail is set, and forwards
// otherwise.
func (p failingPlace) PutIf(ctx context.Context, key string, r io.Reader, current blob.Version) (blob.Written, error) {
	if key == layout.OwnerKey && p.fail.Load() {
		return blob.Written{}, errors.New("the store refused the write")
	}
	return p.keepOpen.PutIf(ctx, key, r, current)
}

// TestASwitchAfterAFailedOwnerWriteWritesThePendingGeneration guards the
// owner step tried again after one whose record's write failed: the
// replica's place holds this installation's record at generation 1, which
// the database recorded; the first switch records generation 2 marked
// pending, fails to write the record and is refused, leaving the record at
// 1; the switch begun again accepts that record, one behind a generation
// marked pending, writes generation 2 itself rather than one past it,
// clears the mark, and ends done.
func TestASwitchAfterAFailedOwnerWriteWritesThePendingGeneration(t *testing.T) {
	f := newFixture(t)
	f.archive(1, "ser-1", 1)
	f.attach()
	f.replicate()
	f.inStep()
	written := time.Now().UTC().Truncate(time.Microsecond)
	first, err := record.EncodeOwner(record.Owner{Format: record.Format, Installation: testInstallation, Tenant: testTenantID, Generation: 1,
		Written: written}, f.keys)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.place("copy").Put(f.ctx, layout.OwnerKey, bytes.NewReader(first)); err != nil {
		t.Fatal(err)
	}
	if err := f.p.SetStorageOwner(f.ctx, "copy", 1, written); err != nil {
		t.Fatal(err)
	}
	var fail atomic.Bool
	fail.Store(true)
	cfg := f.config()
	cfg.OpenPlace = func(ctx context.Context, row tenant.Storage) (blob.Store, error) {
		s, err := f.openRow(ctx, row)
		if err != nil {
			return nil, err
		}
		return failingPlace{keepOpen: s.(keepOpen), fail: &fail}, nil
	}
	s := f.switcher(cfg)
	sw, err := s.Begin(f.ctx, f.request(f.preview(s, true).Confirm))
	if err != nil {
		t.Fatal(err)
	}
	if done := f.wait(s, sw.ID); done.State != tenant.SwitchRefused || done.Refusal != tenant.RefusalOwnerNotTaken {
		t.Fatalf("a switch whose owner write failed ended as %+v", done)
	}
	owner := func(name string) tenant.StorageOwner {
		t.Helper()
		owners, err := f.p.StorageOwners(f.ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, o := range owners {
			if o.Storage == name {
				return o
			}
		}
		return tenant.StorageOwner{}
	}
	if o := owner("copy"); o.Generation != 2 || !o.Pending {
		t.Fatalf("after the failed write the database holds %+v for the replica, want generation 2 marked pending", o)
	}
	fail.Store(false)
	s = f.switcher(cfg)
	sw, err = s.Begin(f.ctx, f.request(f.preview(s, true).Confirm))
	if err != nil {
		t.Fatal(err)
	}
	if done := f.wait(s, sw.ID); done.State != tenant.SwitchDone {
		t.Fatalf("the switch begun again ended as %+v", done)
	}
	if o := owner("main"); o.Generation != 2 || o.Pending {
		t.Fatalf("after the switch the database holds %+v for the new primary's place, want generation 2 with no mark", o)
	}
	rc, err := f.place("copy").Read(f.ctx, layout.OwnerKey, 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rc.Close() }()
	if o, err := record.DecodeOwner(rc); err != nil || o.Generation != 2 || o.Installation != testInstallation {
		t.Fatalf("the place's owner record after the switch is %+v, %v, want this installation's at generation 2", o, err)
	}
}

// TestASwitchRefusesAPlaceWhoseRecordIsGone guards the owner step against a
// replica's place with no owner record while the database recorded one
// written there (generation 1, no write pending): the place is not the one
// the tenant took over, or the record was removed, so the switch is
// refused with the owner phrase and writes no record there.
func TestASwitchRefusesAPlaceWhoseRecordIsGone(t *testing.T) {
	f := newFixture(t)
	f.archive(1, "ser-1", 1)
	f.attach()
	f.replicate()
	f.inStep()
	if err := f.p.SetStorageOwner(f.ctx, "copy", 1, time.Now().UTC().Truncate(time.Microsecond)); err != nil {
		t.Fatal(err)
	}
	s := f.switcher(f.config())
	sw, err := s.Begin(f.ctx, f.request(f.preview(s, true).Confirm))
	if err != nil {
		t.Fatal(err)
	}
	if done := f.wait(s, sw.ID); done.State != tenant.SwitchRefused || done.Refusal != tenant.RefusalOwnerNotTaken {
		t.Fatalf("a switch onto a place whose record is gone ended as %+v", done)
	}
	if _, err := f.place("copy").Stat(f.ctx, layout.OwnerKey); err == nil {
		t.Fatal("the refused switch wrote an owner record on the place")
	}
}

// TestOwnerTakenByAnotherInstallationDuringTheSwitchIsNotOverwritten guards
// the owner step against a second installation taking the replica's place
// between the switch's read of the owner record and its write: the write is
// held to the version read, so the switch is refused with the owner phrase,
// and the record that stands is the other installation's.
func TestOwnerTakenByAnotherInstallationDuringTheSwitchIsNotOverwritten(t *testing.T) {
	f := newFixture(t)
	f.archive(1, "ser-1", 1)
	f.attach()
	f.replicate()
	f.inStep()
	rival, err := record.EncodeOwner(record.Owner{Format: record.Format, Installation: "someone-else", Tenant: testTenantID, Generation: 1,
		Written: time.Now().UTC()}, f.keys)
	if err != nil {
		t.Fatal(err)
	}
	cfg := f.config()
	cfg.OpenPlace = func(ctx context.Context, row tenant.Storage) (blob.Store, error) {
		s, err := f.openRow(ctx, row)
		if err != nil {
			return nil, err
		}
		return racedPlace{keepOpen: s.(keepOpen), rival: func() {
			if _, err := f.place("copy").Put(f.ctx, layout.OwnerKey, bytes.NewReader(rival)); err != nil {
				t.Error(err)
			}
		}}, nil
	}
	s := f.switcher(cfg)
	sw, err := s.Begin(f.ctx, f.request(f.preview(s, true).Confirm))
	if err != nil {
		t.Fatal(err)
	}
	if done := f.wait(s, sw.ID); done.State != tenant.SwitchRefused || done.Refusal != tenant.RefusalOwnerNotTaken {
		t.Fatalf("a switch that lost the owner record to another installation ended as %+v", done)
	}
	rc, err := f.place("copy").Read(f.ctx, layout.OwnerKey, 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rc.Close() }()
	o, err := record.DecodeOwner(rc)
	if err != nil || o.Installation != "someone-else" {
		t.Fatalf("the owner record after the lost race is %+v, %v, want the other installation's", o, err)
	}
}
