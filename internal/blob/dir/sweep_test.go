// SPDX-License-Identifier: Apache-2.0

package dir

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
)

// TestSweepTemp guards that a sweep of the temporary directory removes the
// files a failed or crashed write left once they are old, in a store that
// has been open all along, and leaves a young file (a Put in progress), a
// directory, and every object alone.
func TestSweepTemp(t *testing.T) {
	root := t.TempDir()
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	ctx := context.Background()
	if _, err := s.Put(ctx, "a/object", strings.NewReader("kept")); err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(root, tempDir)
	old, young := filepath.Join(tmp, "old"), filepath.Join(tmp, "young")
	for _, p := range []string{old, young} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(tmp, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-3 * time.Hour)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}
	n, err := s.SweepTemp(ctx, time.Hour)
	if err != nil || n != 1 {
		t.Fatalf("SweepTemp = %d, %v; want 1 removed", n, err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatalf("the old file stays: %v", err)
	}
	for _, p := range []string{young, filepath.Join(tmp, "sub"), filepath.Join(root, "a", "object")} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("%s was removed: %v", filepath.Base(p), err)
		}
	}
	if _, err := s.SweepTemp(ctx, 0); fault.KindOf(err) != fault.Invalid {
		t.Fatalf("a sweep of age zero = %v; want Invalid", err)
	}
}
