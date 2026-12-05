// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"bytes"
	"crypto/sha256"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/manifest"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/receive/sidecar"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/tenantkey"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// TestSidecarsNameTheCatalogsIDs guards the ids a series' metadata names
// when two receptions of one study, each with a series of its own, both
// read a catalog without the Study Instance UID's study and write their metadata
// before either commits: each gave the study an id of its own, the first
// commit makes the study with its id, and the second commit is refused
// (tenant.ErrCatalogIDsMoved), reads the catalog again and writes its
// metadata again with the study's and patient's ids the catalog holds.
// So every series' metadata names the ids its catalog rows have, which a
// rebuild from the storage gives them again, and its manifest is sealed
// again beside the metadata written again, the catalog naming that
// manifest, so a rebuild takes the series rather than leaving it out.
func TestSidecarsNameTheCatalogsIDs(t *testing.T) {
	keys := testkit.InstallationKeys(t)
	first, second := make(chan struct{}), make(chan struct{})
	releaseFirst, releaseSecond := make(chan struct{}), make(chan struct{})
	freeFirst, freeSecond := sync.OnceFunc(func() { close(releaseFirst) }), sync.OnceFunc(func() { close(releaseSecond) })
	var hits atomic.Int32
	e := newEnv(t, envOptions{keys: keys, hook: func(p string) {
		if p != "archive.before-commit" {
			return
		}
		// The first two commits are held, each after its metadata is
		// written; a commit tried again passes.
		switch hits.Add(1) {
		case 1:
			close(first)
			<-releaseFirst
		case 2:
			close(second)
			<-releaseSecond
		}
	}})
	t.Cleanup(freeFirst)
	t.Cleanup(freeSecond)
	wait := func(what string, ch chan struct{}) {
		e.waitReal(what, time.Second, func() bool {
			select {
			case <-ch:
				return true
			default:
				return false
			}
		})
	}
	e.send("ct2n-6293.dcm", "ct2n-6924.dcm")
	wait("the first reception to reach its commit", first)
	e.send("ct5n-2062.dcm", "ct5n-2392.dcm")
	wait("the second reception to reach its commit", second)
	freeFirst()
	e.waitReal("the first commit", time.Second, func() bool {
		seriesList, _ := e.store.ListSeries(e.ctx, tenant.SeriesFilter{Order: tenant.OrderNewest}, master.Page{Limit: 10})
		return len(seriesList.Items) == 1
	})
	freeSecond()
	for _, r := range e.settle(2) {
		if !done(r) {
			t.Fatalf("reception %d ended %s", r.Arrival, r.State)
		}
	}
	if hits.Load() < 3 {
		t.Errorf("the commits were tried %d times; the second, refused for its ids, is tried again", hits.Load())
	}
	key, err := tenantkey.Manifest(e.ctx, e.store, keys, sealTenant)
	if err != nil {
		t.Fatal(err)
	}
	seriesList, err := e.store.ListSeries(e.ctx, tenant.SeriesFilter{Order: tenant.OrderNewest}, master.Page{Limit: 10})
	if err != nil || len(seriesList.Items) != 2 {
		t.Fatalf("the catalog holds %v, %v; want the study's two series", seriesList.Items, err)
	}
	if seriesList.Items[0].StudyID != seriesList.Items[1].StudyID || seriesList.Items[0].PatientID != seriesList.Items[1].PatientID {
		t.Fatalf("the two series of one study name the studies %s and %s", seriesList.Items[0].StudyID, seriesList.Items[1].StudyID)
	}
	for _, sc := range seriesList.Items {
		p := label.Path{Patient: sc.PatientLabel, Study: sc.StudyLabel, Series: sc.Label}
		got := headerIDs(t, e.storeOf("main"), p)
		if want := (tenant.CatalogIDs{Patient: sc.PatientID, Study: sc.StudyID, Series: sc.ID}); got != want {
			t.Errorf("the metadata of %v names the ids %+v, the catalog gives %+v", p, got, want)
		}
		mk, _ := layout.ManifestKey(p)
		sk, _ := layout.MetadataKey(p)
		raw := readObject(t, e.storeOf("main"), mk)
		m, err := manifest.Decode(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		if err := record.VerifyManifest(m, sealTenant, key, sha256.Sum256(readObject(t, e.storeOf("main"), sk))); err != nil {
			t.Errorf("the manifest of %v is not sealed beside its metadata file: %v", p, err)
		}
		cs, err := e.store.CatalogSeries(e.ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		if cs.ManifestSHA256 != sha256.Sum256(raw) {
			t.Errorf("the catalog names another manifest of %v than the storage holds", p)
		}
	}
}

// headerIDs reads the ids the metadata of the series at p names.
func headerIDs(t *testing.T, st blob.Store, p label.Path) tenant.CatalogIDs {
	t.Helper()
	key, err := layout.MetadataKey(p)
	if err != nil {
		t.Fatal(err)
	}
	rc, err := st.Read(t.Context(), key, 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rc.Close() }()
	r := sidecar.NewReader(rc)
	if _, _, err := r.Next(); err != nil {
		t.Fatal(err)
	}
	if r.Series() == nil {
		t.Fatalf("the metadata of %s has no version 3 header", strings.Join([]string{p.Patient, p.Study, p.Series}, "/"))
	}
	return r.Series().IDs.Tenant()
}
