// SPDX-License-Identifier: Apache-2.0

package checkedread

import (
	"strconv"
	"testing"

	"github.com/amrshadid/nopacs/internal/fault"
)

// TestLinkReadsAreCountedApart guards the bounds of the reads by study links:
// one link holds half of what a caller does, the links of one key a quarter of
// what the server does and all links half of it; none is taken from what the
// key itself reads with; an end frees every count it took, once; and the
// server's own bound still holds for them.
func TestLinkReadsAreCountedApart(t *testing.T) {
	perCaller, perServer := 16, 64
	o := &Slots{Limits: func() (int, int) { return perCaller, perServer }}
	take := func(link, key string, n int) []func() {
		t.Helper()
		var ends []func()
		for i := range n {
			end, err := o.TakeLink(link, key)
			if err != nil {
				t.Fatalf("read %d of %s of %s: %v", i+1, link, key, err)
			}
			ends = append(ends, end)
		}
		return ends
	}
	refused := func(what, link, key string) {
		t.Helper()
		if _, err := o.TakeLink(link, key); fault.KindOf(err) != fault.Exhausted {
			t.Errorf("%s: %v, want it refused as exhausted", what, err)
		}
	}
	first := take("l1", "a", 8)
	refused("a link's ninth read", "l1", "a")
	take("l2", "a", 8)
	refused("a key's links past a quarter of the server", "l3", "a")
	for i := range perCaller {
		if _, err := o.Take("key/a"); err != nil {
			t.Fatalf("read %d of the key whose links hold all they may: %v", i+1, err)
		}
	}
	take("l4", "b", 8)
	take("l5", "b", 8)
	refused("a link past half of the server", "l6", "c")
	// Half of the server's reads are left to the keys; a's 16 are among them.
	for i := range perServer/2 - perCaller {
		if _, err := o.Take("key/" + strconv.Itoa(i)); err != nil {
			t.Fatalf("a key's read beside the links: %v", err)
		}
	}
	if _, err := o.Take("key/last"); fault.KindOf(err) != fault.Exhausted {
		t.Errorf("a read past the server's bound: %v", err)
	}
	first[0]()
	first[0]()
	take("l1", "a", 1)
	refused("a link past the server's bound", "l1", "a")
}

// TestLinkBoundsAreNeverNothing guards the smallest settings: however low the
// bounds of a caller and the server are set, a link reads one at a time.
func TestLinkBoundsAreNeverNothing(t *testing.T) {
	for _, c := range []struct{ perCaller, perServer, link, key, links int }{
		{1, 16, 1, 4, 8}, {1, 1, 1, 1, 1}, {16, 256, 8, 64, 128}, {1024, 1024, 256, 256, 512},
	} {
		if link, key, links := LinkBounds(c.perCaller, c.perServer); link != c.link || key != c.key || links != c.links {
			t.Errorf("LinkBounds(%d, %d) = %d, %d, %d; want %d, %d, %d", c.perCaller, c.perServer, link, key, links, c.link, c.key, c.links)
		}
	}
}
