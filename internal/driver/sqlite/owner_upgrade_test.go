// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestAnUpgradeMarksAPendingOwnerWriteOfUnknownTime guards the upgrade of a
// database whose owner rows were written before the time of the record a
// pending write replaces was kept: a write left pending past generation 1 is
// marked as of unknown time, so no record passes for the one it was to
// replace; a first write left pending, which replaces none, and a row with
// no write pending are left with no time. The rows read the same before the
// upgrade, as a removed tenant's are read before it is taken back.
func TestAnUpgradeMarksAPendingOwnerWriteOfUnknownTime(t *testing.T) {
	ctx := context.Background()
	s, err := OpenTenant(ctx, filepath.Join(t.TempDir(), "tenant.db"), "t1")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	for _, q := range append(slices.Clone(undoTraceOrder), `ALTER TABLE storage_owners DROP COLUMN previous`, `ALTER TABLE storage_owners DROP COLUMN tried`,
		`DROP TABLE dataset_members`, `DROP TABLE datasets`,
		`DELETE FROM schema_migrations WHERE version >= 16`,
		`INSERT INTO storage_owners (storage, generation, written, pending) VALUES ('first', 1, 1000, 1), ('pending', 2, 1000, 1), ('whole', 2, 1000, 0)`) {
		if _, err := s.p.write.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	old, err := s.StorageOwners(ctx)
	if err != nil {
		t.Fatalf("the rows read before the upgrade: %v", err)
	}
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	owners, err := s.StorageOwners(ctx)
	if !slices.Equal(old, owners) {
		t.Errorf("the rows read before the upgrade are %+v, and after it %+v", old, owners)
	}
	if err != nil || len(owners) != 3 {
		t.Fatalf("the rows after the upgrade: %+v, %v", owners, err)
	}
	for _, o := range owners {
		want := time.Time{}
		if o.Storage == "pending" {
			want = tenant.OwnerPreviousUnknown
		}
		if !o.Previous.Equal(want) {
			t.Errorf("the row of %s has the previous time %v, want %v", o.Storage, o.Previous, want)
		}
	}
}
