// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"slices"
	"strconv"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/sequence"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/deid/profile"
)

// subtreeMode is how subtreeNeedles takes the values of a sequence that
// is removed or emptied.
type subtreeMode int

// The modes.
const (
	// subtreeAll: every text value, for a sequence the floor covers,
	// which as a whole names or identifies the person (Other Patient IDs
	// Sequence, Person Identification Code Sequence).
	subtreeAll subtreeMode = iota + 1
	// subtreeByPlace: each element decided at its place, for a sequence a
	// rule removes or empties.
	subtreeByPlace
	// subtreeByTag: each element decided by its tag alone, for a sequence
	// the pipeline removes that holds attributes as they were received
	// (the Original Attributes Sequence: its Modified Attributes Sequence
	// holds attributes of the data set, PS3.3 C.12.1.1.9).
	subtreeByTag
)

// subtreeNeedles keeps as needles the values inside a sequence that is
// removed or emptied. Under subtreeAll every text value is one. Otherwise
// each element is decided as walk would decide it, at its place inside
// seqs (the sequences above seq, seq's own tag last) or by its tag alone,
// and its value is a needle when the floor covers it or a rule decides it,
// and the action would remove or change it. Not every text: a description,
// a code meaning or a reason the profile keeps where it stands ("CT HEAD")
// would make clean cut it out of what the file keeps, and the check after
// refuse the file for it.
func (r *run) subtreeNeedles(seq *sequence.Sequence, seqs []uint32, path string, depth int, mode subtreeMode) error {
	if depth > MaxDepth {
		return &Failure{Cause: CauseTooDeep, Path: path}
	}
	for i, it := range seq.Items() {
		item, ok := it.(*dataset.Dataset)
		if !ok {
			continue
		}
		if err := r.subtreeItemNeedles(item, seqs, path+"["+strconv.Itoa(i)+"]/", depth, mode); err != nil {
			return err
		}
	}
	return nil
}

// subtreeItemNeedles is subtreeNeedles for one item of the sequence, at
// base (its path, ending in "/").
func (r *run) subtreeItemNeedles(item *dataset.Dataset, seqs []uint32, base string, depth int, mode subtreeMode) error {
	tags := item.Tags()
	slices.Sort(tags)
	creators := creatorsOf(item, tags)
	concept, valueType := contentItemOf(item)
	for _, t := range tags {
		r.count++
		if r.count > MaxElements {
			return &Failure{Cause: CauseTooLarge}
		}
		elem, ok := item.Get(t)
		if !ok || isCreator(t) || handled(t) {
			continue
		}
		p := base + formatTag(uint32(t))
		if inner, ok := r.sequenceOf(item, t, elem, depth); ok {
			innerSeqs, innerMode := seqs, mode
			if mode == subtreeByPlace {
				innerSeqs = slices.Concat(seqs, []uint32{uint32(t)})
			}
			if mode != subtreeAll && r.removedWhole(t, seqs, concept, valueType) {
				innerMode = subtreeAll
			}
			if err := r.subtreeNeedles(inner, innerSeqs, p, depth+1, innerMode); err != nil {
				return err
			}
			continue
		}
		raw, ok := elementText(item, t)
		vr := effectiveVR(t, elem)
		_, creator := privateCreator(t, creators)
		if !ok {
			// A value not read here goes with the sequence; but one a
			// value pattern would have read refuses the file, as where
			// it stands (withValue).
			if mode != subtreeAll {
				loc := profile.Location{Sequences: seqs, Tag: uint32(t), Creator: creator, VR: vr}
				if valueType != "" {
					loc.ContentItem, loc.ValueType = concept, valueType
				}
				unread, err := r.withValue(&loc, elem, p)
				if err != nil {
					return err
				}
				if err := patternFailure(Decide(r.en.dec, loc, r.facts), unread, p, ""); err != nil {
					return err
				}
			}
			continue
		}
		value := naming.TrimValue(vr, raw)
		if mode == subtreeAll {
			nvr := needleVR(t, vr, raw, r.sourceOf(item))
			r.needle(needleKindOf(uint32(t), nvr, basisWhole), nvr, vr, value, p, r.sourceOf(item))
			continue
		}
		loc := profile.Location{Sequences: seqs, Tag: uint32(t), Creator: creator, VR: vr}
		if valueType != "" {
			loc.ContentItem, loc.ValueType = concept, valueType
		}
		unread, err := r.withValue(&loc, elem, p)
		if err != nil {
			return err
		}
		dec := Decide(r.en.dec, loc, r.facts)
		if err := patternFailure(dec, unread, p, ruleLabel(dec)); err != nil {
			return err
		}
		act, nvr := dec.Action, needleVR(t, vr, raw, r.sourceOf(item))
		floor := floorReason(uint32(t), vr, nvr) != ""
		if floor {
			act, _ = floorAction(act, t.Group()%2 == 1)
		}
		if !floor {
			act, _ = vocabularyRemap(uint32(t), act)
		}
		if (floor || dec.Rule >= 0) && changesValue(act, vr, value) {
			r.needle(needleKindOf(uint32(t), nvr, basisOf(act)), nvr, vr, value, p, r.sourceOf(item))
		}
		r.patternNeedles(dec, act, vr, loc.Value, p)
		if err := r.redactNeedles(act, vr, value, p); err != nil {
			return err
		}
		if !floor && creator == "" && profile.IsContentValue(valueType, uint32(t)) {
			sc := scope{valueType: valueType, items: r.itemTables(item, seqs, concept, valueType)}
			if err := r.layerNeedles(loc, sc, dec.Rule, nvr, value, p, r.sourceOf(item)); err != nil {
				return err
			}
			r.overruledNeedles(loc, sc, nvr, value, p, r.sourceOf(item))
		}
	}
	return nil
}

// sequenceOf returns the sequence an element of an item is, false for any
// other element. A sequence held as UN bytes is read like any other, its text
// decoded as the file wrote it; one that cannot be read is none, and goes with
// the sequence that holds it.
func (r *run) sequenceOf(item *dataset.Dataset, t tag.Tag, elem *dataelem.DataElement, depth int) (*sequence.Sequence, bool) {
	seq, ok := elem.GetValue().(*sequence.Sequence)
	if b := unknownItems(elem, effectiveVR(t, elem)); b != nil {
		if s, err := decodeUnknownItems(b); err == nil && r.decodeRawItems(s, r.sourceOf(item), depth+1) == nil {
			return s, true
		}
	}
	return seq, ok
}

// overruledNeedles keeps as a needle the value of an item that goes, which
// the table of a layer whose own keep says nothing (saysNothing) would change
// where the item stands: no rule says so, and the walk that would have made the
// table's decision never reaches the item.
func (r *run) overruledNeedles(loc profile.Location, sc scope, nvr, value, path string, src textSource) {
	if r.en.layers == nil || sc.items == nil {
		return
	}
	for k, d := range r.en.layers.DecideLayers(loc, r.facts) {
		if a := sc.items[k].value; a != nil && r.en.content.saysNothing(k, d) && changesValue(*a, loc.VR, value) {
			r.needle(needleKindOf(loc.Tag, nvr, basisPlace), nvr, loc.VR, value, path, src)
			return
		}
	}
}

// itemTables returns what each layer's table says of the value of an item of
// a sequence that is removed or emptied, the item being in the sequences
// seqs; nil where no table is of it.
func (r *run) itemTables(item *dataset.Dataset, seqs []uint32, concept *profile.Concept, valueType string) []itemDecision {
	if r.en.content == nil || len(seqs) == 0 || !profile.IsContentItemSequence(seqs[len(seqs)-1]) {
		return nil
	}
	out := make([]itemDecision, len(r.en.content.tables))
	for k, ct := range r.en.content.tables {
		if ct != nil {
			out[k], _ = ct.decide(concept, conceptVersionOf(item), valueType, false)
		}
	}
	return out
}

// removedWhole reports whether a sequence of tag t met inside a removed
// sequence, at its place inside seqs, is one covered whole (wholeTags) that
// would be removed or emptied where it stands: always for one the floor
// covers, otherwise when a rule decides it and does not keep it. Its
// values are then needles as a whole, at whatever depth it is.
func (r *run) removedWhole(t tag.Tag, seqs []uint32, concept *profile.Concept, valueType string) bool {
	if _, ok := wholeTags[uint32(t)]; !ok {
		return false
	}
	if _, ok := floorTags[uint32(t)]; ok {
		return true
	}
	loc := profile.Location{Sequences: seqs, Tag: uint32(t), VR: "SQ"}
	if valueType != "" {
		loc.ContentItem, loc.ValueType = concept, valueType
	}
	dec := Decide(r.en.dec, loc, r.facts)
	return dec.Rule >= 0 && dec.Action.Kind != ActKeep && dec.Action.Kind != ActClean
}
