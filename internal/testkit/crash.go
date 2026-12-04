// SPDX-License-Identifier: Apache-2.0

package testkit

import (
	"errors"
	"os"
	osexec "os/exec"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/interrupt"
)

// CrashDirEnv names the directory a crashed child works in. It is set only
// for a child started by Crash.
const CrashDirEnv = "NOPACS_TEST_CRASH_DIR"

// Crash runs the test named child of the calling test binary again, as a
// separate process told to stop at step (interrupt.Env) and to work in dir
// (CrashDirEnv), and fails unless the process ended with interrupt.Status
// after naming the step: os.Exit at the durable step, so no deferred
// function ran, as a power cut would leave the work. The binary must be built
// with the build tag "interrupt", or the step is never reached and the test
// fails here rather than pass without a crash.
func Crash(t *testing.T, child, step, dir string) {
	t.Helper()
	cmd := osexec.Command(os.Args[0], "-test.run=^"+child+"$", "-test.count=1") //nolint:gosec // G204: this test binary itself, running one of its own tests.
	cmd.Env = append(os.Environ(), interrupt.Env+"="+step, CrashDirEnv+"="+dir)
	out, err := cmd.CombinedOutput()
	var exit *osexec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatalf("the child did not run: %v", err)
	}
	if code := cmd.ProcessState.ExitCode(); code != interrupt.Status || !strings.Contains(string(out), "interrupt: stopped at "+step) {
		t.Fatalf("the child ended with %d, output %q; want exit %d naming the step %s", code, out, interrupt.Status, step)
	}
}

// CrashChild reports the directory a child started by Crash works in, and
// whether this process is such a child. A test that is the child's body
// skips when it is not one.
func CrashChild() (dir string, ok bool) {
	dir = os.Getenv(CrashDirEnv)
	return dir, dir != ""
}
