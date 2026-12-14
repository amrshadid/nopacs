// SPDX-License-Identifier: Apache-2.0

//go:build unix

package upload

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// TestADiscsPipesAreNeverOpenedToWait guards the reading of a disc that holds
// named pipes, one where a record's file should be and one the index does not
// name: the tree counts the first as not a regular file, the plan of the
// whole disc lists the second as not regular, and neither the tree nor the
// plan waits on a pipe (an open of one for reading waits for a writer).
func TestADiscsPipesAreNeverOpenedToWait(t *testing.T) {
	root, _ := discOf(t)
	named := filepath.Join(root, "DICOM", "P0000003", "S0000001", "R0000001", "I0000001")
	if err := os.Remove(named); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{named, filepath.Join(root, "PIPE")} {
		if err := syscall.Mkfifo(p, 0o600); err != nil {
			t.Skipf("no named pipes here: %v", err)
		}
	}
	done := make(chan struct{})
	var d *Disc
	var plan *Plan
	var err error
	go func() {
		defer close(done)
		if d, err = OpenDisc(t.Context(), root, ""); err != nil {
			return
		}
		plan, err = ScanDiscs(t.Context(), []string{root}, []*Disc{d}, nil, ScanOptions{})
	}()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("reading a disc with named pipes did not end: a pipe was opened to read")
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	if d.Tree.Links != 1 || d.Tree.Files != 3 || d.Tree.NotNamed != 0 {
		t.Errorf("tree: %d links or not regular, %d files, %d not named; want 1, 3 and 0", d.Tree.Links, d.Tree.Files, d.Tree.NotNamed)
	}
	if by := plan.SkippedBy(); by[SkipNotRegular] < 2 || plan.Files() != 3 {
		t.Errorf("plan: %d files, skips %v; want 3 files and both pipes left out as not regular", plan.Files(), by)
	}
}
