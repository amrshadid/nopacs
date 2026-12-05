// SPDX-License-Identifier: Apache-2.0

package correct

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// heldVersion is a storage whose first instance object a legal hold keeps: a
// purge answers it retained with no end to the retention, and each version
// purge after it says so again until the hold is lifted.
type heldVersion struct {
	blob.Store
	mu     sync.Mutex
	held   string
	lifted bool
	tries  int
}

// Purge implements blob.Store.
func (s *heldVersion) Purge(ctx context.Context, key string) ([]blob.Removal, error) {
	s.mu.Lock()
	first := s.held == "" && strings.HasSuffix(key, ".dcm")
	if first {
		s.held = key
	}
	s.mu.Unlock()
	if first {
		return []blob.Removal{{Version: "v1", Disposition: blob.Retained}}, nil
	}
	return s.Store.Purge(ctx, key)
}

// PurgeOlder implements blob.VersionPurger: none older.
func (s *heldVersion) PurgeOlder(context.Context, string) ([]blob.Removal, error) { return nil, nil }

// PurgeVersion implements blob.VersionPurger.
func (s *heldVersion) PurgeVersion(ctx context.Context, key, version string) (blob.Removal, error) {
	s.mu.Lock()
	s.tries++
	lifted := s.lifted
	s.mu.Unlock()
	if !lifted {
		return blob.Removal{Version: version, Disposition: blob.Retained}, nil
	}
	if _, err := s.Store.Purge(ctx, key); err != nil {
		return blob.Removal{}, err
	}
	return blob.Removal{Version: version, Disposition: blob.Removed}, nil
}

// TestAVersionUnderAHoldIsRetriedOnceTheHoldIsLifted guards a version a
// storage keeps under a legal hold, which states no end to its retention:
// it is asked again by later passes, no sooner than the retry interval
// after the last ask, and removed once the hold is lifted; without the
// retry it stays on the storage for good while the delete counts it
// retained.
func TestAVersionUnderAHoldIsRetriedOnceTheHoldIsLifted(t *testing.T) {
	r := newRig(t, false)
	r.archive(crashFiles...)
	s := r.seriesWith(2)
	st := &heldVersion{Store: r.storage}
	open := func(context.Context, string) (blob.Store, error) { return st, nil }
	e := r.engineWith(func(cfg *Config) { cfg.OpenStorage = open })
	c, err := r.deleteNow(e, tenant.CorrectionTarget{Patient: s.PatientLabel, Study: s.StudyLabel, Series: s.Label})
	if err != nil {
		t.Fatal(err)
	}
	p, err := e.PurgeNow(r.ctx, c.ID, r.audit(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if p.State != record.StatePurged || len(p.Dispositions) != 1 || p.Dispositions[0].Retained != 1 {
		t.Fatalf("the purged delete is %+v, want one object retained", p.Dispositions)
	}
	if _, err := e.PurgeDue(r.ctx); err != nil || st.tries != 0 {
		t.Fatalf("a pass right after the purge asked %d times, %v; want none", st.tries, err)
	}
	pass := func(after time.Duration) {
		t.Helper()
		later := r.engineWith(func(cfg *Config) { cfg.OpenStorage, cfg.Now = open, shifted(after) })
		if _, err := later.PurgeDue(r.ctx); err != nil {
			t.Fatal(err)
		}
	}
	pass(tenant.RetainedRetryInterval + time.Minute)
	if st.tries != 1 {
		t.Fatalf("a pass after the retry interval asked %d times, want 1", st.tries)
	}
	if got := r.state(c.ID); got.Dispositions[0].Retained != 1 {
		t.Fatalf("a version still held counts %+v, want it retained", got.Dispositions)
	}
	pass(tenant.RetainedRetryInterval + 2*time.Minute)
	if st.tries != 1 {
		t.Fatalf("a pass a minute after the last ask asked again: %d asks", st.tries)
	}
	st.mu.Lock()
	st.lifted = true
	st.mu.Unlock()
	pass(2*tenant.RetainedRetryInterval + 5*time.Minute)
	if st.tries != 2 {
		t.Fatalf("the pass after the hold was lifted made %d asks in all, want 2", st.tries)
	}
	got := r.state(c.ID)
	if got.State != record.StatePurged || got.Dispositions[0].Retained != 0 || got.Dispositions[0].Removed != p.Dispositions[0].Removed+1 {
		t.Fatalf("after the hold was lifted the delete counts %+v", got.Dispositions)
	}
}
