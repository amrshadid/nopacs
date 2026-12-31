// SPDX-License-Identifier: Apache-2.0

package place

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
)

// TestCheckBackupDirectory guards where scheduled backups may go: not at,
// in or around a storage root, an import root or one of the server's own
// directories, once links are followed; a directory, or one that can be made
// in one that is there; and no refusal holds a path.
func TestCheckBackupDirectory(t *testing.T) {
	base := realTemp(t)
	for _, d := range []string{"fast", "data/incoming", "import", "backups"} {
		if err := os.MkdirAll(filepath.Join(base, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(base, "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	symlink(t, filepath.Join(base, "data"), filepath.Join(base, "data-alias"))
	storage := settings.DirectoryRoots{{Name: "fast", Path: filepath.Join(base, "fast")}}
	imports := settings.DirectoryRoots{{Name: "in", Path: filepath.Join(base, "import")}}
	guarded := []string{filepath.Join(base, "data"), filepath.Join(base, "data", "incoming")}
	for name, c := range map[string]struct {
		dir  string
		kind fault.Kind
	}{
		"one that is there":            {filepath.Join(base, "backups"), 0},
		"one to be made":               {filepath.Join(base, "new"), 0},
		"one in it":                    {filepath.Join(base, "backups", "nopacs"), 0},
		"a storage root":               {filepath.Join(base, "fast"), fault.Precondition},
		"in a storage root":            {filepath.Join(base, "fast", "backups"), fault.Precondition},
		"around all of them":           {base, fault.Precondition},
		"in an import root":            {filepath.Join(base, "import", "backups"), fault.Precondition},
		"in the data directory":        {filepath.Join(base, "data", "backups"), fault.Precondition},
		"in the data directory linked": {filepath.Join(base, "data-alias", "incoming", "b"), fault.Precondition},
		"a file":                       {filepath.Join(base, "file"), fault.Precondition},
		"in a file":                    {filepath.Join(base, "file", "backups"), fault.Precondition},
		"in a missing directory":       {filepath.Join(base, "mount", "backups"), fault.Precondition},
		"relative":                     {"backups", fault.Invalid},
	} {
		// Only asked to lie apart, what is not there or no directory passes.
		apart := c.kind == 0 || name == "a file" || name == "in a missing directory"
		// What lies in a file is not there to Windows and cannot be examined to
		// the others, so whether it passes there is the system's to say.
		if err := CheckBackupApart(c.dir, storage, imports, guarded); (err == nil) != apart && name != "in a file" {
			t.Errorf("%s, only asked to lie apart: %v", name, err)
		}
		err := CheckBackupDirectory(c.dir, storage, imports, guarded)
		if c.kind == 0 {
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
			continue
		}
		if err == nil || fault.KindOf(err) != c.kind || strings.Contains(err.Error(), base) {
			t.Errorf("%s: %v, want %v and no path", name, err, c.kind)
		}
	}
}
