// SPDX-License-Identifier: Apache-2.0

package supervise

import (
	"strings"
	"sync"
	"time"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// The grouping of refused callers (monitor.proto, AssociationFailed).
const (
	// groupWindow is how long further failures of a group are counted into
	// one event after its first.
	groupWindow = time.Minute
	// maxHostsPerWindow is how many distinct hosts failing at one place
	// in a window get events of their own; the rest are folded together.
	maxHostsPerWindow = 64
	// maxFoldedHosts bounds the hosts a folded event counts one by one, so
	// a flood from many addresses costs bounded memory; past it the count
	// of hosts stops growing and the count of failures goes on.
	maxFoldedHosts = 4096
	// maxPending bounds the events waiting to be written; past it a
	// failure is counted into its group's end-of-window event instead.
	maxPending = 1024
)

// place is where callers are turned away: a receiver, or, for one no
// receiver of a shared port is to have, the port alone.
type place struct {
	receiver string
	port     int
}

// groupKey is one group: a place, a failure and a host.
type groupKey struct {
	place
	failure tenant.AssociationFailure
	host    string
}

// group is a group whose first failure made its event: the failures since,
// counted until its window ends.
type group struct {
	caller tenant.GroupCaller
	// classes are the SOP classes its first failure proposed, with
	// no_acceptable_context.
	classes []string
	until   time.Time
	more    int64
}

// window is one place's current window of distinct hosts.
type window struct {
	until time.Time
	hosts map[string]bool
	// folded counts the failures of hosts past the first 64, by failure,
	// and the distinct hosts among them.
	folded      map[tenant.AssociationFailure]int64
	foldedHosts map[string]bool
}

// failureGroups groups one tenant's refused callers into events. Listeners
// call add on their own goroutines; the tenant's worker writes the events.
type failureGroups struct {
	t *tenantRun

	mu      sync.Mutex
	groups  map[groupKey]*group
	windows map[place]*window
	pending []tenant.EventPayload
}

// newFailureGroups returns the grouping of t's refused callers.
func newFailureGroups(t *tenantRun) *failureGroups {
	return &failureGroups{t: t, groups: map[groupKey]*group{}, windows: map[place]*window{}}
}

// turnedAway counts a caller turned away at a place, and for the first of its
// group in a minute writes a line beside its event: a caller retrying every
// second writes one line a minute, not sixty.
func (t *tenantRun) turnedAway(at place, failure tenant.AssociationFailure, c tenant.GroupCaller, classes []string) {
	if !t.failures.add(at, failure, c, classes, t.sup.cfg.Now()) {
		return
	}
	if at.receiver == "" {
		t.log.Info("receiver: a caller was turned away at a port that receivers share", "port", at.port, "failure", string(failure),
			"calling_ae", c.CallingAETitle, "address", c.Address)
	} else {
		t.log.Info("receiver: a caller was turned away", "receiver", at.receiver, "failure", string(failure),
			"calling_ae", c.CallingAETitle, "address", c.Address, "sop_classes", strings.Join(classes, ","))
	}
	t.wake()
}

// add counts one refused caller at now, and reports whether an event is
// waiting to be written: the first failure of a group makes one at once.
func (f *failureGroups) add(at place, failure tenant.AssociationFailure, caller tenant.GroupCaller, classes []string, now time.Time) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.expire(now)
	k := groupKey{at, failure, caller.Address}
	if g := f.groups[k]; g != nil {
		g.more++
		return false
	}
	w := f.windows[at]
	if w == nil {
		w = &window{until: now.Add(groupWindow), hosts: map[string]bool{}}
		f.windows[at] = w
	}
	if !w.hosts[caller.Address] && len(w.hosts) >= maxHostsPerWindow {
		if w.folded == nil {
			w.folded, w.foldedHosts = map[tenant.AssociationFailure]int64{}, map[string]bool{}
		}
		w.folded[failure]++
		if len(w.foldedHosts) < maxFoldedHosts {
			w.foldedHosts[caller.Address] = true
		}
		return false
	}
	w.hosts[caller.Address] = true
	g := &group{caller: caller, classes: classes, until: now.Add(groupWindow)}
	f.groups[k] = g
	if len(f.pending) >= maxPending {
		g.more++
		return false
	}
	c := caller
	f.pending = append(f.pending, &tenant.AssociationFailed{Receiver: at.receiver, Port: at.port, Caller: &c, Failure: failure, Count: 1, Hosts: 1, SOPClasses: classes})
	return true
}

// expire ends the groups and windows whose minute has passed at now, each
// making its end-of-window event when it counted anything. Called with mu
// held.
func (f *failureGroups) expire(now time.Time) {
	for k, g := range f.groups {
		if now.Before(g.until) {
			continue
		}
		delete(f.groups, k)
		if g.more > 0 {
			c := g.caller
			f.pending = append(f.pending, &tenant.AssociationFailed{Receiver: k.receiver, Port: k.port, Caller: &c, Failure: k.failure, Count: g.more, Hosts: 1, SOPClasses: g.classes})
		}
	}
	for at, w := range f.windows {
		if now.Before(w.until) {
			continue
		}
		delete(f.windows, at)
		f.pending = append(f.pending, w.foldedEvents(at)...)
	}
}

// foldedEvents returns the events of a window's folded failures, one per
// failure, with no caller.
func (w *window) foldedEvents(at place) []tenant.EventPayload {
	var out []tenant.EventPayload
	for failure, n := range w.folded {
		out = append(out, &tenant.AssociationFailed{Receiver: at.receiver, Port: at.port, Failure: failure, Count: n, Hosts: int64(max(1, len(w.foldedHosts)))})
	}
	return out
}

// flush ends what expired at now and writes the events waiting.
func (f *failureGroups) flush(now time.Time) {
	f.mu.Lock()
	f.expire(now)
	pending := f.pending
	f.pending = nil
	f.mu.Unlock()
	f.t.appendEvents(pending, now)
}

// flushAll writes every group's count now, whatever is left of its window,
// for a stop: the counts would be lost otherwise.
func (f *failureGroups) flushAll(now time.Time) {
	f.flush(now.Add(groupWindow + time.Nanosecond))
}

// nextFlush returns how long until the next group or window ends, 0 when
// none is open.
func (f *failureGroups) nextFlush(now time.Time) time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	var soonest time.Time
	consider := func(t time.Time) {
		if soonest.IsZero() || t.Before(soonest) {
			soonest = t
		}
	}
	for _, g := range f.groups {
		consider(g.until)
	}
	for _, w := range f.windows {
		consider(w.until)
	}
	if soonest.IsZero() {
		return 0
	}
	return max(soonest.Sub(now), time.Millisecond)
}
