// SPDX-License-Identifier: Apache-2.0

package storageswitch

import (
	"bytes"
	"context"
	"io"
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
