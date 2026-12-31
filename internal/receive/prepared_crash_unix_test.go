// SPDX-License-Identifier: Apache-2.0

//go:build unix

package receive

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// preparedCrashOptions are the env both processes of
// TestACrashKeepsAPreparedStudysIDs open.
func preparedCrashOptions(hook func(string)) envOptions {
	return envOptions{naming: preparedNaming, deid: &deidOptions{asReceived: true}, hook: hook}
}

// TestPreparedCrashChild is the child process of
// TestACrashKeepsAPreparedStudysIDs: it prepares a study, hands in a file of
// it and is killed with signal 9 at the point it was told. Run alone, it does
// nothing.
func TestPreparedCrashChild(t *testing.T) {
	dataDir, point := os.Getenv(crashDirEnv), os.Getenv(crashPointEnv)
	if dataDir == "" || point == "" {
		t.Skip("the child of a crash test; run by TestACrashKeepsAPreparedStudysIDs")
	}
	e := newEnvAt(t, dataDir, t0, preparedCrashOptions(func(p string) {
		if p == point {
			_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
			select {}
		}
	}))
	e.acceptGivenLabels("dimse", true)
	e.prepare("cohort-7", "visit-1", "2.25.10")
	e.sendBytes(withUIDs(t, "2.25.10", "2.25.11", "2.25.111", "20250101"), Received)
	e.settle(1)
}

// TestACrashKeepsAPreparedStudysIDs guards the ids over a kill with signal 9
// between the identify step and the commit, and after the commit's objects
// are written: the next start archives the study under the labels and the ids
// it was prepared with, which nobody can remove in between once it was
// identified; killed before the identify step, it is matched again.
func TestACrashKeepsAPreparedStudysIDs(t *testing.T) {
	if testing.Short() {
		t.Skip("starts child processes")
	}
	for _, c := range []struct {
		point  string
		remove bool // whether its removal is tried, and refused
	}{{"identify.before-step", false}, {"identify.after-step", true}, {"archive.before-commit", true}, {"archive.after-commit", false}} {
		t.Run(c.point, func(t *testing.T) {
			dataDir := t.TempDir()
			cmd := exec.Command(os.Args[0], "-test.run=^TestPreparedCrashChild$", "-test.count=1") // #nosec G204 G702 -- the test binary itself.
			cmd.Env = append(os.Environ(), crashDirEnv+"="+dataDir, crashPointEnv+"="+c.point)
			var out bytes.Buffer
			cmd.Stdout, cmd.Stderr = &out, &out
			err := cmd.Run()
			var ee *exec.ExitError
			if !errors.As(err, &ee) || !ee.Sys().(syscall.WaitStatus).Signaled() {
				t.Fatalf("the child was not killed: %v\n%s", err, tail(out.String()))
			}

			opts := preparedCrashOptions(nil)
			opts.manual = true
			e := newEnvAt(t, dataDir, t0.Add(time.Hour), opts)
			made, _, err := e.store.ListPreparedStudies(e.ctx, tenant.PreparedFilter{}, master.Page{Limit: 10})
			if err != nil || len(made) != 1 {
				t.Fatalf("%d prepared studies, %v; want the child's", len(made), err)
			}
			s := made[0]
			if c.remove {
				if _, err := e.store.RemovePreparedStudy(e.ctx, s.ID, e.audit(), nil); fault.KindOf(err) != fault.Precondition {
					t.Fatalf("the record of a study whose files were identified was removed: %v", err)
				}
			}
			e.restart()
			e.settle(1)
			e.archivedAt("cohort-7", "visit-1", "2.25.10", s.PatientID, s.ID)
		})
	}
}
