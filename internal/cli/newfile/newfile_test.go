// SPDX-License-Identifier: Apache-2.0

package newfile_test

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/cli/newfile"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// TestWriteNeverReplacesAndLeavesNothingCut guards the one writer of an
// export or a backup: a new file is written whole and readable by its owner
// alone; a name that holds a file is refused before anything is written and
// the file is kept; a write that fails leaves nothing at the name and no
// temporary beside it.
func TestWriteNeverReplacesAndLeavesNothingCut(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "audit.jsonl")
	if err := newfile.Write(out, "export", func(w io.Writer) error {
		_, err := io.WriteString(w, "line\n")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(out); err != nil || string(b) != "line\n" {
		t.Fatalf("the file written holds %q, %v", b, err)
	}
	if err := testkit.CheckPrivateFile(out); err != nil {
		t.Errorf("the file is not its owner's alone: %v", err)
	}

	called := false
	err := newfile.Write(out, "export", func(io.Writer) error { called = true; return nil })
	if fault.KindOf(err) != fault.Precondition || !strings.Contains(err.Error(), "never replaces a file") || called {
		t.Errorf("a write over a file gave %v (written: %v), want a refusal before writing", err, called)
	}
	if b, _ := os.ReadFile(out); string(b) != "line\n" {
		t.Errorf("the file there was changed: %q", b)
	}

	cut := filepath.Join(dir, "cut.jsonl")
	boom := errors.New("the stream broke")
	if err := newfile.Write(cut, "export", func(w io.Writer) error {
		_, _ = io.WriteString(w, "half")
		return boom
	}); !errors.Is(err, boom) {
		t.Errorf("a failed write gave %v, want its own error", err)
	}
	if _, err := os.Lstat(cut); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a failed write left a file at its name: %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".*.part")); len(left) != 0 {
		t.Errorf("temporaries were left: %v", left)
	}
}

// TestWriteIsPrivateInAWideDirectory guards the access of a file written: in
// a directory whose new files others may read (on Windows, one that passes an
// entry for Users to each file made in it), the file written still opens for
// its owner alone, because the writer sets its access itself.
func TestWriteIsPrivateInAWideDirectory(t *testing.T) {
	dir := t.TempDir()
	testkit.WidenDir(t, dir)
	out := filepath.Join(dir, "export.jsonl")
	if err := newfile.Write(out, "export", func(w io.Writer) error {
		_, err := io.WriteString(w, "line\n")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := testkit.CheckPrivateFile(out); err != nil {
		t.Errorf("a file written into a wide directory: %v", err)
	}
}
