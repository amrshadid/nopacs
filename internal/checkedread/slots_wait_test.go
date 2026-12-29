// SPDX-License-Identifier: Apache-2.0

package checkedread

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
)

// TestAReadPastItsBoundWaitsForOneToEnd guards the wait of a read past its
// owner's bound: it is let in as soon as a read of that owner ends, not
// refused; it is refused as resource exhausted when none ends within the
// wait, or when its context ends; and past four waiters per place a read
// is refused at once, without waiting.
func TestAReadPastItsBoundWaitsForOneToEnd(t *testing.T) {
	t.Parallel()
	o := &Slots{Limits: func() (int, int) { return 1, 16 }}
	end, err := o.Take("key/a")
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan error, 1)
	go func() {
		release, err := o.TakeWaiting(context.Background(), "key/a", time.Minute)
		if err == nil {
			release()
		}
		got <- err
	}()
	waitFor(t, func() bool { return o.Waiting() == 1 })
	end()
	select {
	case err := <-got:
		if err != nil {
			t.Fatalf("a read that waited for one to end: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a read that waited was not let in when one ended")
	}

	end, err = o.Take("key/a")
	if err != nil {
		t.Fatal(err)
	}
	defer end()
	start := time.Now()
	if _, err := o.TakeWaiting(context.Background(), "key/a", 50*time.Millisecond); fault.KindOf(err) != fault.Exhausted {
		t.Fatalf("a read whose wait ended with none free: %v, want exhausted", err)
	}
	if took := time.Since(start); took < 50*time.Millisecond {
		t.Fatalf("a read was refused after %v, before its wait was over", took)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := o.TakeWaiting(ctx, "key/a", time.Minute); fault.KindOf(err) != fault.Exhausted {
		t.Fatalf("a read whose client left: %v, want exhausted", err)
	}

	waiting, cancelAll := context.WithCancel(context.Background())
	defer cancelAll()
	ended := make(chan struct{}, waitersPerRead)
	for range waitersPerRead {
		go func() {
			_, _ = o.TakeWaiting(waiting, "key/a", time.Minute)
			ended <- struct{}{}
		}()
	}
	waitFor(t, func() bool { return o.Waiting() == waitersPerRead })
	start = time.Now()
	if _, err := o.TakeWaiting(context.Background(), "key/a", time.Minute); fault.KindOf(err) != fault.Exhausted {
		t.Fatalf("a read past the waiters' bound: %v, want exhausted", err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("a read past the waiters' bound waited %v", took)
	}
	cancelAll()
	for range waitersPerRead {
		<-ended
	}
	if n := o.Waiting(); n != 0 {
		t.Fatalf("%d waiters counted after every wait ended", n)
	}
}

// TestALinkReadPastItsBoundWaits guards the same wait for a study link's
// read, counted under the link: it is let in when the link's read ends.
func TestALinkReadPastItsBoundWaits(t *testing.T) {
	t.Parallel()
	o := &Slots{Limits: func() (int, int) { return 2, 16 }}
	end, err := o.TakeLink("l1", "k1")
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan error, 1)
	go func() {
		release, err := o.TakeLinkWaiting(context.Background(), "l1", "k1", time.Minute)
		if err == nil {
			release()
		}
		got <- err
	}()
	waitFor(t, func() bool { return o.Waiting() == 1 })
	end()
	select {
	case err := <-got:
		if err != nil {
			t.Fatalf("a link's read that waited: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a link's read that waited was not let in when one ended")
	}
}

// TestStudyLinksWaitWithinTheirShare guards the waiting places of the
// keys against the holders of study links: the links of one key, every
// read of theirs held and asked for far more, wait with at most four times
// the reads they may hold (the rest refused at once), and a key's own read
// past its bound still waits.
func TestStudyLinksWaitWithinTheirShare(t *testing.T) {
	t.Parallel()
	o := &Slots{Limits: func() (int, int) { return 16, 64 }}
	perLink, perKey, _ := LinkBounds(16, 64)
	var ends []func()
	for i := range perKey {
		end, err := o.TakeLink("l"+strconv.Itoa(i/perLink), "k1")
		if err != nil {
			t.Fatal(err)
		}
		ends = append(ends, end)
	}
	defer func() {
		for _, end := range ends {
			end()
		}
	}()
	for range 16 {
		end, err := o.Take("key/a")
		if err != nil {
			t.Fatal(err)
		}
		ends = append(ends, end)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	refused := make(chan struct{}, 200)
	for i := range 200 {
		go func() {
			if _, err := o.TakeLinkWaiting(ctx, "w"+strconv.Itoa(i), "k1", time.Minute); err != nil && ctx.Err() == nil {
				refused <- struct{}{}
			}
		}()
	}
	waitFor(t, func() bool { return o.Waiting()+len(refused) == 200 })
	if got, want := o.Waiting(), perKey*waitersPerRead; got != want {
		t.Fatalf("%d of a key's links' reads wait, want %d", got, want)
	}
	go func() { _, _ = o.TakeWaiting(ctx, "key/a", time.Minute) }()
	waitFor(t, func() bool { return o.Waiting() == perKey*waitersPerRead+1 })
}

// waitFor waits until cond holds, failing the test after ten seconds.
func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("the condition did not hold within ten seconds")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
