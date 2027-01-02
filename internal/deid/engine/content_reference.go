// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"encoding/binary"
	"slices"
	"strconv"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/sequence"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/deid/profile"
)

// Content items by reference.
//
// An item of a structured report may name another, in place of holding it, by
// where it stands in the content tree: Referenced Content Item Identifier
// (0040,DB73) is 1 for the root and then, level by level, the position from 1
// of an item in its Content Sequence (PS3.3 Table C.17-6, C.17.3.2.5). A cell
// of a table names the item that is its value the same way (PS3.3
// C.18.10.1.3). An item the profile removes moves those after it up, and the
// identifier then names another item: a measurement inferred from the wrong
// image, which a reader cannot see is wrong.
//
// A profile built on no basic profile decides no content item, so none goes
// for its reference either: an identifier that named nothing as received stays
// as it is. Only where a rule took its target out does it go, with the item by
// reference that says nothing else, or alone.
//
// So once every item is decided the identifiers are read again. One whose
// target stays is written with its new position. One whose target went, alone
// or with an item around it, and one that names no item of the report as
// received or is not such an identifier at all, takes the item that holds it
// along, where that is a content item or a cell of a table: an item by reference
// without its reference says nothing, and a wrong one is worse than none. In any
// other item the identifier goes alone, as the sequence may have to hold one
// (Referenced SOP Sequence, Type 1). That removal moves and takes out others in turn,
// until what is left is true.

// tagReferencedContentItem is Referenced Content Item Identifier (0040,DB73),
// and tagCellValues Cell Values Sequence (0040,A808), a table's cells.
const (
	tagReferencedContentItem = 0x0040DB73
	tagCellValues            = 0x0040A808
)

// placedItem is an item of a sequence the walk went through, in a file that
// holds a structured report.
type placedItem struct {
	// in is the sequence it is in, index its position there as received, from
	// 0, and after its position once the removals are made.
	in           *placedSequence
	index, after int
	// gone is set when it leaves its sequence, or is in one that does.
	gone bool
	// inner are the sequences in it that were walked, and content its Content
	// Sequence among them, nil for none.
	inner   []*placedSequence
	content *placedSequence
	// named are the identifiers that name it.
	named []*itemReference
}

// placedSequence is a sequence the walk went through.
type placedSequence struct {
	// holder is the item it is in, nil at the top of the data set.
	holder *placedItem
	ds     *dataset.Dataset
	tag    tag.Tag
	path   string
	vr     dataelem.VR
	seq    *sequence.Sequence
	items  []*placedItem
	// taken is set when a reference took an item out of it.
	taken bool
}

// itemReference is a Referenced Content Item Identifier the profile keeps.
type itemReference struct {
	// at is the item that holds it, nil for the data set itself, and ds that
	// item's data set.
	at    *placedItem
	ds    *dataset.Dataset
	elem  *dataelem.DataElement
	vr    string
	entry int
	// to is the item it names, nil for the root of the report or none.
	to *placedItem
}

// place notes the sequence of c and its items, for a file that holds a
// structured report; nil for any other.
func (r *run) place(c *target) *placedSequence {
	if !r.top.Contains(tag.Tag(tagContentSequence)) {
		return nil
	}
	vr := c.seqVR
	if vr == "" {
		vr = c.elem.GetVR()
	}
	s := &placedSequence{holder: c.sc.place, ds: c.ds, tag: c.tag, path: c.path, vr: vr, seq: c.seq, items: make([]*placedItem, c.seq.Length())}
	for i := range s.items {
		s.items[i] = &placedItem{in: s, index: i}
	}
	content := uint32(c.tag) == tagContentSequence
	switch {
	case s.holder != nil:
		s.holder.inner = append(s.holder.inner, s)
		if content {
			s.holder.content = s
		}
	case content && len(c.seqs) == 0:
		r.content = s
	}
	r.placed = append(r.placed, s)
	return s
}

// planReferences plans the change to every identifier of the file, and the
// removal of those that name nothing (the file's comment). An error is the
// context's: a file made to cost work is left when nobody waits for it.
func (r *run) planReferences() error {
	var queue []*itemReference
	for _, f := range r.references {
		if err := r.ctx.Err(); err != nil {
			return err
		}
		to, ok := r.referred(f)
		if f.to = to; to != nil {
			to.named = append(to.named, f)
		}
		if !ok && r.en.content == nil && !r.namedAsReceived(f) {
			continue
		}
		if !ok || to != nil && to.gone {
			queue = append(queue, f)
		}
	}
	for len(queue) > 0 {
		if err := r.ctx.Err(); err != nil {
			return err
		}
		f := queue[0]
		queue = queue[1:]
		const why = "it names a content item by its position, and that item is not in the report (PS3.3 C.17.3.2.5)"
		switch {
		case f.at != nil && f.at.gone:
		case !r.goesWithItsItem(f):
			e := &r.record.Entries[f.entry]
			e.Action, e.Reason, e.Changed, e.Rule = "remove", why, true, -1
			r.ops = append(r.ops, op{kind: opRemove, ds: f.ds, tag: tag.Tag(tagReferencedContentItem)})
		default:
			s := f.at.in
			s.taken = true
			r.record.Entries = append(r.record.Entries, Entry{Path: s.path + "[" + strconv.Itoa(f.at.index) + "]", Tag: uint32(s.tag), VR: "SQ",
				Action: "remove", Rule: -1, Reason: why, Changed: true})
			queue = f.at.leave(queue)
		}
	}
	for _, s := range r.placed {
		if err := r.ctx.Err(); err != nil {
			return err
		}
		at := 0
		var items, kept []sequence.Item
		if s.taken {
			items = s.seq.Items() // a copy, so taken once
		}
		for i, it := range s.items {
			if it.gone {
				continue
			}
			it.after = at
			at++
			if s.taken {
				kept = append(kept, items[i])
			}
		}
		if s.taken && (s.holder == nil || !s.holder.gone) {
			r.ops = append(r.ops, op{kind: opSequence, ds: s.ds, tag: s.tag, seq: sequence.NewFromItems(kept...), vr: s.vr})
		}
	}
	for _, f := range r.references {
		if f.to == nil || f.to.gone || f.at != nil && f.at.gone {
			continue
		}
		r.renumber(f)
	}
	return nil
}

// goesWithItsItem reports whether the identifier f, when it goes, takes the
// item that holds it along: a content item or a cell of a table. Without a
// table that decides content items only an item that is nothing but a
// reference, one with no Value Type (PS3.3 C.17.3.2.5), does.
func (r *run) goesWithItsItem(f *itemReference) bool {
	if f.at == nil {
		return false
	}
	in := uint32(f.at.in.tag)
	if r.en.content == nil {
		_, valueType := contentItemOf(f.ds)
		return profile.IsContentItemSequence(in) && valueType == ""
	}
	return profile.IsContentItemSequence(in) || in == tagCellValues
}

// namedAsReceived reports whether the identifier f, which names no item that
// was walked, named one of the report as received: a rule took out a sequence
// around it. Nothing is changed before every change is planned, so the data
// set still holds it. A Content Sequence held as bytes counts for one that
// did.
func (r *run) namedAsReceived(f *itemReference) bool {
	b, ok := f.elem.Bytes()
	if !ok || f.vr != "UL" || len(b) == 0 || len(b)%4 != 0 || binary.LittleEndian.Uint32(b) != 1 {
		return false
	}
	in := r.top
	for b = b[4:]; len(b) > 0; b = b[4:] {
		elem, ok := in.Get(tag.Tag(tagContentSequence))
		if !ok {
			return false
		}
		seq, ok := elem.GetValue().(*sequence.Sequence)
		if !ok {
			return true
		}
		// Get refuses a position of 0 and one past the last item.
		it, err := seq.Get(int(binary.LittleEndian.Uint32(b)) - 1)
		if err != nil {
			return false
		}
		if in, ok = it.(*dataset.Dataset); !ok {
			return false
		}
	}
	return true
}

// renumber writes the identifier f as its target's position after the
// removals, where that is another.
func (r *run) renumber(f *itemReference) {
	var at []int
	for it := f.to; it != nil; it = it.in.holder {
		at = append(at, it.after+1)
	}
	out := binary.LittleEndian.AppendUint32(nil, 1)
	for _, v := range slices.Backward(at) {
		out = binary.LittleEndian.AppendUint32(out, uint32(v)) // #nosec G115 -- a position in a sequence of at most MaxElements items.
	}
	if b, ok := f.elem.Bytes(); ok && slices.Equal(b, out) {
		return
	}
	// A clean: the element stays, without what is no longer true of it. A
	// second run over the file changes nothing more.
	e := &r.record.Entries[f.entry]
	e.Action, e.Changed, e.Rule = "clean", true, -1
	e.Reason = "the position of the content item it names, which the removal of items before that one moved (PS3.3 C.17.3.2.5)"
	r.ops = append(r.ops, op{kind: opValue, ds: f.ds, tag: tag.Tag(tagReferencedContentItem), value: out, vr: vrIfUN(f.elem, f.vr)})
}

// referred returns the item the identifier f names in the report as
// received, nil with true for its root; false when it names none.
func (r *run) referred(f *itemReference) (*placedItem, bool) {
	b, ok := f.elem.Bytes()
	if !ok || f.vr != "UL" || len(b) == 0 || len(b)%4 != 0 || binary.LittleEndian.Uint32(b) != 1 {
		return nil, false
	}
	var to *placedItem
	in := r.content
	for b = b[4:]; len(b) > 0; b = b[4:] {
		n := uint64(binary.LittleEndian.Uint32(b))
		if in == nil || n == 0 || n > uint64(len(in.items)) {
			return nil, false
		}
		to = in.items[n-1]
		in = to.content
	}
	return to, true
}

// leave marks an item gone with every item in it, and adds to queue the
// identifiers that name one of them. Each item is marked once, so the work is
// one pass over the report however the identifiers chain.
func (it *placedItem) leave(queue []*itemReference) []*itemReference {
	if it.gone {
		return queue
	}
	it.gone = true
	queue = append(queue, it.named...)
	for _, s := range it.inner {
		for _, inner := range s.items {
			queue = inner.leave(queue)
		}
	}
	return queue
}
