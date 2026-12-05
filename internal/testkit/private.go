// SPDX-License-Identifier: Apache-2.0

package testkit

import (
	"fmt"
	"os"
	osexec "os/exec"
	"runtime"
	"testing"

	"github.com/amrshadid/nopacs/internal/secret"
)

// UsersSID is the built-in Users group of Windows (Microsoft, "Well-known
// SIDs"), which WidenFile grants a file to there, and which the refusal of
// a file that is not private names.
const UsersSID = "S-1-5-32-545"

// CheckPrivateFile returns nil when the file at path may be opened by the
// current user alone, as the system defines it, and an error saying why not
// otherwise, for a test that writes a file "readable by its owner alone". On
// Linux and macOS that is mode 0600 exactly. Windows keeps no mode bits
// (os.Chmod sets only the read-only attribute, and os.Stat reports 0666 for
// any writable file), so there the file's owner and access list are judged
// by the rule the installation key file is: secret.OpenPrivate accepts it.
func CheckPrivateFile(path string) error {
	if runtime.GOOS == "windows" {
		f, err := secret.OpenPrivate(path)
		if err != nil {
			return err
		}
		return f.Close()
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode().Perm() != 0o600 {
		return fmt.Errorf("%s has mode %v, want 0600", path, info.Mode().Perm())
	}
	return nil
}

// WidenFile lets every account on the machine read the file at path, for a
// test of a file that must be refused as not private: mode 0644 on Linux
// and macOS, and on Windows, which keeps no mode bits, read access granted
// to the built-in Users group with icacls. A file written with os.WriteFile
// in the user's own temporary directory on Windows is granted only to its
// maker, SYSTEM and Administrators, which a private file may be, so it must
// be widened there too.
func WidenFile(tb testing.TB, path string) {
	tb.Helper()
	if err := os.Chmod(path, 0o644); err != nil { //nolint:gosec // G302: the mode is the point of the helper.
		tb.Fatalf("making %s readable by others: %v", path, err)
	}
	if runtime.GOOS != "windows" {
		return
	}
	if out, err := osexec.Command("icacls", path, "/grant", "*"+UsersSID+":R").CombinedOutput(); err != nil { //nolint:gosec // G204: a test's own file and fixed arguments.
		tb.Fatalf("icacls /grant Users on %s: %v\n%s", path, err, out)
	}
}

// WidenDir makes the directory dir one whose new files others may read by
// default: on Unix mode 0755; on Windows an entry granting Users read access
// that files made in it inherit. A writer that only relies on the directory
// to keep its files private is caught by writing into it.
func WidenDir(tb testing.TB, dir string) {
	tb.Helper()
	if err := os.Chmod(dir, 0o755); err != nil { //nolint:gosec // G302: the mode is the point of the helper.
		tb.Fatalf("making %s readable by others: %v", dir, err)
	}
	if runtime.GOOS != "windows" {
		return
	}
	if out, err := osexec.Command("icacls", dir, "/grant", "*"+UsersSID+":(OI)(CI)R").CombinedOutput(); err != nil { //nolint:gosec // G204: a test's own directory and fixed arguments.
		tb.Fatalf("icacls /grant Users on %s: %v\n%s", dir, err, out)
	}
}
