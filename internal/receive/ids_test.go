package receive

import (
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/receive/sidecar"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestSidecarsNameTheCatalogsIDs guards the ids a scan's metadata names
// when two receptions of one study, each with a series of its own, both
// read a catalog without the study's session and write their metadata
// before either commits: each gave the session an id of its own, the first
// commit makes the session with its id, and the second commit is refused
// (tenant.ErrCatalogIDsMoved), reads the catalog again and writes its
// metadata again with the session's and subject's ids the catalog holds.
// So every scan's metadata names the ids its catalog rows have, which a
// rebuild from the storage gives them again.
func TestSidecarsNameTheCatalogsIDs(t *testing.T) {
	first, second := make(chan struct{}), make(chan struct{})
	releaseFirst, releaseSecond := make(chan struct{}), make(chan struct{})
	freeFirst, freeSecond := sync.OnceFunc(func() { close(releaseFirst) }), sync.OnceFunc(func() { close(releaseSecond) })
	var hits atomic.Int32
	e := newEnv(t, envOptions{hook: func(p string) {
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
		scans, _ := e.store.ListScans(e.ctx, tenant.ScanFilter{Order: tenant.OrderNewest}, master.Page{Limit: 10})
		return len(scans.Items) == 1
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
	scans, err := e.store.ListScans(e.ctx, tenant.ScanFilter{Order: tenant.OrderNewest}, master.Page{Limit: 10})
	if err != nil || len(scans.Items) != 2 {
		t.Fatalf("the catalog holds %v, %v; want the study's two scans", scans.Items, err)
	}
	if scans.Items[0].SessionID != scans.Items[1].SessionID || scans.Items[0].SubjectID != scans.Items[1].SubjectID {
		t.Fatalf("the two scans of one session name the sessions %s and %s", scans.Items[0].SessionID, scans.Items[1].SessionID)
	}
	for _, sc := range scans.Items {
		p := label.Path{Subject: sc.SubjectLabel, Session: sc.SessionLabel, Scan: sc.Label}
		got := headerIDs(t, e.storeOf("main"), p)
		if want := (tenant.CatalogIDs{Subject: sc.SubjectID, Session: sc.SessionID, Scan: sc.ID}); got != want {
			t.Errorf("the metadata of %v names the ids %+v, the catalog gives %+v", p, got, want)
		}
	}
}

// headerIDs reads the ids the metadata of the scan at p names.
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
	if r.Scan() == nil {
		t.Fatalf("the metadata of %s has no version 3 header", strings.Join([]string{p.Subject, p.Session, p.Scan}, "/"))
	}
	return r.Scan().IDs.Tenant()
}
