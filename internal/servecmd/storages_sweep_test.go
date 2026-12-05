// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/blob/dir"
)

// TestKeptStoresSweepTheirTemporaryFiles guards the periodic sweep of a
// directory storage kept open: a temporary file older than a day, which
// the first open's crash cleanup no longer reaches, is removed by the next
// sweep while the store stays open, a younger one (a Put that may be in
// progress) is left, and Close ends the sweeps.
func TestKeptStoresSweepTheirTemporaryFiles(t *testing.T) {
	root := t.TempDir()
	ds, err := dir.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(root, dir.TempDir, "left-by-a-failed-put")
	young := filepath.Join(root, dir.TempDir, "a-put-in-progress")
	for _, p := range []string{old, young} {
		if err := os.WriteFile(p, []byte("bytes"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	past := time.Now().Add(-tempSweepAge - time.Hour)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}
	s := &tenantStorages{open: map[string]openStore{"main": {store: ds}}, sweepEvery: 10 * time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	s.stopSweeps, s.done = cancel, make(chan struct{})
	go s.sweepLoop(ctx)
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(old); os.IsNotExist(err) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the temporary file older than a day is still there after the sweeps")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := os.Stat(young); err != nil {
		t.Fatalf("the young temporary file was swept: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-s.done:
	default:
		t.Fatal("Close returned before the sweeps ended")
	}
}
