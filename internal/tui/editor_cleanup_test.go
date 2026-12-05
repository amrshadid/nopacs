// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/cli/profiledoc"
)

// TestEditorDirectoryHasTheSweptPrefix guards the link between the file the
// editor is given and the start-up sweep: the directory profiledoc makes
// carries the prefix the sweep looks for, or leftovers would never be found.
func TestEditorDirectoryHasTheSweptPrefix(t *testing.T) {
	path, remove, err := profiledoc.PrivateFile("research", []byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	defer remove()
	if base := filepath.Base(filepath.Dir(path)); !strings.HasPrefix(base, editorDirPrefix) {
		t.Fatalf("the directory %q does not start with %q", base, editorDirPrefix)
	}
}

// TestLeftoverEditDirectoriesAreRemovedWhenOld guards the start of the program:
// a directory of an earlier run's edit with the program's prefix and older than
// the bound is removed with its file; a younger one, another program's
// directory, and a link carrying the prefix are left alone.
func TestLeftoverEditDirectoriesAreRemovedWhenOld(t *testing.T) {
	tmp := t.TempDir()
	now := time.Now()
	make1 := func(name string, age time.Duration) string {
		d := filepath.Join(tmp, name)
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "research.json"), []byte(`{"rules":[]}`), 0o600); err != nil {
			t.Fatal(err)
		}
		at := now.Add(-age)
		if err := os.Chtimes(filepath.Join(d, "research.json"), at, at); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(d, at, at); err != nil {
			t.Fatal(err)
		}
		return d
	}
	old := make1(editorDirPrefix+"old", 7*time.Hour)
	young := make1(editorDirPrefix+"young", time.Hour)
	other := make1("other-old", 48*time.Hour)
	target := t.TempDir()
	if runtime.GOOS != "windows" {
		if err := os.Symlink(target, filepath.Join(tmp, editorDirPrefix+"link")); err != nil {
			t.Fatal(err)
		}
	}
	// A directory made long ago in which the editor saved a file lately is
	// in use, whatever its own time says.
	saved := make1(editorDirPrefix+"saved", 9*time.Hour)
	if err := os.Chtimes(filepath.Join(saved, "research.json"), now, now); err != nil {
		t.Fatal(err)
	}
	if n := removeEditorLeftovers(tmp, now, editorLeftoverAge); n != 1 {
		t.Fatalf("removed %d directories, want 1", n)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Errorf("the old edit directory is still there: %v", err)
	}
	for _, d := range []string{young, other, target, saved} {
		if _, err := os.Stat(d); err != nil {
			t.Errorf("%s was removed: %v", d, err)
		}
	}
}
