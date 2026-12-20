// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/secret"
)

// TestUnreadablePathsNameTheUser guards the messages of a restore, its dry
// run and the key file they load when a path cannot be read by the process:
// in a container the process runs as the image's user, not as the person
// who copied the files in, so each message names the path, the user id it
// was read as and the system's reason, where it once said only "cannot be
// opened". Skipped on Windows, which has no mode bits, and as root, whom a
// mode does not stop.
func TestUnreadablePathsNameTheUser(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("a mode of 000 stops no one here")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil { //nolint:gosec // G302: a directory needs its search bit.
		t.Fatal(err)
	}
	keyPath := filepath.Join(dir, "nopacs.key")
	if err := secret.CreateKeyFile(keyPath); err != nil {
		t.Fatal(err)
	}
	keys, err := secret.LoadKeyFile(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "lab.nopacs-backup")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{file, keyPath} {
		if err := os.Chmod(p, 0); err != nil {
			t.Fatal(err)
		}
	}
	by := " by user " + strconv.Itoa(os.Geteuid()) + ": permission denied"

	_, err = DryRun(context.Background(), RestoreConfig{File: file, Keys: keys})
	if want := "the backup " + file + " cannot be opened" + by; !strings.HasSuffix(fault.Message(err), want) {
		t.Errorf("dry run: %q, want it to end with %q", fault.Message(err), want)
	}
	_, err = Restore(context.Background(), RestoreConfig{File: file, Keys: keys, KeyFile: keyPath, DataDir: filepath.Join(dir, "restored"),
		MasterAddress: "sqlite:" + filepath.Join(dir, "restored", "master.db")})
	if want := "the backup " + file + " cannot be opened" + by; !strings.HasSuffix(fault.Message(err), want) {
		t.Errorf("restore: %q, want it to end with %q", fault.Message(err), want)
	}
	_, err = secret.LoadKeyFile(keyPath)
	if want := "the key file " + keyPath + " cannot be opened" + by; !strings.HasSuffix(fault.Message(err), want) {
		t.Errorf("key file: %q, want it to end with %q", fault.Message(err), want)
	}
}
