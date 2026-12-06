// SPDX-License-Identifier: Apache-2.0

package fileerr

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// TestWhyNamesTheUser guards the wording of a refused open: a file of mode
// 000 is refused with this process's user id and the system's reason, and
// not with the path again; a missing file gives the system's reason alone;
// an error that is not about a path gives nothing. Skipped on Windows,
// which has no mode bits, and as root, whom a mode does not stop.
func TestWhyNamesTheUser(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("a mode of 000 stops no one here")
	}
	p := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0); err != nil {
		t.Fatal(err)
	}
	_, err := os.Open(p) //nolint:gosec // G304: a file the test made.
	want := " by user " + strconv.Itoa(os.Geteuid()) + ": permission denied"
	if got := Why(err); got != want {
		t.Errorf("Why(unreadable) = %q, want %q", got, want)
	}
	if strings.Contains(Why(err), p) {
		t.Errorf("Why repeats the path: %q", Why(err))
	}
	_, err = os.Open(filepath.Join(t.TempDir(), "none")) //nolint:gosec // G304: a path the test made.
	if got := Why(err); got != ": no such file or directory" {
		t.Errorf("Why(missing) = %q", got)
	}
	if got := Why(errors.New("other")); got != "" {
		t.Errorf("Why(not a path) = %q, want empty", got)
	}
}
