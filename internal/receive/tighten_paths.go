// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/sequence"
	"github.com/amrshadid/go-dicom/tag"
)

// locate returns the data set that holds the element at path (an
// engine.Entry.Path: eight hexadecimal digits per element, "[n]" after a
// sequence's for its item, "/" between levels) and the element's tag; false
// when a level is absent.
func locate(ds *dataset.Dataset, path string) (*dataset.Dataset, tag.Tag, bool) {
	segs := strings.Split(path, "/")
	for i, seg := range segs {
		item := -1
		if j := strings.IndexByte(seg, '['); j >= 0 {
			n, err := strconv.Atoi(strings.TrimSuffix(seg[j+1:], "]"))
			if err != nil {
				return nil, 0, false
			}
			item, seg = n, seg[:j]
		}
		v, err := strconv.ParseUint(seg, 16, 32)
		if err != nil {
			return nil, 0, false
		}
		at := tag.Tag(uint32(v))
		if i == len(segs)-1 {
			return ds, at, true
		}
		elem, ok := ds.Get(at)
		if !ok {
			return nil, 0, false
		}
		seq, ok := elem.GetValue().(*sequence.Sequence)
		if !ok || item < 0 {
			return nil, 0, false
		}
		// One item is read, as Items copies them all and a path is found for
		// each change of a file.
		it, err := seq.Get(item)
		if err != nil {
			return nil, 0, false
		}
		next, ok := it.(*dataset.Dataset)
		if !ok {
			return nil, 0, false
		}
		ds = next
	}
	return nil, 0, false
}

// removedItem reports whether a change's path names an item of a sequence,
// not an element: a content item the newer version removes whole.
func removedItem(path string) bool { return strings.HasSuffix(path, "]") }

// itemIndex splits the last level of an item's path, "<sequence>[n]",
// into the sequence's path and n; false for a path that names no item.
func itemIndex(path string) (string, int, bool) {
	j := strings.LastIndexByte(path, '[')
	if j < 0 || !removedItem(path) {
		return "", 0, false
	}
	n, err := strconv.Atoi(path[j+1 : len(path)-1])
	if err != nil || n < 0 {
		return "", 0, false
	}
	return path[:j], n, true
}

// goneItems are the sequence items a run removed, by the path of their
// sequence: their indexes in the file as it was before the run, in order. A
// file may have a great many, so every question asked of them for each change
// costs its path's length and not their number.
type goneItems map[string][]int

// goneOf reads the paths of items, in any order.
func goneOf(paths []string) goneItems {
	g := goneItems{}
	for _, p := range paths {
		if seq, n, ok := itemIndex(p); ok {
			g[seq] = append(g[seq], n)
		}
	}
	for seq, at := range g {
		slices.Sort(at)
		g[seq] = slices.Compact(at)
	}
	return g
}

// compacted returns path, an element's in the file as archived, as it is
// in the newer run's file, from which the items g are gone: each item's index
// less the items removed before it from the same sequence.
func (g goneItems) compacted(path string) string {
	if len(g) == 0 {
		return path
	}
	var out strings.Builder
	done := 0
	for i := range len(path) {
		if path[i] != ']' {
			continue
		}
		seq, n, ok := itemIndex(path[:i+1])
		if !ok {
			continue
		}
		before, _ := slices.BinarySearch(g[seq], n)
		out.WriteString(path[done : len(seq)+1])
		out.WriteString(strconv.Itoa(n - before))
		done = i
	}
	return out.String() + path[done:]
}

// around reports whether path is in an item that is gone.
func (g goneItems) around(path string) bool {
	for i := range len(path) {
		if path[i] != '/' {
			continue
		}
		if seq, n, ok := itemIndex(path[:i]); ok {
			if _, gone := slices.BinarySearch(g[seq], n); gone {
				return true
			}
		}
	}
	return false
}

// removeFrom removes the items from their sequences in ds. Every sequence is
// found before the first item goes, as its path counts the items before it, and
// each is written once.
func (g goneItems) removeFrom(ds *dataset.Dataset) error {
	type change struct {
		seq  *sequence.Sequence
		gone []int
	}
	var changes []change
	for path, gone := range g {
		parent, at, ok := locate(ds, path)
		if !ok {
			return errors.New("receive: the item's sequence is not in the file")
		}
		elem, ok := parent.Get(at)
		if !ok {
			return errors.New("receive: the item's sequence is not in the file")
		}
		seq, ok := elem.GetValue().(*sequence.Sequence)
		if !ok || gone[len(gone)-1] >= seq.Length() {
			return errors.New("receive: the item is not in its sequence")
		}
		changes = append(changes, change{seq, gone})
	}
	for _, c := range changes {
		items := c.seq.Items()
		c.seq.Clear()
		for i, it := range items {
			if len(c.gone) > 0 && c.gone[0] == i {
				c.gone = c.gone[1:]
				continue
			}
			if err := c.seq.Append(it); err != nil {
				return err
			}
		}
	}
	return nil
}
