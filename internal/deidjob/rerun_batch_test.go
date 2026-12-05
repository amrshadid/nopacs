// SPDX-License-Identifier: Apache-2.0

package deidjob

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// batchReviser is a fakeReviser that also publishes a series' revisions
// together, recording each batch and answering it as answer says (nil for
// published).
type batchReviser struct {
	fakeReviser
	bmu     sync.Mutex
	batches [][]Revision
	refuse  func(rs []Revision) error
}

// ReviseSeries implements SeriesReviser.
func (b *batchReviser) ReviseSeries(_ context.Context, rs []Revision) error {
	b.bmu.Lock()
	b.batches = append(b.batches, rs)
	b.bmu.Unlock()
	if b.refuse != nil {
		return b.refuse(rs)
	}
	return nil
}

// batched returns the batches asked so far.
func (b *batchReviser) batched() [][]Revision {
	b.bmu.Lock()
	defer b.bmu.Unlock()
	return append([][]Revision(nil), b.batches...)
}

// textIn reads a top-level element's text from a file, its padding removed.
func textIn(t *testing.T, b []byte, at tag.Tag) string {
	t.Helper()
	h, err := header.ReadWithin(bytes.NewReader(b), int64(len(b)), header.MaxHeader)
	if err != nil {
		t.Fatal(err)
	}
	ds, _, _, err := h.Dataset(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	elem, ok := ds.Get(at)
	if !ok {
		return ""
	}
	v, _ := elem.Bytes()
	return strings.TrimRight(string(v), "\x00 ")
}

// ctSeries are the four CT images of one series the batch tests archive.
var ctSeries = []string{"ct5n-2062.dcm", "ct5n-2392.dcm", "ct5n-2693.dcm", "ct5n-3023.dcm"}

// TestRerunPublishesASeriesInOneBatch guards the batch publish: with a
// Reviser that publishes a series' revisions together, the four CT images
// a newer version changes are asked for in one batch, none one by one, the
// MR image of another series in none; every new file holds the series'
// patient label as its Patient ID, which the older version left empty; and
// the job records all four revised.
func TestRerunPublishesASeriesInOneBatch(t *testing.T) {
	f := newFixture(t)
	ref := f.storeVersion("research", basicProfile())
	f.deidStudy("stu-1", ref, map[string][]string{"ct": ctSeries, "mr": {"MR_small.dcm"}}, nil)
	newer := f.storeVersion("research", withRules(kwRule("kvp", "KVP", removeAct)))
	rev := &batchReviser{}
	s := f.start(withReviser(f.config(), rev))
	j := f.createDeid(tenant.DeidRerun, newer, "stu-1")
	s.Poke("lab")
	j = f.waitJob(s, j.ID, 30*time.Second, ended)
	if j.State != tenant.JobDone || j.Counts.InstancesSent != 5 || j.Counts.InstancesRefused != 0 {
		t.Fatalf("the re-run ended %s with %+v (failures %+v), want done: 5 passed", j.State, j.Counts, f.failures(j.ID))
	}
	batches := rev.batched()
	if len(batches) != 1 || len(batches[0]) != 4 || len(rev.revisions()) != 0 {
		t.Fatalf("%d batches (sizes %v) and %d revisions one by one, want one batch of 4 and none alone", len(batches), sizes(batches),
			len(rev.revisions()))
	}
	for _, r := range batches[0] {
		if r.Target.Series != "ct" || holdsKVP(t, r.File) {
			t.Errorf("a batched revision is of %+v, KVP kept %v", r.Target, holdsKVP(t, r.File))
		}
		if id := textIn(t, r.File, tag.New(0x0010, 0x0020)); id != "pat-01" {
			t.Errorf("a new revision's Patient ID is %q, want the series' patient label", id)
		}
	}
	if n := f.tallies(j.ID)["rerun|revised"]; n != 4 {
		t.Errorf("tally rerun|revised = %d, want 4", n)
	}
}

// sizes returns the length of each batch.
func sizes(bs [][]Revision) []int {
	out := make([]int, len(bs))
	for i, b := range bs {
		out[i] = len(b)
	}
	return out
}

// TestRerunPublishesARefusedBatchOneByOne guards the fallback: a batch
// refused because one instance is held is published again instance by
// instance, each a batch of one (an edit of some of the series' instances,
// which an earlier batch of the series does not hold off), so the held one
// alone is refused with its fixed reason and the other three are revised.
func TestRerunPublishesARefusedBatchOneByOne(t *testing.T) {
	f := newFixture(t)
	ref := f.storeVersion("research", basicProfile())
	files := f.deidStudy("stu-1", ref, map[string][]string{"ct": ctSeries}, nil)
	newer := f.storeVersion("research", withRules(kwRule("kvp", "KVP", removeAct)))
	_, _, held := uidsOf(t, files[ctSeries[1]])
	rev := &batchReviser{refuse: func(rs []Revision) error {
		for _, r := range rs {
			if r.Target.Instance == held {
				return fault.Wrap(fault.Precondition, tenant.ErrHeld, "a hold covers it")
			}
		}
		return nil
	}}
	s := f.start(withReviser(f.config(), rev))
	j := f.createDeid(tenant.DeidRerun, newer, "stu-1")
	s.Poke("lab")
	j = f.waitJob(s, j.ID, 30*time.Second, ended)
	if b := rev.batched(); len(b) != 5 || len(b[0]) != 4 || len(b[1]) != 1 || len(b[4]) != 1 || len(rev.revisions()) != 0 {
		t.Fatalf("batches of %v and %d revisions alone, want one of 4 then one of each instance", sizes(b), len(rev.revisions()))
	}
	if x := f.failures(j.ID)[held]; x.Code != tenant.FailureWouldHold || x.Detail != detailHeldByHold || j.Counts.InstancesRefused != 1 {
		t.Errorf("the held instance: %+v (counts %+v), want it alone refused as %q", x, j.Counts, detailHeldByHold)
	}
	if n := f.tallies(j.ID)["rerun|revised"]; n != 3 {
		t.Errorf("tally rerun|revised = %d, want 3", n)
	}
}

// TestRerunRecordsNothingOfABatchItCouldNotPublish guards the order of
// publish and record: a batch that fails for a cause that passes is
// recorded as nothing (no instance counted), and the job, tried again,
// publishes the series once and ends done.
func TestRerunRecordsNothingOfABatchItCouldNotPublish(t *testing.T) {
	f := newFixture(t)
	ref := f.storeVersion("research", basicProfile())
	f.deidStudy("stu-1", ref, map[string][]string{"ct": ctSeries}, nil)
	newer := f.storeVersion("research", withRules(kwRule("kvp", "KVP", removeAct)))
	var counted []int64
	rev := &batchReviser{}
	var once sync.Once
	failedOnce := make(chan struct{})
	id := f.createDeid(tenant.DeidRerun, newer, "stu-1").ID
	rev.refuse = func([]Revision) error {
		failed := false
		once.Do(func() {
			got, err := f.p.Job(f.ctx, id)
			if err != nil {
				t.Error(err)
			}
			counted = append(counted, got.Counts.InstancesSent+got.Counts.InstancesRefused+got.Counts.InstancesWarned)
			failed = true
		})
		if failed {
			defer close(failedOnce)
			return fault.New(fault.Unavailable, "the storage is down")
		}
		return nil
	}
	s := f.start(withReviser(f.config(), rev))
	s.Poke("lab")
	select {
	case <-failedOnce:
	case <-time.After(30 * time.Second):
		t.Fatal("the re-run asked for no batch")
	}
	// The unit gives itself back after the failure; its next attempt is
	// due after the first retry delay, which the clock is moved past.
	time.Sleep(300 * time.Millisecond)
	f.clock.off.Add(int64(tenant.RetryDelay(1) + time.Second))
	j := f.waitJob(s, id, 30*time.Second, ended)
	if j.State != tenant.JobDone || j.Counts.InstancesSent != 4 {
		t.Fatalf("the re-run ended %s with %+v, want done with 4", j.State, j.Counts)
	}
	if len(counted) != 1 || counted[0] != 0 {
		t.Fatalf("instances counted when the batch was first asked: %v, want none", counted)
	}
	if b := rev.batched(); len(b) != 2 || len(b[1]) != 4 || len(rev.revisions()) != 0 {
		t.Fatalf("batches %v and revisions one by one %v, want the failed batch then one of 4", sizes(b), rev.revisions())
	}
}

// TestRerunHashesWhatTheOlderKeptWithTheTenantKeys guards keyed tightening
// in a re-run: an older version that kept Filter Type and a newer that
// hashes it give each image a new revision whose Filter Type is the hash a
// reception under the newer version writes with the tenant's keys; without
// the tenant's hash key the same images are refused as needing the
// original, and nothing is published.
func TestRerunHashesWhatTheOlderKeptWithTheTenantKeys(t *testing.T) {
	filter := tag.New(0x0018, 0x1160)
	olderDoc := withRules(kwRule("filter", "FilterType", keepAct))
	newerDoc := withRules(kwRule("filter", "FilterType", hashAct))
	for _, keyed := range []bool{true, false} {
		f := newFixture(t)
		older := f.storeVersion("research", olderDoc)
		s := seriesFiles{label: "ct", profile: older}
		for _, n := range ctSeries[:2] {
			s.files = append(s.files, deidentify(t, corpus(t, n), olderDoc, older))
		}
		f.archive("stu-1", s)
		newer := f.storeVersion("research", newerDoc)
		cfg := f.config()
		if keyed {
			cfg.HashKey = func(context.Context, string) ([]byte, error) { return bytes.Clone(tenantKeys.Hash), nil }
		}
		rev := &fakeReviser{}
		sup := f.start(withReviser(cfg, rev))
		j := f.createDeid(tenant.DeidRerun, newer, "stu-1")
		sup.Poke("lab")
		j = f.waitJob(sup, j.ID, 30*time.Second, ended)
		if !keyed {
			if len(rev.revisions()) != 0 || j.Counts.InstancesRefused != 2 {
				t.Errorf("without the hash key: %d revisions, counts %+v (failures %+v), want none and 2 refused", len(rev.revisions()), j.Counts,
					f.failures(j.ID))
			}
			continue
		}
		if len(rev.got) != 2 {
			t.Fatalf("with the tenant's keys: %d revisions (failures %+v), want 2", len(rev.got), f.failures(j.ID))
		}
		want := map[string]string{}
		for _, n := range ctSeries[:2] {
			direct := deidentify(t, corpus(t, n), newerDoc, newer)
			_, _, uid := uidsOf(t, direct)
			want[uid] = textIn(t, direct, filter)
		}
		for _, r := range rev.got {
			got := textIn(t, r.File, filter)
			if got == "" || got != want[r.Target.Instance] {
				t.Errorf("Filter Type after the re-run is %q, want %q as a reception under the newer version writes it", got, want[r.Target.Instance])
			}
		}
	}
}
