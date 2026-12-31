// SPDX-License-Identifier: Apache-2.0

//go:build unix

package receive

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

const (
	// crashDropEnv names the data directory of TestDropCrash's child.
	crashDropEnv = "NOPACS_RECEIVE_CRASH_DROP"
	// crashDropRulesEnv, when set, makes the child's second run run no rule.
	crashDropRulesEnv = "NOPACS_RECEIVE_CRASH_DROP_NO_RULES"
)

// TestDropCrashChild is the child of TestDropCrash. Its first run drops a
// localizer, as an association sends it and as a pull hands it in, and is
// killed with signal 9 at the point it is told; its second starts over what
// that left and waits until nothing is owed. Run alone, it does nothing.
func TestDropCrashChild(t *testing.T) {
	dataDir := os.Getenv(crashDropEnv)
	if dataDir == "" {
		t.Skip("the child of TestDropCrash")
	}
	point := os.Getenv(crashPointEnv)
	if os.Getenv(crashRunEnv) == "1" {
		e := newEnvAt(t, dataDir, t0.Add(time.Hour), envOptions{routing: localizers(), hook: func(p string) {
			if p == point {
				_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
				select {}
			}
		}})
		if point == "import.after-drop" {
			rules := *localizers()
			rules.Receiver = "xfer"
			if _, err := e.store.CreateReceiver(e.ctx, tenant.Receiver{Name: "xfer", Type: tenant.ReceiverJob, Enabled: true, Storage: "main",
				QuietPeriod: 5 * time.Second, MaxOpenTime: time.Minute, MaxFileBytes: 1 << 30}, t0, e.audit(), nil); err != nil {
				t.Fatal(err)
			}
			if _, err := e.store.CreateRuleSet(e.ctx, rules, true, t0, e.audit(), nil); err != nil {
				t.Fatal(err)
			}
			e.clock.Advance(2 * time.Second)
			e.p.AcceptTransfer(e.ctx, Arrival{Receiver: "xfer", Pulled: true, Body: bytes.NewReader(localizer(t, studyFiles[0]))})
		} else {
			e.sendBytes(localizer(t, studyFiles[0]), Dropped)
		}
		e.waitFor("the kill at "+point, 3*time.Second, func() bool { return false })
		return
	}
	e := newEnvAt(t, dataDir, t0.Add(2*time.Hour), envOptions{manual: true})
	if os.Getenv(crashDropRulesEnv) != "" {
		for _, r := range []string{"dimse", "xfer"} {
			if _, err := e.store.ActivateRuleSet(e.ctx, r, 0, t0, e.audit(), nil); err != nil && fault.KindOf(err) != fault.NotFound {
				t.Fatal(err)
			}
		}
	}
	e.restart()
	e.waitFor("nothing owed", 3*time.Second, func() bool { return e.p.batch.idle() && e.allEnded(0)() })
}

// TestDropCrash guards a file a discard rule drops against a process killed
// with signal 9 at each step between the decision, its record and the removal
// of its bytes, started again over what that left:
//
//   - killed before the record, the file is judged again by the rules the
//     receiver runs then: dropped and counted once, or, with no rule left,
//     archived; never gone with no record;
//   - killed after the record, with the bytes still there, it is counted
//     once and its bytes go, though no rule is left that holds for it;
//   - killed after the removal, it is counted once and nothing is left.
func TestDropCrash(t *testing.T) {
	if testing.Short() {
		t.Skip("starts child processes")
	}
	for _, c := range []struct {
		point             string
		noRules           bool
		dropped, archived int64
	}{
		{point: "batch.before-drop", dropped: 1},
		{point: "batch.before-drop", noRules: true, archived: 1},
		{point: "batch.after-drop", dropped: 1},
		{point: "batch.after-drop", noRules: true, dropped: 1},
		{point: "import.after-drop", noRules: true, dropped: 1},
		{point: "drop.removed", dropped: 1},
	} {
		t.Run(c.point+"/"+strconv.FormatBool(!c.noRules), func(t *testing.T) {
			dataDir := t.TempDir()
			for run := 1; run <= 2; run++ {
				cmd := exec.Command(os.Args[0], "-test.run=^TestDropCrashChild$", "-test.count=1") // #nosec G204 G702 -- the test binary itself.
				cmd.Env = append(os.Environ(), crashDropEnv+"="+dataDir, crashRunEnv+"="+strconv.Itoa(run), crashPointEnv+"="+c.point)
				if c.noRules {
					cmd.Env = append(cmd.Env, crashDropRulesEnv+"=1")
				}
				out, err := cmd.CombinedOutput()
				var ee *exec.ExitError
				killed := errors.As(err, &ee) && ee.Sys().(syscall.WaitStatus).Signal() == syscall.SIGKILL
				switch {
				case run == 1 && !killed:
					t.Fatalf("the first run was not killed at %s: %v\n%s", c.point, err, tail(string(out)))
				case run == 2 && err != nil:
					t.Fatalf("the second run failed: %v\n%s", err, tail(string(out)))
				}
			}
			e := newEnvAt(t, dataDir, t0.Add(3*time.Hour), envOptions{manual: true})
			dropped := e.discardHits("dimse")["localizer"].Files + e.discardHits("xfer")["localizer"].Files
			var archived int64
			for _, r := range e.receptions() {
				archived += r.Counts.FilesArchived
			}
			if dropped != c.dropped || archived != c.archived {
				t.Errorf("after a kill at %s: %d counted dropped and %d archived, want %d and %d", c.point, dropped, archived, c.dropped, c.archived)
			}
			if n := e.incomingFiles(); n != 0 || len(e.places()) != 0 {
				t.Errorf("after a kill at %s: %d files and the places %q are left, want none", c.point, n, e.places())
			}
		})
	}
}
