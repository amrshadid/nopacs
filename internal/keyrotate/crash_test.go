// SPDX-License-Identifier: Apache-2.0

//go:build interrupt

package keyrotate

import (
	"testing"

	"github.com/amrshadid/nopacs/internal/testkit"
)

// TestCrashRotateChild is the body of the process the crash test stops: it
// rotates the installation the parent made, and ends at the step named by
// the environment. Run alone it does nothing.
func TestCrashRotateChild(t *testing.T) {
	dir, ok := testkit.CrashChild()
	if !ok {
		t.Skip("the body of a process TestCrashRotate starts")
	}
	mustRotate(openRig(t, dir))
}

// TestCrashRotate guards a rotation whose process dies at each durable step
// and inside a tenant's transaction: every value still opens with the key
// file as it was left, each database is whole under one version, and
// rotating again seals the rest under the version the file already holds.
func TestCrashRotate(t *testing.T) {
	for _, c := range []struct {
		step string
		// lab and ward are the version each tenant's values are under
		// after the process ended.
		lab, ward uint32
	}{
		{"keyfile:rotate:added", 1, 1},
		{"keyfile:rotate:master", 1, 1},
		{"keyfile:rotate:resealing", 1, 1},
		{"keyfile:rotate:tenant", 2, 1},
	} {
		t.Run(c.step, func(t *testing.T) {
			backends(t, func(t *testing.T, postgres bool) {
				r := newRig(t, postgres, "lab", "ward")
				testkit.Crash(t, "TestCrashRotateChild", c.step, r.cfg.DataDir)
				r.opensAll()
				rep, err := Status(r.ctx, r.cfg)
				r.ok("Status", err)
				for i, want := range []uint32{c.lab, c.ward} {
					if d := rep.Databases[i+1]; len(d.Values) != 1 || d.Values[want] != tenantValues {
						t.Errorf("tenant %s: %s; want %d under version %d", d.Tenant, d.Text(), tenantValues, want)
					}
				}
				res := mustRotate(r)
				if res.Added || res.Version != 2 {
					t.Errorf("added %v, version %d; want version 2 finished", res.Added, res.Version)
				}
				wantVersions(t, res.After, 2)
				r.opensAll()
			})
		})
	}
}
