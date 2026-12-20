// SPDX-License-Identifier: Apache-2.0

package testkit

import (
	"os"
	"path/filepath"
	"testing"
)

// TestTempDirIsRemovedWithWhatItHolds guards that the directory TempDir
// gives, and the files a test left in it, are gone once the test ends.
func TestTempDirIsRemovedWithWhatItHolds(t *testing.T) {
	var dir string
	t.Run("user", func(t *testing.T) {
		dir = TempDir(t)
		if err := os.WriteFile(filepath.Join(dir, "lab.db"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	})
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("the directory %s is still there after its test: %v", dir, err)
	}
}
