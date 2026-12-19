// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// setWritable makes every directory under root writable by its owner, or
// not: a storage whose disk was remounted read only, and back.
func setWritable(t *testing.T, root string, writable bool) {
	t.Helper()
	mode := fs.FileMode(0o500)
	if writable {
		mode = 0o700
	}
	// The directories are listed first and changed after the walk, so no
	// change of mode happens while the walk still reads the tree.
	var dirs []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			dirs = append(dirs, p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range dirs {
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
	}
}

// beforeOwnersStore is a tenant's database the owner check reads through;
// it runs beforeOwners once, right before its owner generations are read.
type beforeOwnersStore struct {
	ownersDB
	beforeOwners func()
}

// StorageOwners implements tenant.Restoring, running beforeOwners once.
func (s *beforeOwnersStore) StorageOwners(ctx context.Context) ([]tenant.StorageOwner, error) {
	if h := s.beforeOwners; h != nil {
		s.beforeOwners = nil
		h()
	}
	return s.ownersDB.StorageOwners(ctx)
}

// TestAFenceCheckBesideAFirstAdvanceDoesNotFence guards the server's check
// of a tenant's owner records running while the tenant's first advance
// (its first export) writes them: the check reads the storage with no
// record, the advance then writes the record and records it done, and the
// check, reading the database's generation 1 with no pending mark, reads
// the storage again and finds the record, rather than fencing the tenant
// for a record someone removed.
func TestAFenceCheckBesideAFirstAdvanceDoesNotFence(t *testing.T) {
	r := newRig(t, false)
	beside := &beforeOwnersStore{ownersDB: r.st.(ownersDB)}
	beside.beforeOwners = func() {
		if _, err := r.ownerCheck().Advance(r.ctx, tenantID, "lab", r.st); err != nil {
			t.Errorf("the advance beside the check: %v", err)
		}
	}
	reason, err := r.ownerCheck().Fence(r.ctx, tenantID, "lab", beside)
	if err != nil || reason != "" {
		t.Fatalf("a fence check beside the tenant's first advance: %q, %v; want the tenant writable", reason, err)
	}
	if beside.beforeOwners != nil {
		t.Fatal("the advance did not run beside the check")
	}
	if o := r.ownerRecord(); o.Generation != 1 {
		t.Fatalf("the owner record after the advance is at %d, want 1", o.Generation)
	}
}

// TestAFenceCheckBesideALaterAdvanceDoesNotFence guards the server's check
// of a tenant's owner records running while a later advance (a second
// export, a reclaim) takes them one generation further: the check reads
// the record at generation 1, the advance then writes 2 and records it
// done, and the check, reading the database's generation 2 with no pending
// mark, reads the storage again and finds the record at 2, rather than
// fencing the tenant for a record behind the database.
func TestAFenceCheckBesideALaterAdvanceDoesNotFence(t *testing.T) {
	r := newRig(t, false)
	if _, err := r.ownerCheck().Advance(r.ctx, tenantID, "lab", r.st); err != nil {
		t.Fatal(err)
	}
	beside := &beforeOwnersStore{ownersDB: r.st.(ownersDB)}
	beside.beforeOwners = func() {
		if _, err := r.ownerCheck().Advance(r.ctx, tenantID, "lab", r.st); err != nil {
			t.Errorf("the advance beside the check: %v", err)
		}
	}
	reason, err := r.ownerCheck().Fence(r.ctx, tenantID, "lab", beside)
	if err != nil || reason != "" {
		t.Fatalf("a fence check beside a later advance: %q, %v; want the tenant writable", reason, err)
	}
	if beside.beforeOwners != nil {
		t.Fatal("the advance did not run beside the check")
	}
	if o := r.ownerRecord(); o.Generation != 2 {
		t.Fatalf("the owner record after the advance is at %d, want 2", o.Generation)
	}
}

// staleListStore is a tenant's database whose first listing of its
// storages answers each at a place given in stale: what a check that listed
// the storages just before a storage switch swapped two places, and their
// rows, reads.
type staleListStore struct {
	ownersDB
	stale map[string]string
}

// ListStorages implements tenant.Pipeline, answering the stale places once.
func (s *staleListStore) ListStorages(ctx context.Context, page master.Page) ([]tenant.Storage, string, error) {
	out, next, err := s.ownersDB.ListStorages(ctx, page)
	if s.stale != nil {
		for i := range out {
			if p, ok := s.stale[out[i].Name]; ok {
				out[i].Directory.Path = p
			}
		}
		s.stale = nil
	}
	return out, next, err
}

// TestAFenceCheckBesideASwapDoesNotFence guards the server's check of a
// tenant's owner records against a storage switch swapping two places and
// their rows between the check's listing of the storages and its reads:
// the first pass reads the storage at the place it no longer names, which
// holds no record, and the pass made again lists the storages again and
// finds the record where the row now says, so the tenant is not fenced.
func TestAFenceCheckBesideASwapDoesNotFence(t *testing.T) {
	r := newRig(t, false)
	if _, err := r.ownerCheck().Advance(r.ctx, tenantID, "lab", r.st); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(r.root, "lab", "swapped"), 0o700); err != nil {
		t.Fatal(err)
	}
	beside := &staleListStore{ownersDB: r.st.(ownersDB), stale: map[string]string{"main": "swapped"}}
	reason, err := r.ownerCheck().Fence(r.ctx, tenantID, "lab", beside)
	if err != nil || reason != "" {
		t.Fatalf("a fence check beside a swap: %q, %v; want the tenant writable", reason, err)
	}
	if beside.stale != nil {
		t.Fatal("the check did not list the stale places")
	}
}

// TestAFirstOwnerRecordThatFailsToWriteDoesNotFence guards a running
// server's first advance of a tenant's owner records (an export, a reclaim)
// on a storage that refuses the write, on each database type: the database
// holds generation 1 marked pending and the storage no record, and the
// server's check neither fences the tenant nor refuses its reclaim; once
// the storage takes writes again the advance is tried again and succeeds,
// the record is written and the mark cleared; and a record removed after
// that fences the tenant, naming the storage.
func TestAFirstOwnerRecordThatFailsToWriteDoesNotFence(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("directory permissions do not stop this user's writes here")
	}
	onBoth(t, func(t *testing.T, pg bool) {
		r := newRig(t, pg)
		c := r.ownerCheck()
		storage := filepath.Join(r.root, "lab")
		if err := os.MkdirAll(storage, 0o700); err != nil {
			t.Fatal(err)
		}
		held := func() tenant.StorageOwner {
			t.Helper()
			got, err := r.st.(tenant.Restoring).StorageOwners(r.ctx)
			if err != nil || len(got) != 1 || got[0].Storage != "main" {
				t.Fatalf("the generations held: %+v, %v", got, err)
			}
			return got[0]
		}
		setWritable(t, storage, false)
		t.Cleanup(func() { setWritable(t, storage, true) })
		if _, err := c.Advance(r.ctx, tenantID, "lab", r.st); err == nil {
			t.Fatal("the advance onto a storage that refuses writes succeeded")
		}
		if h := held(); h.Generation != 1 || !h.Pending {
			t.Fatalf("after the failed advance the database holds %+v, want generation 1 marked pending", h)
		}
		if _, ok := ownerAt(t, r.root); ok {
			t.Fatal("the storage that refused writes holds an owner record")
		}
		if reason, err := c.Fence(r.ctx, tenantID, "lab", r.st); err != nil || reason != "" {
			t.Fatalf("the check after a failed first write: fence %q, %v; want the tenant writable", reason, err)
		}
		if err := c.Reclaimable(r.ctx, tenantID, "lab", r.st); err != nil {
			t.Fatalf("the reclaim after a failed first write: %v", err)
		}

		setWritable(t, storage, true)
		owners, err := c.Advance(r.ctx, tenantID, "lab", r.st)
		if err != nil {
			t.Fatalf("the advance tried again on the writable storage: %v", err)
		}
		if len(owners) != 1 || owners[0].Generation != 1 {
			t.Fatalf("the advance tried again wrote %+v, want the generation left pending, 1", owners)
		}
		if o := r.ownerRecord(); o.Installation != r.id || o.Generation != 1 {
			t.Fatalf("the record after the retry is %+v, want this installation's at generation 1", o)
		}
		if h := held(); h.Generation != 1 || h.Pending {
			t.Fatalf("after the retry the database holds %+v, want generation 1 with no mark", h)
		}
		if reason, err := c.Fence(r.ctx, tenantID, "lab", r.st); err != nil || reason != "" {
			t.Fatalf("the check after the retry: fence %q, %v", reason, err)
		}

		if err := r.storage.Delete(r.ctx, layout.OwnerKey); err != nil {
			t.Fatal(err)
		}
		reason, err := c.Fence(r.ctx, tenantID, "lab", r.st)
		if err != nil || !strings.Contains(reason, "holds no owner record") || !strings.Contains(reason, "main") {
			t.Fatalf("a record removed after it was written: fence %q, %v; want the tenant fenced naming main", reason, err)
		}
	})
}

// TestAnOwnerRecordThatFailsToAdvanceDoesNotFence guards an advance of a
// record already written (a second export, a reclaim) on a storage that
// refuses the write, on each database type: the database holds the next
// generation marked pending and the storage the record one behind, which
// neither fences the tenant nor stops its reclaim; an advance tried again
// while the storage still refuses keeps that generation, so the record
// stays one behind and the tenant writable; once the storage takes writes,
// the advance writes that generation and clears the mark.
func TestAnOwnerRecordThatFailsToAdvanceDoesNotFence(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("directory permissions do not stop this user's writes here")
	}
	onBoth(t, func(t *testing.T, pg bool) {
		r := newRig(t, pg)
		c := r.ownerCheck()
		storage := filepath.Join(r.root, "lab")
		held := func() tenant.StorageOwner {
			t.Helper()
			got, err := r.st.(tenant.Restoring).StorageOwners(r.ctx)
			if err != nil || len(got) != 1 || got[0].Storage != "main" {
				t.Fatalf("the generations held: %+v, %v", got, err)
			}
			return got[0]
		}
		if _, err := c.Advance(r.ctx, tenantID, "lab", r.st); err != nil {
			t.Fatal(err)
		}
		setWritable(t, storage, false)
		t.Cleanup(func() { setWritable(t, storage, true) })
		for try := 1; try <= 2; try++ {
			if _, err := c.Advance(r.ctx, tenantID, "lab", r.st); err == nil {
				t.Fatalf("advance %d onto a storage that refuses writes succeeded", try)
			}
			if h := held(); h.Generation != 2 || !h.Pending {
				t.Fatalf("after failed advance %d the database holds %+v, want generation 2 marked pending", try, h)
			}
			if o := r.ownerRecord(); o.Generation != 1 {
				t.Fatalf("after failed advance %d the record is at %d, want 1", try, o.Generation)
			}
			if reason, err := c.Fence(r.ctx, tenantID, "lab", r.st); err != nil || reason != "" {
				t.Fatalf("the check after failed advance %d: fence %q, %v; want the tenant writable", try, reason, err)
			}
			if err := c.Reclaimable(r.ctx, tenantID, "lab", r.st); err != nil {
				t.Fatalf("the reclaim after failed advance %d: %v", try, err)
			}
		}
		setWritable(t, storage, true)
		owners, err := c.Advance(r.ctx, tenantID, "lab", r.st)
		if err != nil || len(owners) != 1 || owners[0].Generation != 2 {
			t.Fatalf("the advance on the writable storage wrote %+v (%v), want generation 2", owners, err)
		}
		if o := r.ownerRecord(); o.Generation != 2 {
			t.Fatalf("the record after the advance is at %d, want 2", o.Generation)
		}
		if h := held(); h.Generation != 2 || h.Pending {
			t.Fatalf("after the advance the database holds %+v, want generation 2 with no mark", h)
		}
		if reason, err := c.Fence(r.ctx, tenantID, "lab", r.st); err != nil || reason != "" {
			t.Fatalf("the check after the advance: fence %q, %v", reason, err)
		}
	})
}
