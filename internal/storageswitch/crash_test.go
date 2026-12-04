// SPDX-License-Identifier: Apache-2.0

//go:build interrupt

package storageswitch

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// TestCrashSwitchChild is the body of the process the crash test stops: it
// opens the tenant the parent made, begins the switch of "main" to "copy"
// and waits for its end, which the step named by the environment prevents.
// Run alone it does nothing.
func TestCrashSwitchChild(t *testing.T) {
	d, ok := testkit.CrashChild()
	if !ok {
		t.Skip("the body of a process TestCrashSwitch starts")
	}
	f := openFixture(t, d, false)
	f.seq.Store(1 << 20) // Ids the parent's fixture never made.
	s := f.switcher(f.config())
	sw, err := s.Begin(f.ctx, f.request(f.preview(s, true).Confirm))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(f.ctx, 30*time.Second)
	defer cancel()
	if _, err := s.Wait(ctx, sw.ID); err != nil {
		t.Fatal(err)
	}
}

// TestCrashSwitch guards a switch against a server that dies at each of its
// durable steps. Before the places are swapped, the next start refuses the
// switch ("server restarted"): the primary's name still names its own place,
// the generation is unchanged, every instance still reads, byte for byte,
// from that place, and writes are admitted again. Once the swap committed,
// the next start finishes the switch: the places are swapped under their
// names and every instance reads from the new primary. In neither case does
// the catalog change, and no object is removed from either place. It fails
// when a crash point is removed, because the child then ends normally
// instead of with the interruption status.
func TestCrashSwitch(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a process")
	}
	for _, step := range []string{"pausing", "draining", "owning", "owner-taken", "swapped"} {
		t.Run(step, func(t *testing.T) {
			d := t.TempDir()
			f := openFixture(t, d, true)
			f.archive(1, "ser-1", 3)
			f.archive(2, "ser-2", 2)
			f.attach()
			f.replicate()
			f.inStep()
			before := f.catalog()
			keysBefore := [2][]string{listKeys(t, f, "main"), listKeys(t, f, "copy")}
			testkit.Crash(t, "TestCrashSwitchChild", "switch:swap:"+step, d)
			s := f.switcher(f.config()) // Recover runs, as at a server's start.
			sw, found, err := f.p.LastSwitch(f.ctx, "main")
			if err != nil || !found {
				t.Fatalf("no switch recorded after the stop: %v, found %v", err, found)
			}
			primary, err := f.p.Storage(f.ctx, "main")
			if err != nil {
				t.Fatal(err)
			}
			replica, err := f.p.Storage(f.ctx, "copy")
			if err != nil {
				t.Fatal(err)
			}
			if step == "swapped" {
				if sw.State != tenant.SwitchDone || primary.Directory.Path != "copy" || replica.Directory.Path != "main" || primary.SwitchGeneration != 1 {
					t.Fatalf("after the restart the switch is %+v, the primary %+v and the replica %+v; want done with the places swapped", sw, primary, replica)
				}
			} else {
				if sw.State != tenant.SwitchRefused || sw.Refusal != tenant.RefusalRestarted || primary.Directory.Path != "main" ||
					replica.Directory.Path != "copy" || primary.SwitchGeneration != 0 {
					t.Fatalf("after the restart the switch is %+v, the primary %+v and the replica %+v; want refused as restarted with the places as they were",
						sw, primary, replica)
				}
				if _, err := s.Gate().Enter(f.ctx, "main"); err != nil {
					t.Errorf("a write to the primary is still refused after the restart: %v", err)
				}
			}
			after := f.catalog()
			if !reflect.DeepEqual(before, after) {
				t.Errorf("the catalog changed:\nbefore %+v\nafter  %+v", before, after)
			}
			f.wantServed(after)
			// Nothing was removed from either place: every object a place held
			// is still there (an owner record may have been added).
			for i, name := range []string{"main", "copy"} {
				have := map[string]bool{}
				for _, k := range listKeys(t, f, name) {
					have[k] = true
				}
				for _, k := range keysBefore[i] {
					if !have[k] {
						t.Errorf("the place %s lost %s", name, k)
					}
				}
			}
		})
	}
}

// listKeys returns every key of the place whose directory is path.
func listKeys(t *testing.T, f *fixture, path string) []string {
	t.Helper()
	var out []string
	opts := blob.ListOptions{}
	for {
		page, err := f.place(path).List(f.ctx, opts)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, page.Keys...)
		if page.Next == "" {
			return out
		}
		opts.Token = page.Next
	}
}
