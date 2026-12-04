// SPDX-License-Identifier: Apache-2.0

package send

import (
	"context"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// coldStorages is storages with one object held in a tier the storage
// cannot read at once.
type coldStorages struct {
	storages
	cold string
}

// Open answers the cold object not online, every other as storages does.
func (s coldStorages) Open(ctx context.Context, obj checkedread.Object, offset, length int64) (checkedread.Opened, error) {
	if obj.Key == s.cold {
		return checkedread.Opened{}, fault.Wrap(fault.Unavailable, blob.ErrNotOnline, "the test's object is in a cold tier")
	}
	return s.storages.Open(ctx, obj, offset, length)
}

// TestAColdInstanceIsListedNotOnline guards an instance its storage holds
// cold: the send lists it not_online at its first meeting and sends the
// others, the job ending partial after one attempt, rather than failing the
// unit's attempts on it until they run out; and it is not counted as data
// loss.
func TestAColdInstanceIsListedNotOnline(t *testing.T) {
	f := newFixture(t)
	peer := &dimsePeer{}
	addr := startPeer(t, peer)
	files := generated(t, 3, 64<<10)
	f.archive("stu-1", seriesFiles{"mr", files})
	cold := uidOf(t, files[1])
	f.addDIMSE("peer", addr)
	job := f.createJob("peer", "stu-1")
	cfg := f.config()
	cfg.OpenStorages = func(string, tenant.Pipeline) Storages {
		return coldStorages{storages: storages{s: f.store}, cold: f.keys[cold]}
	}
	s := f.start(cfg)
	j := f.waitJob(s, job.ID, 30*time.Second, ended)
	if j.State != tenant.JobPartial || j.Counts.InstancesSent != 2 || j.Counts.InstancesRefused != 1 {
		t.Fatalf("job %s %+v, want partial with 2 sent and the cold one listed", j.State, j.Counts)
	}
	fl := f.failures(job.ID)
	if len(fl) != 1 || fl[0].SOPInstanceUID != cold || fl[0].Code != tenant.FailureNotOnline || fl[0].Detail != detailNotOnline {
		t.Fatalf("failures %+v, want not_online of the cold instance", fl)
	}
	peer.mu.Lock()
	defer peer.mu.Unlock()
	if peer.count[cold] != 0 {
		t.Errorf("the peer answered the cold instance %d times", peer.count[cold])
	}
}
