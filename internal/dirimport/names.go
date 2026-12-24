// SPDX-License-Identifier: Apache-2.0

package dirimport

import (
	"errors"
	"io"
	"os"
	"slices"
)

// readNamesBatch is how many names one read of a directory asks for.
const readNamesBatch = 1024

// nameOverhead is what a name held costs beside its bytes: its string
// header (a pointer and a length, 16 bytes on 64-bit) and the allocator's
// rounding, as measured for names read from a directory.
const nameOverhead = 32

// namesBytes returns about how many bytes names hold.
func namesBytes(names []string) int {
	n := 0
	for _, s := range names {
		n += len(s) + nameOverhead
	}
	return n
}

// window returns a copy of the first of names that fit in limit bytes
// (namesBytes), and whether some were left out. The copy lets go of the
// rest, which a slice of names would keep alive.
func window(names []string, limit int) ([]string, bool) {
	n, size := 0, 0
	for n < len(names) && size+len(names[n])+nameOverhead <= limit {
		size += len(names[n]) + nameOverhead
		n++
	}
	return slices.Clone(names[:n:n]), n < len(names)
}

// readPage returns a page of the names of the directory dir: the limit
// smallest of those after after (and after itself too when at is set),
// sorted byte by byte (importpath.Compare's order, for names of one
// directory), and more when dir holds names past the page. It calls read
// after each batch read.
//
// A page is read by one whole pass over the directory, which keeps at
// most limit names (and one batch read) whatever the directory's width:
// a directory of n names is walked in about n/limit passes of n names
// each, the price of bounding memory when the file system gives names in
// no order of its own. A narrow directory is one page, read once, as when
// the walk read names whole. A directory that changes between passes is
// what the walk meets in any directory read again: a name added before
// the page's start is not seen, as one added behind the cursor is not,
// one added after it is read with a later page, and one removed is
// missing, its entry gone when the walk reaches it.
func readPage(dir *os.Root, after string, at bool, limit int, read func()) ([]string, bool, error) {
	// A page of no name would leave the walk reading the same page again.
	limit = max(limit, 1)
	f, err := dir.Open(".")
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = f.Close() }()
	var page []string
	more := false
	for {
		batch, err := f.Readdirnames(readNamesBatch)
		read()
		var cut bool
		page, cut = keepSmallest(page, batch, after, at, limit)
		more = more || cut
		if errors.Is(err, io.EOF) || (err == nil && len(batch) == 0) {
			break
		}
		if err != nil {
			return nil, false, err
		}
	}
	slices.Sort(page)
	return page, more, nil
}

// keepSmallest adds to h, a max-heap of at most limit names (the greatest
// at h[0]), each name of batch after after (or equal to it when at is
// set), and reports whether a name past the limit smallest was let go.
// Each name costs at most a walk down the heap, about log2(limit) steps.
func keepSmallest(h, batch []string, after string, at bool, limit int) ([]string, bool) {
	cut := false
	for _, n := range batch {
		if n < after || (n == after && !at) {
			continue
		}
		switch {
		case len(h) < limit:
			h = append(h, n)
			heapUp(h, len(h)-1)
		case len(h) > 0 && n < h[0]:
			h[0] = n
			heapDown(h, 0)
			cut = true
		default:
			cut = true
		}
	}
	return h, cut
}

// heapUp restores the max-heap h after its name at i grew.
func heapUp(h []string, i int) {
	for i > 0 {
		parent := (i - 1) / 2
		if h[parent] >= h[i] {
			return
		}
		h[parent], h[i] = h[i], h[parent]
		i = parent
	}
}

// heapDown restores the max-heap h after its name at i shrank.
func heapDown(h []string, i int) {
	for {
		big, l, r := i, 2*i+1, 2*i+2
		if l < len(h) && h[l] > h[big] {
			big = l
		}
		if r < len(h) && h[r] > h[big] {
			big = r
		}
		if big == i {
			return
		}
		h[i], h[big] = h[big], h[i]
		i = big
	}
}

// readNames returns the names of the directory dir, sorted byte by byte
// (importpath.Compare's order, for names of one directory), or wide when
// it holds more than limit of them, which are then not kept. It calls
// read after each batch read. Only a dicomdir layout reads names whole
// (dicomdir.go): a File ID is matched against every name of a directory
// by its spelling, which no page in byte order can answer.
func readNames(dir *os.Root, limit int, read func()) ([]string, bool, error) {
	f, err := dir.Open(".")
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = f.Close() }()
	var names []string
	for {
		batch, err := f.Readdirnames(readNamesBatch)
		read()
		names = append(names, batch...)
		if len(names) > limit {
			return nil, true, nil
		}
		if errors.Is(err, io.EOF) || (err == nil && len(batch) == 0) {
			break
		}
		if err != nil {
			return nil, false, err
		}
	}
	slices.Sort(names)
	return names, false, nil
}
