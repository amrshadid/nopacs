// SPDX-License-Identifier: Apache-2.0

package checkedread_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/place"
)

// TestStoresServeParallelWorkers guards one Stores shared by parallel
// workers, as a transfer's copy and a send share it: workers asking for
// storages at the same moment, the first time each is opened, and noting
// which served, must not write its maps together (the Go runtime ends the
// whole server on a concurrent map write), and each storage is opened once.
func TestStoresServeParallelWorkers(t *testing.T) {
	f := newFixture(t, 1, 64)
	s := checkedread.NewStores(place.Opener{Values: roots{{Name: "fast", Path: f.root}}},
		func(context.Context, string) (string, error) { return testTenantID, nil }, f.p, "lab").WithCounts(f.counts)
	t.Cleanup(s.Close)
	var mu sync.Mutex
	opened := map[string]int{}
	checkedread.WrapStores(s, func(name string, st blob.Store) blob.Store {
		mu.Lock()
		opened[name]++
		mu.Unlock()
		return st
	})
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			name := []string{"main", "copy1", "copy2"}[i%3]
			if _, err := s.Get(f.ctx, name); err != nil {
				t.Errorf("Get %s: %v", name, err)
			}
			_ = s.Served()
		}()
	}
	wg.Wait()
	for _, name := range []string{"main", "copy1", "copy2"} {
		if opened[name] != 1 {
			t.Errorf("the storage %s was opened %d times, want once", name, opened[name])
		}
	}
}

// TestStoresRefuseAfterClose guards that a read which has ended hands out
// no storage, even one it had opened: Close closes each storage, so one
// handed out after it would fail every read with an error that does not
// say the read has ended, or read through a closed client. A second Close
// does nothing more.
func TestStoresRefuseAfterClose(t *testing.T) {
	f := newFixture(t, 1, 64)
	s := checkedread.NewStores(place.Opener{Values: roots{{Name: "fast", Path: f.root}}},
		func(context.Context, string) (string, error) { return testTenantID, nil }, f.p, "lab")
	closes := 0
	checkedread.WrapStores(s, func(_ string, st blob.Store) blob.Store { return &countClose{Store: st, n: &closes} })
	if st, err := s.Get(f.ctx, "main"); err != nil || st == nil {
		t.Fatalf("Get main before Close: %v %v", st, err)
	}
	s.Close()
	if st, err := s.Get(f.ctx, "main"); err == nil || st != nil {
		t.Errorf("Get main after Close: %v %v, want refused", st, err)
	} else if !strings.Contains(err.Error(), "storages are closed") {
		t.Errorf("Get main after Close: %v, want the read named as ended", err)
	}
	s.Close()
	if closes != 1 {
		t.Errorf("the storage was closed %d times over two Close calls, want once", closes)
	}
}

// TestStoresOpenAgainAfterAnOpenerPanic guards that an opening which
// panics is still ended: a worker asking for the same storage afterwards
// opens it again instead of waiting for good on an opening nobody ends.
func TestStoresOpenAgainAfterAnOpenerPanic(t *testing.T) {
	f := newFixture(t, 1, 64)
	s := checkedread.NewStores(place.Opener{Values: roots{{Name: "fast", Path: f.root}}},
		func(context.Context, string) (string, error) { return testTenantID, nil }, f.p, "lab")
	t.Cleanup(s.Close)
	first := true
	checkedread.WrapStores(s, func(_ string, st blob.Store) blob.Store {
		if first {
			first = false
			_ = st.Close()
			panic("the opener failed")
		}
		return st
	})
	func() {
		defer func() { _ = recover() }()
		_, _ = s.Get(f.ctx, "main")
	}()
	ctx, cancel := context.WithTimeout(f.ctx, 5*time.Second)
	defer cancel()
	if st, err := s.Get(ctx, "main"); err != nil || st == nil {
		t.Errorf("Get main after an opening panicked: %v %v, want the storage opened again", st, err)
	}
}

// countClose counts the Close calls of the storage it wraps.
type countClose struct {
	blob.Store
	n *int
}

func (c *countClose) Close() error {
	*c.n++
	return c.Store.Close()
}

// TestStoresOpenOneStorageWithoutBlockingOthers guards that a storage slow
// to open (one that does not answer) stops only the workers asking for it:
// while its opening is blocked, another storage opens and is served, a
// second worker asking for the slow one waits for that same opening, and
// once it ends both get the one storage, opened once.
func TestStoresOpenOneStorageWithoutBlockingOthers(t *testing.T) {
	f := newFixture(t, 1, 64)
	s := checkedread.NewStores(place.Opener{Values: roots{{Name: "fast", Path: f.root}}},
		func(context.Context, string) (string, error) { return testTenantID, nil }, f.p, "lab")
	t.Cleanup(s.Close)
	entered, release := make(chan struct{}), make(chan struct{})
	var mu sync.Mutex
	opened := map[string]int{}
	checkedread.WrapStores(s, func(name string, st blob.Store) blob.Store {
		mu.Lock()
		opened[name]++
		mu.Unlock()
		if name == "main" {
			close(entered)
			<-release
		}
		return st
	})
	slow := make(chan blob.Store, 2)
	for range 2 {
		go func() {
			st, err := s.Get(f.ctx, "main")
			if err != nil {
				t.Errorf("Get main: %v", err)
			}
			slow <- st
		}()
	}
	<-entered
	other := make(chan error, 1)
	go func() {
		_, err := s.Get(f.ctx, "copy1")
		other <- err
	}()
	select {
	case err := <-other:
		if err != nil {
			t.Errorf("Get copy1 while main opens: %v", err)
		}
		close(release)
	case <-time.After(10 * time.Second):
		t.Error("another storage did not open while one storage's opening was blocked")
		close(release)
		if err := <-other; err != nil {
			t.Errorf("Get copy1 after main opened: %v", err)
		}
	}
	a, b := <-slow, <-slow
	if a == nil || a != b {
		t.Errorf("the two workers got %v and %v, want the one storage", a, b)
	}
	if opened["main"] != 1 {
		t.Errorf("the slow storage was opened %d times, want once", opened["main"])
	}
}
