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
// minutes, never every part of every package. The bytes the kept layouts
// take (Container.MemBytes: the members, their paths and the computed files
// a part carries, such as a large DICOMDIR or metadata table) are bounded
// as well as their count, since a part of many members costs far more than
// a small one; a layout larger than the bound alone is served and not kept.
const (
	layoutEntries = 8
	layoutBytes   = 256 << 20
	layoutLife    = 2 * time.Minute
)

// layoutKey names a layout: the package, its part and the package's tag,
// which changes whenever a byte of the archive could, and, for a masked
// key's package, the tenant's deface.masked-pictures and the header bound
// its members were judged under (judgeMasked): a header that could not be
// read within one bound may be read within a larger one.
type layoutKey struct {
	id    string
	part  int
	etag  string
	heads bool
	bound int64
}

// layoutEntry is a built layout and when it was built.
type layoutEntry struct {
	cont  *pack.Container
	at    time.Time
	bytes int64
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
	// held is the sum of the kept entries' bytes.
	held int64
	// maxBytes, when set, replaces layoutBytes, so a test can reach the
	// bound with small layouts.
	maxBytes int64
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
			l.drop(k)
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

// store keeps a layout and drops those past their life, then the oldest
// until both layoutEntries and the byte bound hold with it. A layout larger
// than the byte bound alone is not kept. The caller holds mu.
func (l *layoutCache) store(k layoutKey, c *pack.Container) {
	if l.entries == nil {
		l.entries = map[layoutKey]layoutEntry{}
	}
	most := int64(layoutBytes)
	if l.maxBytes > 0 {
		most = l.maxBytes
	}
	size := c.MemBytes()
	now := time.Now()
	for old, e := range l.entries {
		if now.Sub(e.at) >= layoutLife {
			l.drop(old)
		}
	}
	if size > most {
		return
	}
	for len(l.entries) >= layoutEntries || (len(l.entries) > 0 && l.held+size > most) {
		var oldest layoutKey
		var at time.Time
		for key, e := range l.entries {
			if at.IsZero() || e.at.Before(at) {
				oldest, at = key, e.at
			}
		}
		l.drop(oldest)
	}
	l.entries[k] = layoutEntry{cont: c, at: now, bytes: size}
	l.held += size
}

// drop removes the entry of k and its bytes from the sum. The caller holds
// mu.
func (l *layoutCache) drop(k layoutKey) {
	if e, ok := l.entries[k]; ok {
		l.held -= e.bytes
		delete(l.entries, k)
	}
}
