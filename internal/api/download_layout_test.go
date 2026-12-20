// SPDX-License-Identifier: Apache-2.0

package api

import (
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/pack"
)

// TestLayoutCacheIsBoundedByBytes guards the memory the kept layouts of
// package parts take: past the byte bound the oldest are dropped though
// fewer than layoutEntries are kept, a layout larger than the bound alone
// is served and not kept, and an expired layout's bytes leave the sum.
func TestLayoutCacheIsBoundedByBytes(t *testing.T) {
	t.Parallel()
	layout := func(table int) *pack.Container {
		c, err := pack.NewContainer(pack.Tar, []pack.Member{pack.BytesMember("pkg/metadata.csv", make([]byte, table))}, time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC))
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	one := layout(1 << 20)
	l := &layoutCache{maxBytes: 3*one.MemBytes() + one.MemBytes()/2}
	builds := 0
	get := func(part int, c *pack.Container) {
		t.Helper()
		got, err := l.get(layoutKey{id: "pk", part: part, etag: "e"}, func() (*pack.Container, error) { builds++; return c, nil })
		if err != nil || got != c {
			t.Fatalf("part %d: %v", part, err)
		}
	}
	for part := 1; part <= 5; part++ {
		get(part, layout(1<<20))
	}
	if len(l.entries) != 3 || l.held > l.maxBytes {
		t.Errorf("%d layouts kept, %d bytes of %d, want three within the bound", len(l.entries), l.held, l.maxBytes)
	}
	if _, kept := l.entries[layoutKey{id: "pk", part: 1, etag: "e"}]; kept {
		t.Error("the oldest layout was kept past the bound")
	}

	// A layout past the bound alone is served, not kept, and leaves the
	// others in place.
	builds = 0
	huge := layout(4 << 20)
	get(9, huge)
	get(9, huge)
	if builds != 2 || len(l.entries) != 3 {
		t.Errorf("a layout past the bound: built %d times, %d kept, want built each time and the three kept", builds, len(l.entries))
	}

	// Expired layouts leave the sum with their entries.
	for k, e := range l.entries {
		e.at = e.at.Add(-2 * layoutLife)
		l.entries[k] = e
	}
	get(10, layout(10))
	if len(l.entries) != 1 || l.held != l.entries[layoutKey{id: "pk", part: 10, etag: "e"}].bytes {
		t.Errorf("after the others expired: %d kept, %d bytes held", len(l.entries), l.held)
	}
}
