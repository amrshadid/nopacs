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
		items := seq.Items()
		if item >= len(items) {
			return nil, 0, false
		}
		next, ok := items[item].(*dataset.Dataset)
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

// compacted returns path, an element's in the file as archived, as it is
// in the newer run's file, from which the items removed (their paths in
// the file as archived) are gone: each item's index less the items removed
// before it from the same sequence.
func compacted(path string, removed []string) string {
	if len(removed) == 0 {
		return path
	}
	segs := strings.Split(path, "/")
	out := make([]string, len(segs))
	for i, seg := range segs {
		seq, n, ok := itemIndex(strings.Join(append(slices.Clone(segs[:i]), seg), "/"))
		if !ok {
			out[i] = seg
			continue
		}
		k := n
		for _, r := range removed {
			if rs, m, ok := itemIndex(r); ok && rs == seq && m < n {
				k--
			}
		}
		out[i] = seg[:strings.IndexByte(seg, '[')] + "[" + strconv.Itoa(k) + "]"
	}
	return strings.Join(out, "/")
}

// removeItemAt removes the item at path ("<sequence>[n]") from its sequence
// in ds.
func removeItemAt(ds *dataset.Dataset, path string) error {
	seqPath, n, ok := itemIndex(path)
	if !ok {
		return errors.New("receive: not the path of an item")
	}
	parent, at, ok := locate(ds, seqPath)
	if !ok {
		return errors.New("receive: the item's sequence is not in the file")
	}
	elem, ok := parent.Get(at)
	if !ok {
		return errors.New("receive: the item's sequence is not in the file")
	}
	seq, ok := elem.GetValue().(*sequence.Sequence)
	if !ok || n >= seq.Length() {
		return errors.New("receive: the item is not in its sequence")
	}
	return seq.Remove(n)
}
