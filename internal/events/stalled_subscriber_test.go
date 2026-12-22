// SPDX-License-Identifier: Apache-2.0

package events

import (
	"context"
	"strconv"
	"sync"
	"testing"
)

// TestOneStalledSubscriberAmongManyDelaysNoOther guards that a subscriber
// whose send blocks (a client that has stopped reading) holds back only
// itself: twenty others of the same tenant, woken by the same events, each
// get every event in order while it is stuck, and the stuck one gets all of
// them, in order, once it reads again. A Broadcaster that sent to its
// watches one after another from one place would stop them all behind it.
func TestOneStalledSubscriberAmongManyDelaysNoOther(t *testing.T) {
	b, _ := newTest(t, Config{MaxPerOwner: 64, MaxPerTenant: 64})
	feed := &fakeFeed{}
	const others, events = 20, 200

	release := make(chan struct{})
	stalled := make(chan struct{})
	var once sync.Once
	stuck := make(chan int64, events)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		_ = b.Watch(ctx, Watch{Tenant: "lab", Reader: feed, Cursor: "0"}, func(ctx context.Context, m Message) error {
			if m.Event == nil {
				return nil
			}
			once.Do(func() {
				close(stalled)
				select {
				case <-release:
				case <-ctx.Done():
				}
			})
			id, _ := strconv.ParseInt(m.Event.Cursor, 10, 64)
			stuck <- id
			return nil
		})
	}()
	streams := make([]*stream, others)
	for i := range streams {
		streams[i] = start(t, b, Watch{Tenant: "lab", Reader: feed, Cursor: "0", Owner: "reader" + strconv.Itoa(i)}, nil)
	}

	feed.write(1)
	b.Wake("lab")
	<-stalled // the first event is in the stalled subscriber's hands, and it does not let go
	for range events - 1 {
		feed.write(1)
		b.Wake("lab")
	}
	for i, s := range streams {
		ids := s.eventIDs(t, events)
		for n, id := range ids {
			if id != int64(n+1) {
				t.Fatalf("subscriber %d got event %d at place %d, want %d: out of order, twice or missing", i, id, n, n+1)
			}
		}
	}
	select {
	case id := <-stuck:
		t.Fatalf("the stalled subscriber got event %d before it read", id)
	default:
	}

	close(release)
	for want := int64(1); want <= events; want++ {
		select {
		case id := <-stuck:
			if id != want {
				t.Fatalf("the stalled subscriber got event %d, want %d", id, want)
			}
		case <-t.Context().Done():
			t.Fatal("test ended first")
		}
	}
}
