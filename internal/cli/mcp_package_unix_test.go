// SPDX-License-Identifier: Apache-2.0

//go:build unix

package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/fault"
)

// TestPackageLinksGoOnlyToAPrivateFolder guards the folder the assistant's
// package links are written to: one made here, or one already closed to
// others, is taken; one that already existed open to the group or to others
// is refused with the command that closes it, and so is a symbolic link in
// its place, so no link file lands where another user can list or change it.
func TestPackageLinksGoOnlyToAPrivateFolder(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	for _, tc := range []struct {
		name string
		mode os.FileMode
		ok   bool
	}{
		{"private", 0o700, true},
		{"group-reads", 0o750, false},
		{"others-read", 0o755, false},
		{"others-write", 0o703, false},
	} {
		dir := filepath.Join(base, tc.name)
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		// Mkdir's mode passes through the umask; Chmod sets it as asked.
		if err := os.Chmod(dir, tc.mode); err != nil {
			t.Fatal(err)
		}
		tools := &mcpTools{a: &app{linksDir: dir}}
		file, err := tools.packageLinkFile()
		switch {
		case tc.ok && (err != nil || filepath.Dir(file) != dir):
			t.Errorf("%s: %q, %v, want a file in the folder", tc.name, file, err)
		case !tc.ok && (err == nil || fault.KindOf(err) != fault.Precondition || !strings.Contains(err.Error(), "chmod 700 "+dir)):
			t.Errorf("%s (mode %#o): %q, %v, want a refusal that says to run chmod 700", tc.name, tc.mode, file, err)
		}
	}

	// A folder made here is made private.
	made := filepath.Join(base, "new", "links")
	if _, err := (&mcpTools{a: &app{linksDir: made}}).packageLinkFile(); err != nil {
		t.Fatalf("a new folder: %v", err)
	}
	if st, err := os.Stat(made); err != nil || st.Mode().Perm()&0o077 != 0 {
		t.Errorf("the folder made: %v %v, want it closed to others", st, err)
	}

	// A symbolic link in the folder's place, even to a private folder.
	link := filepath.Join(base, "link")
	if err := os.Symlink(filepath.Join(base, "private"), link); err != nil {
		t.Fatal(err)
	}
	if _, err := (&mcpTools{a: &app{linksDir: link}}).packageLinkFile(); err == nil || !strings.Contains(err.Error(), "not a folder") {
		t.Errorf("a symbolic link as the folder: %v, want a refusal", err)
	}
}
