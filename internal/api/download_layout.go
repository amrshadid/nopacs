// SPDX-License-Identifier: Apache-2.0

package api

import (
	"sync"
	"time"

	"github.com/amrshadid/nopacs/internal/pack"
)

// The bounds of the layouts kept for the parts being served. A download
// manager asks one part with several requests at once, each for a range;
// laying the part out costs one pass over its members (up to
// tenant.MaxPartMembers), so the layout is built once and shared while the
// requests last, and dropped soon after: memory holds a few parts for a few
// minutes, never every part of every package.
const (
	layoutEntries = 8
	layoutLife    = 2 * time.Minute
)

// layoutKey names a layout: the package, its part and the package's tag,
// which changes whenever a byte of the archive could.
type layoutKey struct {
	id   string
	part int
	etag string
}

// layoutEntry is a built layout and when it was built.
type layoutEntry struct {
	cont *pack.Container
	at   time.Time
}

// layoutFlight is a layout being built, which a request for the same one
// waits for.
type layoutFlight struct {
	done chan struct{}
	cont *pack.Container
	err  error
}

// layoutCache keeps the layouts of the package parts being served. It holds
// only what fixes an archive's bytes and never judges a package's state: the
// link asks the package's state at every request before it uses a layout, so
// a revoked, expired or ended package is refused whatever is held here. The
// zero value is ready.
type layoutCache struct {
	mu      sync.Mutex
	entries map[layoutKey]layoutEntry
	flights map[layoutKey]*layoutFlight
}

// get returns the layout for k, building it with build when none younger than
// layoutLife is held. Requests for one key that arrive while it is built wait
// for that build; one whose builder failed builds its own.
func (l *layoutCache) get(k layoutKey, build func() (*pack.Container, error)) (*pack.Container, error) {
	for {
		l.mu.Lock()
		if e, ok := l.entries[k]; ok {
			if time.Since(e.at) < layoutLife {
				l.mu.Unlock()
				return e.cont, nil
			}
			delete(l.entries, k)
		}
		f, building := l.flights[k]
		if !building {
			if l.flights == nil {
				l.flights = map[layoutKey]*layoutFlight{}
			}
			f = &layoutFlight{done: make(chan struct{})}
			l.flights[k] = f
		}
		l.mu.Unlock()

		if building {
			<-f.done
			if f.err == nil {
				return f.cont, nil
			}
			continue
		}
		f.cont, f.err = build()
		l.mu.Lock()
		delete(l.flights, k)
		if f.err == nil {
			l.store(k, f.cont)
		}
		l.mu.Unlock()
		close(f.done)
		return f.cont, f.err
	}
}

// store keeps a layout and drops the oldest ones past layoutEntries, and
// those past their life. The caller holds mu.
func (l *layoutCache) store(k layoutKey, c *pack.Container) {
	if l.entries == nil {
		l.entries = map[layoutKey]layoutEntry{}
	}
	now := time.Now()
	for old, e := range l.entries {
		if now.Sub(e.at) >= layoutLife {
			delete(l.entries, old)
		}
	}
	for len(l.entries) >= layoutEntries {
		var oldest layoutKey
		var at time.Time
		for key, e := range l.entries {
			if at.IsZero() || e.at.Before(at) {
				oldest, at = key, e.at
			}
		}
		delete(l.entries, oldest)
	}
	l.entries[k] = layoutEntry{cont: c, at: now}
}
