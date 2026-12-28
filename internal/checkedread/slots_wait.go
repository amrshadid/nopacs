// SPDX-License-Identifier: Apache-2.0

package checkedread

import (
	"context"
	"time"
)

// The wait of a read past its bound. A read is refused at its bound, not
// queued, where its client keeps a small pool of downloads (Take). A
// DICOMweb viewer does not: it asks for every frame of a series at once,
// dozens in flight, and one refused is an image it does not show. Such a
// read waits a short while for one of its owner's to end, then is refused;
// the waiters are bounded too, so a client that asks for thousands at once
// holds no more than a few times its reads.
const (
	// ReadWait is how long a read that may wait (TakeWaiting) waits for
	// one of the reads ahead of it to end.
	ReadWait = 10 * time.Second
	// waitersPerRead is how many reads may wait for each one a bound
	// lets open: an owner waits with at most this many times its bound, the
	// server with this many times its own.
	waitersPerRead = 4
)

// readWaits is what Slots keeps of the reads that wait; it shares Slots'
// lock.
type readWaits struct {
	// byOwner counts the waiters per name a read is counted under: the
	// owner, or for a study link's read the link, its key's links and all
	// links (TakeLink).
	byOwner map[string]int
	// total counts every waiter.
	total int
	// wake, when set, is closed when any read ends, for the reads that
	// wait.
	wake chan struct{}
}

// wakeAll wakes every read that waits. The caller holds Slots' lock.
func (w *readWaits) wakeAll() {
	if w.wake != nil {
		close(w.wake)
		w.wake = nil
	}
}

// TakeWaiting is Take, except that a read refused at a bound waits up to
// wait for a read to end and asks again, until ctx ends or the wait is
// over; then it returns the refusal. Past the bound of waiters it is
// refused at once, as Take refuses it. Waiters are not served in order: a
// read that ends wakes them all and the first to ask takes the place, and a
// new read may take it before them. A viewer's reads mostly wait behind its
// own, so the order among them matters little, and an order would need a
// queue the bound of waiters already makes small.
func (o *Slots) TakeWaiting(ctx context.Context, owner string, wait time.Duration) (func(), error) {
	perCaller, _ := o.bounds()
	return o.waitFor(ctx, []waiterBound{{owner, perCaller}}, wait, func() (func(), error) { return o.Take(owner) })
}

// TakeLinkWaiting is TakeLink that waits as TakeWaiting does. Its waiters
// are bounded as its reads are (LinkBounds): per link, per key's links and
// for all links, each four times the reads, so the holders of links never
// take the waiting places the keys' own reads have.
func (o *Slots) TakeLinkWaiting(ctx context.Context, link, key string, wait time.Duration) (func(), error) {
	perLink, perKey, links := LinkBounds(o.bounds())
	names := []waiterBound{{"link/" + link, perLink}, {linksOfKey + key, perKey}, {allLinks, links}}
	return o.waitFor(ctx, names, wait, func() (func(), error) { return o.TakeLink(link, key) })
}

// waiterBound is a name a waiter is counted under and how many reads that
// name may hold open; waitersPerRead times it may wait.
type waiterBound struct {
	name  string
	reads int
}

// waitFor runs take, and while it is refused waits for a read to end, as
// TakeWaiting says; names are what the waiter is counted under.
func (o *Slots) waitFor(ctx context.Context, names []waiterBound, wait time.Duration, take func() (func(), error)) (func(), error) {
	release, err := take()
	if err == nil || wait <= 0 {
		return release, err
	}
	if !o.joinWaiters(names) {
		return nil, err
	}
	defer o.leaveWaiters(names)
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		// The channel is taken before asking again, so a read that ends
		// between the refusal and the wait is not missed.
		o.mu.Lock()
		if o.waits.wake == nil {
			o.waits.wake = make(chan struct{})
		}
		wake := o.waits.wake
		o.mu.Unlock()
		if release, err = take(); err == nil {
			return release, nil
		}
		select {
		case <-wake:
		case <-timer.C:
			return nil, err
		case <-ctx.Done():
			return nil, err
		}
	}
}

// joinWaiters counts one more waiter under each of names, or reports false
// when one of them or the server already has as many as may wait.
func (o *Slots) joinWaiters(names []waiterBound) bool {
	_, perServer := o.bounds()
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.waits.total >= perServer*waitersPerRead {
		return false
	}
	for _, n := range names {
		if o.waits.byOwner[n.name] >= n.reads*waitersPerRead {
			return false
		}
	}
	if o.waits.byOwner == nil {
		o.waits.byOwner = map[string]int{}
	}
	for _, n := range names {
		o.waits.byOwner[n.name]++
	}
	o.waits.total++
	return true
}

// leaveWaiters counts one waiter less under each of names.
func (o *Slots) leaveWaiters(names []waiterBound) {
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, n := range names {
		if o.waits.byOwner[n.name]--; o.waits.byOwner[n.name] <= 0 {
			delete(o.waits.byOwner, n.name)
		}
	}
	o.waits.total--
}

// Waiting is how many reads wait now, for a count of the server's load.
func (o *Slots) Waiting() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.waits.total
}
