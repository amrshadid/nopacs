// SPDX-License-Identifier: Apache-2.0

package deidjob

import (
	"context"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// coldStorages is storages whose every object is held in a tier the
// storage cannot read at once.
type coldStorages struct{ storages }

// Open answers every object not online.
func (coldStorages) Open(context.Context, checkedread.Object, int64, int64) (checkedread.Opened, error) {
	return checkedread.Opened{}, fault.Wrap(fault.Unavailable, blob.ErrNotOnline, "the test's object is in a cold tier")
}

// TestAColdFileIsListedNotOnline guards files their storage holds cold: a
// deid job lists each not_online at its first meeting and ends, rather than
// failing its unit's attempts on them until they run out.
func TestAColdFileIsListedNotOnline(t *testing.T) {
	f := newFixture(t)
	ref := f.storeVersion("research", basicProfile())
	f.rawStudy()
	cfg := f.config()
	cfg.OpenStorages = func(string, tenant.Pipeline) Storages { return coldStorages{storages{s: f.store}} }
	s := f.start(cfg)
	j := f.createDeid(tenant.DeidDryRun, ref, "stu-raw")
	s.Poke("lab")
	j = f.waitJob(s, j.ID, 30*time.Second, ended)
	if !j.State.Ended() || j.Counts.InstancesRefused != 5 {
		t.Fatalf("cold files: %s %+v, want the job ended with the five listed", j.State, j.Counts)
	}
	fl := f.failures(j.ID)
	if len(fl) != 5 {
		t.Fatalf("failures %+v, want five", fl)
	}
	for _, x := range fl {
		if x.Code != tenant.FailureNotOnline || x.Detail != detailNotOnline {
			t.Errorf("a cold file is listed %+v, want not_online", x)
		}
	}
}
