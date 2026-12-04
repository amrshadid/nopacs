// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"crypto/sha256"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestCommitKeepsTheSidecarsDigest guards that the commit that writes a
// series' manifest digest keeps beside it the SHA-256 of the metadata file
// put with it: the catalog's digest is that of the file on the storage, for
// every series, and a second reception into the series keeps the new file's.
func TestCommitKeepsTheSidecarsDigest(t *testing.T) {
	e := newEnv(t, envOptions{})
	e.send(studyFiles[:len(studyFiles)-1]...)
	rs := e.settle(1)
	check := func(what string) {
		t.Helper()
		for _, path := range seriesPaths(t, e, rs) {
			key, _ := layout.MetadataKey(path)
			want := tenant.SHA256(sha256.Sum256(readObject(t, e.storage, key)))
			sc, err := e.store.CatalogSeries(e.ctx, path)
			if err != nil {
				t.Fatal(err)
			}
			if sc.SidecarSHA256 != want {
				t.Errorf("%s: series %s keeps metadata digest %x; want %x, the file's on the storage", what, path.Series,
					sc.SidecarSHA256[:4], want[:4])
			}
		}
	}
	check("the first reception")
	e.send(studyFiles[len(studyFiles)-1])
	rs = e.settle(2)
	check("a second reception into the series")
}

// TestArchiveAfterALostLeaseKeepsTheDigests guards a worker whose lease is
// taken over while it writes a series: it still puts the sidecar and manifest
// (storage writes carry no fence) before its fenced commit is refused, but
// the worker that took the unit over must take the same series lock first, so
// it reads the catalog and writes both after the stale writes, never
// before them (the order of the points is what fails without the lock).
// The catalog then keeps the digests of the files on the storage; were the
// new worker to commit first, a stale sidecar or manifest put after it
// would leave the catalog naming a file the storage no longer holds.
func TestArchiveAfterALostLeaseKeepsTheDigests(t *testing.T) {
	var (
		e      *env
		mu     sync.Mutex
		points []string
		held   atomic.Bool
	)
	stale, release := make(chan struct{}), make(chan struct{})
	lost := make(chan struct{})
	free := sync.OnceFunc(func() { close(release) })
	note := func(p string) {
		mu.Lock()
		points = append(points, p)
		mu.Unlock()
	}
	e = newEnv(t, envOptions{hook: func(p string) {
		switch p {
		case "archive.before-manifest":
			note(p)
			// The first worker stops here, its sidecar put, until the
			// worker that takes over has had its chance at the series.
			if held.CompareAndSwap(false, true) {
				close(stale)
				<-release
			}
		case "step.lease-lost:" + kindArchive:
			note(p)
			close(lost)
		case "archive.before-sidecar", "archive.before-commit", "archive.after-commit":
			note(p)
		}
	}})
	// The longest lease, so the stale worker's heartbeat (every third of
	// it, the fake clock's waits scaled down a thousand times: 1.2 s) does
	// not find the takeover and end its writes first: the worst case, the
	// manifest put after the lease was lost.
	if err := e.p.Stop(e.ctx); err != nil {
		t.Fatal(err)
	}
	e.cfg.Lease = time.Hour
	e.start()
	// Registered after the environment's, so run before its stop, which
	// waits for the held worker.
	t.Cleanup(free)
	// Two slices of one series: one series.
	e.send(studyFiles[:2]...)
	e.waitReal("the first worker between its sidecar and its manifest", time.Second, func() bool {
		select {
		case <-stale:
			return true
		default:
			return false
		}
	})
	// Another worker takes the unit over as if the first one's lease had
	// ended, at a time past it, without moving the clock, and runs it.
	w, err := e.store.ClaimWork(e.ctx, kindArchive, "another-worker", e.clock.Now().Add(e.cfg.Lease+time.Second), e.cfg.Lease)
	if err != nil {
		t.Fatalf("the archive unit could not be taken over: %v", err)
	}
	note("taken over")
	took := make(chan struct{})
	go func() {
		defer close(took)
		e.p.runUnit(w)
	}()
	// Time for the new worker to reach the series, were it not locked.
	time.Sleep(300 * time.Millisecond)
	note("released")
	free()
	select {
	case <-took:
	case <-time.After(30 * time.Second):
		t.Fatal("the worker that took over did not end")
	}
	<-lost
	rs := e.settle(1)
	if !done(rs[0]) {
		t.Fatalf("the reception ended %s", rs[0].State)
	}
	mu.Lock()
	got := strings.Join(points, ", ")
	mu.Unlock()
	// The new worker reaches the series only after the first is released,
	// has put its manifest and is refused at its commit.
	want := "archive.before-sidecar, archive.before-manifest, taken over, released, archive.before-commit, step.lease-lost:" + kindArchive +
		", archive.before-sidecar, archive.before-manifest, archive.before-commit, archive.after-commit"
	if got != want {
		t.Errorf("archive points:\n%s\nwant:\n%s", got, want)
	}
	for _, path := range seriesPaths(t, e, rs) {
		sc, err := e.store.CatalogSeries(e.ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		mk, _ := layout.ManifestKey(path)
		dk, _ := layout.MetadataKey(path)
		if m := tenant.SHA256(sha256.Sum256(readObject(t, e.storage, mk))); sc.ManifestSHA256 != m {
			t.Errorf("series %s keeps manifest digest %x; the storage's is %x", path.Series, sc.ManifestSHA256[:4], m[:4])
		}
		if d := tenant.SHA256(sha256.Sum256(readObject(t, e.storage, dk))); sc.SidecarSHA256 != d {
			t.Errorf("series %s keeps metadata digest %x; the storage's is %x", path.Series, sc.SidecarSHA256[:4], d[:4])
		}
	}
}
