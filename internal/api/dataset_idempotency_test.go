// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"strings"
	"sync"
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestCreateDatasetAnswersItsIdempotencyKey guards a snapshot made once for a
// request sent again with its key after a lost answer: the second answer is
// the first's snapshot (same id and digest), the tenant holds one snapshot,
// another request under the key is refused IDEMPOTENCY_KEY_REUSED, and
// another key makes a snapshot of its own.
func TestCreateDatasetAnswersItsIdempotencyKey(t *testing.T) {
	t.Parallel()
	c := newCorrectionArchive(t)
	as := c.as(c.lab1Operator)
	mk := func(key, description string) outcome {
		return c.createDataset(c.lab1Operator, func(r *v1.CreateDatasetRequest) {
			r.IdempotencyKey, r.Description = key, description
		})
	}
	snapshots := func() int {
		l := mustCall[*v1.ListDatasetsResponse](t, "list", call(as.datasets.ListDatasets, &v1.ListDatasetsRequest{Tenant: "lab1"}))
		return len(l.GetDatasets())
	}
	first := mustCall[*v1.CreateDatasetResponse](t, "first", mk("d-1", "a trial"))
	again := mustCall[*v1.CreateDatasetResponse](t, "again", mk("d-1", "a trial"))
	if first.GetDataset().GetId() == "" || again.GetDataset().GetId() != first.GetDataset().GetId() ||
		again.GetDataset().GetDigest() != first.GetDataset().GetDigest() {
		t.Errorf("the request sent again answered %v, want the first snapshot %v", again.GetDataset(), first.GetDataset())
	}
	if n := snapshots(); n != 1 {
		t.Errorf("the tenant holds %d snapshots after a repeat, want 1", n)
	}
	if o := mk("d-1", "another trial"); connect.CodeOf(o.err) != connect.CodeFailedPrecondition || !strings.Contains(o.message(), "IDEMPOTENCY_KEY_REUSED") {
		t.Errorf("another request under the first key: %v, want FAILED_PRECONDITION with IDEMPOTENCY_KEY_REUSED", o.err)
	}
	if n := snapshots(); n != 1 {
		t.Errorf("the tenant holds %d snapshots after a refused reuse, want 1", n)
	}
	second := mustCall[*v1.CreateDatasetResponse](t, "other key", mk("d-2", "a trial"))
	if second.GetDataset().GetId() == first.GetDataset().GetId() || snapshots() != 2 {
		t.Errorf("another key's request answered %v, want a snapshot of its own", second.GetDataset())
	}
	if o := mk("no spaces", "a trial"); connect.CodeOf(o.err) != connect.CodeInvalidArgument || !strings.Contains(o.message(), "idempotency_key") {
		t.Errorf("an idempotency key with a space: %v, want INVALID_ARGUMENT naming idempotency_key", o.err)
	}
}

// TestCreateDatasetRepeatsAtOnceAnswerOneSnapshot guards the retry that
// arrives while its first request still makes the snapshot: six calls at once
// with one caller, key and request all answer the same snapshot (id and
// digest) and the tenant holds one, none refused as busy.
func TestCreateDatasetRepeatsAtOnceAnswerOneSnapshot(t *testing.T) {
	t.Parallel()
	c := newCorrectionArchive(t)
	const n = 6
	out := make([]outcome, n)
	var wg sync.WaitGroup
	for i := range out {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[i] = c.createDataset(c.lab1Operator, func(r *v1.CreateDatasetRequest) {
				r.IdempotencyKey, r.Description = "d-race", "a trial"
			})
		}()
	}
	wg.Wait()
	var id, digest string
	for i, o := range out {
		got := mustCall[*v1.CreateDatasetResponse](t, "call", o).GetDataset()
		if i == 0 {
			id, digest = got.GetId(), got.GetDigest()
		}
		if got.GetId() == "" || got.GetId() != id || got.GetDigest() != digest {
			t.Errorf("call %d answered %v, want the snapshot %s with digest %s", i, got, id, digest)
		}
	}
	l := mustCall[*v1.ListDatasetsResponse](t, "list", call(c.as(c.lab1Operator).datasets.ListDatasets, &v1.ListDatasetsRequest{Tenant: "lab1"}))
	if len(l.GetDatasets()) != 1 {
		t.Errorf("the tenant holds %d snapshots, want 1", len(l.GetDatasets()))
	}
}
