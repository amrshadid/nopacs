// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"slices"
	"strings"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/sequence"
	"github.com/amrshadid/go-dicom/tag"
)

// UIDValues returns the UIDs a data set holds in any element of VR UI, at
// any depth of its sequences, each once and in byte order: the values a
// reception looks up in the archive before the engine runs, so a derived
// object's references to archived instances (PS3.3 C.7.6.1.1.3 Source Image
// Sequence, C.12.2 Referenced Series Sequence, C.17.3 the UIDREF content
// items) can be kept as the archive holds them. A registered UID (Registered)
// and an empty one are left out: they are never remapped. More than limit
// UIDs answers false, and the caller refuses the file rather than look up
// an unbounded list; so does a sequence nested past MaxDepth. A sequence the
// file holds as UN bytes is not opened here: its UIDs are remapped as any
// UID not looked up, which keeps nothing that was not proven archived.
func UIDValues(ds *dataset.Dataset, limit int) ([]string, bool) {
	seen := map[string]bool{}
	if !uidValues(ds, 0, limit, seen) {
		return nil, false
	}
	out := make([]string, 0, len(seen))
	for u := range seen {
		out = append(out, u)
	}
	slices.Sort(out)
	return out, true
}

// uidValues adds the UIDs of ds at depth to seen, false past limit or
// MaxDepth.
func uidValues(ds *dataset.Dataset, depth, limit int, seen map[string]bool) bool {
	if depth > MaxDepth {
		return false
	}
	for _, t := range ds.Tags() {
		elem, ok := ds.Get(t)
		if !ok {
			continue
		}
		if seq, isSeq := elem.GetValue().(*sequence.Sequence); isSeq {
			for _, it := range seq.Items() {
				if item, ok := it.(*dataset.Dataset); ok && !uidValues(item, depth+1, limit, seen) {
					return false
				}
			}
			continue
		}
		if elem.GetVR() != dataelem.UI || t == tag.Tag(tagTransferSyntax) {
			continue
		}
		b, ok := elem.Bytes()
		if !ok || len(b) > MaxValueLength {
			continue
		}
		for _, p := range strings.Split(string(b), `\`) {
			p = strings.Trim(p, "\x00 ")
			if p == "" || Registered(p) || seen[p] {
				continue
			}
			if len(seen) >= limit {
				return false
			}
			seen[p] = true
		}
	}
	return true
}

// The Series Instance UID (PS3.3 C.7.3.1).
var tagSeriesInstanceUID = tag.New(0x0020, 0x000E)

// keptUID reports whether u is one of the archive's own UIDs the reception
// keeps as it is (Reception.Archived).
func (r *run) keptUID(u string) bool { return r.archived[u] }
