// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"sync"
	"testing"
	"time"
)

// TestIdleLoopBacksOffAndWakes guards the pace of a tenant's job loops,
// whose looks at a quiet tenant's database otherwise keep its connections
// (and their open files) for as long as it is served: a loop that finds no
// job waits a spread first wait, then twice as long each time, up to its
// bound; a ring of its bell makes it look at once and starts again; a pass
// that found a job waits only the first wait.
func TestIdleLoopBacksOffAndWakes(t *testing.T) {
	const first, most = 5 * time.Second, 30 * time.Second
	var mu sync.Mutex
	var waits []time.Duration
	timers := make(chan chan time.Time, 1)
	busy := make(chan bool, 1)
	wake := &bell{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	loop := idleLoop{first: first, max: most, wake: wake, after: func(d time.Duration) <-chan time.Time {
		mu.Lock()
		waits = append(waits, d)
		mu.Unlock()
		c := make(chan time.Time, 1)
		timers <- c
		return c
	}}
	passes := make(chan struct{}, 100)
	done := make(chan struct{})
	go func() {
		defer close(done)
		loop.run(ctx, func(context.Context) (bool, error) {
			b := false
			select {
			case b = <-busy:
			default:
			}
			passes <- struct{}{}
			return b, nil
		}, func(error) {})
	}()
	fire := func() { (<-timers) <- time.Time{} }
	// Five idle passes, each wait asked for, then the timer fired.
	for range 5 {
		<-passes
		fire()
	}
	<-passes
	// The sixth wait is asked for now; a ring ends it.
	<-timers
	wake.ring()
	<-passes
	// A pass that finds a job waits the first wait.
	busy <- true
	fire()
	<-passes
	<-timers
	cancel()
	<-done
	mu.Lock()
	defer mu.Unlock()
	if len(waits) < 8 {
		t.Fatalf("waits %v, want at least 8", waits)
	}
	if waits[0] < first/2 || waits[0] >= first {
		t.Fatalf("first wait %v, want between %v and %v", waits[0], first/2, first)
	}
	for i := 1; i < 6; i++ {
		if want := min(2*waits[i-1], most); waits[i] != want {
			t.Fatalf("wait %d is %v after %v, want %v: an idle loop's wait doubles up to its bound (%v)", i, waits[i], waits[i-1], want, waits)
		}
	}
	if waits[5] != most {
		t.Fatalf("sixth wait %v, want the bound %v", waits[5], most)
	}
	if waits[6] < first/2 || waits[6] >= first {
		t.Fatalf("wait after a ring %v, want a first wait again (%v)", waits[6], waits)
	}
	if waits[7] != first {
		t.Fatalf("wait after a pass that found a job %v, want %v", waits[7], first)
	}
}
