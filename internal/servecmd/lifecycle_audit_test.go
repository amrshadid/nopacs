// SPDX-License-Identifier: Apache-2.0

package servecmd_test

import (
	"context"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"

	"github.com/amrshadid/nopacs/internal/auditmsg"
	"github.com/amrshadid/nopacs/internal/driver/sqlite"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/servecmd"
)

// TestServeWritesItsStartAndStopToTheAudit guards the two entries of the
// server's own life: one when it serves and one when it begins to stop, each
// once, made by the server, in that order, in the installation's log, which a
// clean stop leaves sealed with them in it.
func TestServeWritesItsStartAndStopToTheAudit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("stopping the real server cleanly needs SIGTERM, which Windows cannot send")
	}
	if testing.Short() {
		t.Skip("runs a server process; left out under -short")
	}
	dir := shortDir(t)
	if _, err := run(t, nil, "init", "--data-dir", dir); err != nil {
		t.Fatal(err)
	}
	c := startChildEnv(t, []string{childRealEnv + "=1"}, "serve", "--data-dir", dir)
	waitServing(t, dir, c)
	if err := c.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if code := childExit(t, c); code != 0 {
		t.Fatalf("serve exited %d\n%s", code, c.stderr.String())
	}
	ctx := context.Background()
	m, err := sqlite.OpenMaster(ctx, filepath.Join(dir, servecmd.MasterFileName))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = m.Close() }()
	var times [2]int64
	for i, method := range []string{auditmsg.MethodServerStarted, auditmsg.MethodServerStopped} {
		es, _, err := m.ListAudit(ctx, master.AuditFilter{Method: method}, master.Page{Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		if len(es) != 1 {
			t.Fatalf("%d entries of %s, want 1\n%s", len(es), method, c.stderr.String())
		}
		e := es[0]
		if e.LocalUser != "server" || e.Outcome != master.OutcomeDone || e.KeyID != "" {
			t.Errorf("%s entry = %+v, want one the server made", method, e)
		}
		if !e.Sealed {
			t.Errorf("%s entry is not sealed after a clean stop", method)
		}
		times[i] = e.Time.UnixNano()
	}
	if times[0] > times[1] {
		t.Errorf("the stop (%d) is before the start (%d)", times[1], times[0])
	}
}
