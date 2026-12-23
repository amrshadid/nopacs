// SPDX-License-Identifier: Apache-2.0

package dirimport

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// pageNames returns n names of one directory, "e00" to "e<n-1>", in the
// order a file system might give them: not sorted.
func pageNames(n int) []string {
	out := make([]string, n)
	for i := range n {
		// 7 is prime to 23 and to most n, so the order is shuffled.
		out[i] = fmt.Sprintf("e%02d", (i*7)%n)
	}
	return out
}

// TestKeepSmallestNeverHoldsMoreThanItsLimit guards the memory of a page:
// names fed in batches, as a directory's reads give them, are kept in a
// heap that never grows past the limit, and what it ends holding is the
// limit smallest after the page's start, with the cut reported. A heap
// that grew with the directory would bring back the bound a wide
// directory could not be read under.
func TestKeepSmallestNeverHoldsMoreThanItsLimit(t *testing.T) {
	const n, limit = 23, 5
	all := pageNames(n)
	sorted := slices.Sorted(slices.Values(all))
	for _, c := range []struct {
		after string
		at    bool
		want  []string
	}{
		{"", false, sorted[:5]},
		{"e04", false, sorted[5:10]},
		{"e05", true, sorted[5:10]},
		{"e20", false, sorted[21:]},
	} {
		var h []string
		cut := false
		for i := 0; i < n; i += 3 {
			var c2 bool
			h, c2 = keepSmallest(h, all[i:min(i+3, n)], c.after, c.at, limit)
			cut = cut || c2
			if len(h) > limit {
				t.Fatalf("after %q: the heap holds %d names after a batch, want at most %d", c.after, len(h), limit)
			}
		}
		slices.Sort(h)
		if !slices.Equal(h, c.want) {
			t.Errorf("after %q (at %v): kept %v, want %v", c.after, c.at, h, c.want)
		}
		if wantCut := c.want[len(c.want)-1] != sorted[n-1]; cut != wantCut {
			t.Errorf("after %q: cut %v, want %v", c.after, cut, wantCut)
		}
	}
}

// TestReadPageReadsAWideDirectoryInPages guards the pager over a real
// directory: a directory of 23 names read with a limit of 5 comes back in
// pages of at most 5 names, each sorted and after the last, more set on
// every page but the last, and together every name once, in byte order.
func TestReadPageReadsAWideDirectoryInPages(t *testing.T) {
	const n, limit = 23, 5
	dir := t.TempDir()
	for _, name := range pageNames(n) {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	var got []string
	after, passes := "", 0
	for {
		page, more, err := readPage(r, after, false, limit, func() {})
		if err != nil {
			t.Fatal(err)
		}
		passes++
		if len(page) > limit || !slices.IsSorted(page) {
			t.Fatalf("page %d is %v: more than %d names, or not sorted", passes, page, limit)
		}
		got = append(got, page...)
		if !more {
			break
		}
		if len(page) == 0 || passes > n {
			t.Fatalf("page %d is empty or the pages do not end, with more set", passes)
		}
		after = page[len(page)-1]
	}
	if want := slices.Sorted(slices.Values(pageNames(n))); !slices.Equal(got, want) {
		t.Errorf("the pages hold %v, want every name once in order: %v", got, want)
	}
	if want := (n + limit - 1) / limit; passes != want {
		t.Errorf("%d passes, want %d", passes, want)
	}
}
