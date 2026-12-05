// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"testing"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/blob/dir"
)

// plainStore hides the conditional writes of the store it wraps, as a store
// that has none.
type plainStore struct{ blob.Store }

// TestLockedPlaceIsConditionalOnlyWhereItsStoreIs guards the place a switch
// writes its owner record to: over a store that writes conditionally it is a
// blob.Conditional that forwards, and over one that does not it is not, so
// the owner step's plain read still works and its write is refused; either
// lets the owner lock go when closed.
func TestLockedPlaceIsConditionalOnlyWhereItsStoreIs(t *testing.T) {
	ds, err := dir.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ds.Close() })
	for name, tc := range map[string]struct {
		store       blob.Store
		conditional bool
	}{"conditional": {ds, true}, "plain": {plainStore{ds}, false}} {
		held := &heldOwnerLock{locks: &ownerLocks{}, name: "lab"}
		if err := held.take(context.Background()); err != nil {
			t.Fatal(err)
		}
		place := lockPlace(tc.store, held)
		c, ok := place.(blob.Conditional)
		if ok != tc.conditional {
			t.Fatalf("%s: the place is conditional = %v, want %v", name, ok, tc.conditional)
		}
		if ok {
			v, err := c.Version(context.Background(), "a")
			if err != nil || v != blob.NoVersion {
				t.Fatalf("%s: Version = %q, %v", name, v, err)
			}
		}
		if _, err := place.Stat(context.Background(), "a"); err == nil {
			t.Fatalf("%s: Stat of a key that holds nothing succeeded", name)
		}
		// The place's Close lets the lock go; here the lock is let go the same
		// way, without closing the store the cases share.
		held.let()
		if err := held.take(context.Background()); err != nil {
			t.Fatalf("%s: the lock was not let go: %v", name, err)
		}
		held.let()
	}
}
