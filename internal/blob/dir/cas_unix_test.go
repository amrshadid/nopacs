// SPDX-License-Identifier: Apache-2.0

//go:build unix

package dir

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/fault"
)

// TestConditionalPutWaitsForAnotherProcessLock guards the lock between
// processes: a conditional write waits while another holder has the lock
// file, gives up with Unavailable when its context ends first, and writes
// nothing; once the lock is let go it goes through.
func TestConditionalPutWaitsForAnotherProcessLock(t *testing.T) {
	root := t.TempDir()
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })

	other, err := os.OpenFile(filepath.Join(root, lockName), os.O_RDWR|os.O_CREATE, 0o600) // #nosec G304 -- the test's own directory.
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Close() })
	if err := syscall.Flock(int(other.Fd()), syscall.LOCK_EX); err != nil { // #nosec G115 -- a descriptor number fits an int.
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err = s.PutIf(ctx, "owner", bytes.NewReader([]byte("held")), blob.NoVersion)
	if fault.KindOf(err) != fault.Unavailable {
		t.Fatalf("PutIf while another holder has the lock = %v, want Unavailable when its context ends", err)
	}
	if _, err := s.Stat(context.Background(), "owner"); fault.KindOf(err) != fault.NotFound {
		t.Fatalf("a PutIf that gave up wrote the object: Stat = %v", err)
	}

	if err := other.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutIf(context.Background(), "owner", bytes.NewReader([]byte("free")), blob.NoVersion); err != nil {
		t.Fatalf("PutIf after the lock was let go = %v", err)
	}
}

// TestConditionalPutAcrossStoresOfOneDirectory guards stores opened beside
// each other on one directory (OpenBeside, as a user that writes while the
// server runs does): writers on different stores that read the same version
// cannot both win.
func TestConditionalPutAcrossStoresOfOneDirectory(t *testing.T) {
	root := t.TempDir()
	first, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = first.Close() })
	second, err := OpenBeside(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = second.Close() })
	for round := range 20 {
		var wg sync.WaitGroup
		wins := make(chan int, 2)
		key := "owner" + string(rune('a'+round))
		for i, st := range []*Store{first, second} {
			wg.Go(func() {
				if _, err := st.PutIf(context.Background(), key, bytes.NewReader([]byte{'a' + byte(i&1)}), blob.NoVersion); err == nil {
					wins <- i
				} else if fault.KindOf(err) != fault.Precondition {
					t.Errorf("the loser's error = %v, want Precondition", err)
				}
			})
		}
		wg.Wait()
		close(wins)
		if n := len(wins); n != 1 {
			t.Fatalf("round %d: %d stores won the create, want 1", round, n)
		}
	}
}
