// SPDX-License-Identifier: Apache-2.0

package correct

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// choosingStore is a storage that says it keeps versions as its purges
// setting says (VersionChooser), and records every choice a purge passes
// it; the bytes go to the directory store under it.
type choosingStore struct {
	blob.Store
	purges *atomic.Bool
	mu     *sync.Mutex
	chosen *[]bool
	plain  *atomic.Int64
}

// PurgesVersions implements blob.VersionChooser.
func (s choosingStore) PurgesVersions() bool { return s.purges.Load() }

// Purge counts a purge made with no choice.
func (s choosingStore) Purge(ctx context.Context, key string) ([]blob.Removal, error) {
	s.plain.Add(1)
	return s.Store.Purge(ctx, key)
}

// PurgeChosen implements blob.VersionChooser, recording the choice.
func (s choosingStore) PurgeChosen(ctx context.Context, key string, versions bool) ([]blob.Removal, error) {
	s.mu.Lock()
	*s.chosen = append(*s.chosen, versions)
	s.mu.Unlock()
	return s.Store.Purge(ctx, key)
}

// PurgeOlderChosen implements blob.VersionChooser: a directory keeps no
// older versions.
func (s choosingStore) PurgeOlderChosen(context.Context, string, bool) ([]blob.Removal, error) {
	return nil, nil
}

// TestDeletePurgesAsItsPreviewSaid guards purge_versions taken at the
// delete, not at the purge: the delete records the storage's setting (on)
// on its series, the setting is turned off during the grace, and the purge
// still asks the storage to remove every version of each object, by the
// per-call choice, never by the storage's setting of the day.
func TestDeletePurgesAsItsPreviewSaid(t *testing.T) {
	r := newRig(t, false)
	r.archive(studyFiles[:2]...)
	var purges atomic.Bool
	purges.Store(true)
	var mu sync.Mutex
	var chosen []bool
	var plain atomic.Int64
	st := choosingStore{Store: r.storage, purges: &purges, mu: &mu, chosen: &chosen, plain: &plain}
	e := r.engineWith(func(c *Config) {
		c.OpenStorage = func(context.Context, string) (blob.Store, error) { return st, nil }
	})
	patient := r.seriesList()[0].PatientLabel
	c, err := r.deleteNow(e, tenant.CorrectionTarget{Patient: patient})
	if err != nil {
		t.Fatal(err)
	}
	seriesList, err := r.p.CorrectionSeries(r.ctx, c.ID)
	if err != nil || len(seriesList) == 0 {
		t.Fatalf("the delete's series: %v (%v)", seriesList, err)
	}
	for _, s := range seriesList {
		if !s.PurgeVersions {
			t.Errorf("the delete recorded purge_versions off on series %s; the storage said on", s.SeriesUID)
		}
	}
	purges.Store(false)
	if _, err := e.PurgeNow(r.ctx, c.ID, r.audit(), nil); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(chosen) == 0 || plain.Load() != 0 {
		t.Fatalf("the purge made %d chosen and %d plain purges, want every one chosen", len(chosen), plain.Load())
	}
	for i, v := range chosen {
		if !v {
			t.Fatalf("purge %d kept older versions, as the setting turned off since says; the delete recorded on", i)
		}
	}
}
