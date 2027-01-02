// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/sequence"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/deid/profile"
)

// run is one Apply: the plan of every change, made before any is applied.
type run struct {
	en     *Engine
	ctx    context.Context
	top    *dataset.Dataset
	record *Record
	facts  facts
	// station is the file's Station Name (0008,1010) as received, without
	// its padding, empty for none: a pixel template may be for one station
	// of a device (TemplateQuery.Station). It is a device's name, not a
	// patient's, and is never written anywhere but the template's look-up.
	station  string
	received map[uint32]string
	ops      []op
	count    int
	// itemNeedles are the positions in record.Needles of the values of
	// content items the table removes (removeItem, keptItemNeedles).
	itemNeedles []int
	// keptValues are the values of content items the tables keep whole
	// (noteKeptValue).
	keptValues []keptValue
	// shift is the patient's date shift in days, 0 until a date needs it.
	shift int
	// patient is Reception.Patient: the patient a job over an archive
	// gives, keying the shift in place of the Patient ID; empty for a
	// reception.
	patient string
	// labels are Reception.Labels, which a template's label and visit
	// placeholders write; nil when the caller gave none.
	labels *Labels
	// identity is the file's patient identity's key
	// (naming.PatientIdentity.Key), read as received, when hasIdentity:
	// what the date shift and the keyed hash of the Patient ID are taken
	// over.
	identity    string
	hasIdentity bool
	// assigns are the lookups whose code the table assigns on first sight,
	// asked for only once the whole plan has succeeded, so a file refused
	// for another reason takes no code from a table.
	assigns []assign
	// undo restores what apply changed, last first, should it stop part
	// way.
	undo []func()
	// source is what the file's text was written in (Reception.CharacterSet).
	source textSource
	// rawSources are the items of sequences held as UN bytes, each with
	// what its own text was written in, for the sequences held as UN bytes
	// inside it.
	rawSources map[*dataset.Dataset]textSource
	// locs, when not nil, receives the location of each element a rule
	// was asked about, by its entry's index, for an explanation (Explain).
	locs map[int]profile.Location
	// patternWork is what the file's value patterns and redacts have
	// spent of maxPatternWork.
	patternWork int64
	// listWork is what the file's redacts have spent searching for their
	// lists' terms, of maxCleanWork.
	listWork int64
	// unnamedAt is where each element no rule named is in Record.Unnamed,
	// by its key (noteUnnamed); creators are the file's private creators'
	// numbers in a key (creatorID).
	unnamedAt map[uint64]int
	creators  map[string]uint16
	// archived are Reception.Archived: UIDs kept as they are.
	archived map[string]bool
	// own are Reception.Own: paths whose value is the archive's own.
	own map[string]bool
	// placed are the sequences of a file that holds a structured report, in
	// the order they were walked, content its root's Content Sequence and
	// references its Referenced Content Item Identifiers (content_reference.go).
	placed     []*placedSequence
	content    *placedSequence
	references []*itemReference
}

// opKind is what an op does.
type opKind int

// The ops.
const (
	// opRemove removes the element.
	opRemove opKind = iota + 1
	// opValue gives an element present its new value.
	opValue
	// opNoItems leaves a sequence with no items.
	opNoItems
	// opPut gives the element its value, making it with vr when absent.
	opPut
	// opClean is opValue whose value is worked out once every needle is
	// known; it then becomes opValue, or nothing when the text is clean.
	opClean
	// opAssign is opValue whose value is the code a lookup table assigns,
	// asked for once the plan has succeeded; it then becomes opValue, or
	// nothing when the code is the value.
	opAssign
	// opSequence gives an element held as UN bytes the sequence they were
	// parsed into, and vr (SQ).
	opSequence
	// opElement puts elem in place of the element of its tag, or adds it.
	opElement
)

// op is one change of the plan.
type op struct {
	kind  opKind
	ds    *dataset.Dataset
	tag   tag.Tag
	value []byte
	// seq is opSequence's sequence.
	seq *sequence.Sequence
	// elem is opElement's element.
	elem *dataelem.DataElement
	// vr, when set, is the VR the element takes: an element made, or one
	// whose VR in the file was UN.
	vr dataelem.VR
	// text, entry and path are a clean's: its text as received, its
	// record entry and where it is.
	text    string
	entry   int
	path    string
	rule    string
	charset charsetKind
	// lists are a clean's text lists (Action.Lists).
	lists uint32
	// redacted is set for a clean whose text is no longer the element's
	// value, another layer's redact having cut it (Action.Redact): it is
	// written though the clean takes nothing more out.
	redacted bool
}

// charsetKind is what character set governs a data set's text (PS3.5
// 6.1): the nearest Specific Character Set (0008,0005), its own or an
// enclosing data set's.
type charsetKind int

// The kinds of character set.
const (
	// charsetAbsent: none is declared; text is the default repertoire.
	charsetAbsent charsetKind = iota + 1
	// charsetUTF8: ISO_IR 192, the set the library decodes text into.
	charsetUTF8
	// charsetOther: another set. The library declares ISO_IR 192 over
	// every data set whose text it decoded into UTF-8, so text under
	// another declaration is as the file wrote it, in a set this engine
	// cannot search or clean: a value of it outside the default
	// repertoire refuses the file.
	charsetOther
)

// scope is what a data set's elements inherit from the data sets around it.
type scope struct {
	charset charsetKind
	// concept is the concept name of the structured report content item
	// this data set is (PS3.3 C.17.3), nil when it is not one or has none.
	concept *profile.Concept
	// valueType is the content item's Value Type (0040,A040) without its
	// padding; empty when the data set is not a content item.
	valueType string
	// version is the Coding Scheme Version (0008,0103) the concept is
	// written with, empty for none.
	version string
	// items are what PS3.15 Table E.3.4-1 decides for the content item this
	// data set is (content.go), by each layer of the profile; nil for any
	// other data set.
	items []itemDecision
	// besides are what the tables decide for the value elements of a content
	// item that its Value Type does not declare, by tag and by each layer
	// (content_beside.go); nil when it has none.
	besides map[uint32][]itemDecision
	// place is the item this data set is, in a file that holds a structured
	// report (content_reference.go); nil for the top of the data set.
	place *placedItem
	// meanings are set for an item of the Concept Name Code Sequence of a
	// container, by each layer whose table gives the concept's meaning a
	// dummy (itemDecision.meaning); nil when none does.
	meanings []bool
	// source is what the bytes of a value the library did not decode (a
	// sequence or a private value held as UN) are written in, in this
	// data set.
	source textSource
}

// Tags the engine treats by fixed rules.
const (
	tagSpecificCharacterSet = 0x00080005
	tagPatientID            = 0x00100020
	tagValueType            = 0x0040A040
	tagConceptNameCode      = 0x0040A043
	tagCodeValue            = 0x00080100
	tagCodingScheme         = 0x00080102
	tagCodingSchemeVersion  = 0x00080103
	tagIdentityRemoved      = 0x00120062
	tagDeidMethod           = 0x00120063
	tagDeidMethodCodes      = 0x00120064
	tagTemporalModified     = 0x00280303
)

// blockKey is a private block of a data set: its group and block number.
type blockKey struct {
	group uint16
	block uint16
}

// walk plans the changes to the elements of ds, which is inside the
// sequences seqs; path is where ds is, ending in "/" unless ds is the top
// level.
func (r *run) walk(ds *dataset.Dataset, seqs []uint32, path string, sc scope) error {
	if err := r.ctx.Err(); err != nil {
		return err
	}
	tags := ds.Tags()
	slices.Sort(tags)
	creators := creatorsOf(ds, tags)
	kept := map[blockKey]bool{}
	creatorEntries := map[blockKey]int{}
	for _, t := range tags {
		r.count++
		if r.count > MaxElements {
			return &Failure{Cause: CauseTooLarge}
		}
		elem, ok := ds.Get(t)
		if !ok {
			continue
		}
		p := path + formatTag(uint32(t))
		switch {
		case isCreator(t):
			creatorEntries[blockKey{t.Group(), t.Element()}] = len(r.record.Entries)
			r.record.Entries = append(r.record.Entries, Entry{})
		case handled(t):
			h, why := profile.Pipeline(uint32(t))
			if h == profile.HandledKept && len(seqs) > 0 {
				why = profile.NestedPixelReason
			} else if h == profile.HandledKept {
				r.fixed(ds, t, elem, p, 0, why)
				break
			}
			if seq, isSeq := elem.GetValue().(*sequence.Sequence); isSeq {
				if err := r.subtreeNeedles(seq, nil, p, len(seqs)+1, subtreeByTag); err != nil {
					return err
				}
			}
			r.fixed(ds, t, elem, p, opRemove, why)
		default:
			private := t.Group()%2 == 1
			bk, creator := privateCreator(t, creators)
			removed, err := r.element(ds, t, elem, seqs, p, sc, creator)
			if err != nil {
				return err
			}
			if private && creator != "" && !removed {
				kept[bk] = true
			}
		}
	}
	for bk, i := range creatorEntries {
		t := tag.New(bk.group, bk.block)
		e := Entry{Path: path + formatTag(uint32(t)), Tag: uint32(t), VR: "LO", Rule: -1}
		if kept[bk] {
			e.Action, e.Reason = "keep", "the private creator of a block an element of which is kept (PS3.5 7.8.1)"
		} else {
			e.Action, e.Reason, e.Changed = "remove", "the private creator of a block no element of which is kept (PS3.5 7.8.1)", true
			r.ops = append(r.ops, op{kind: opRemove, ds: ds, tag: t})
		}
		r.record.Entries[i] = e
	}
	return nil
}

// creatorsOf returns the private creators of a data set by block: a
// private creator element (gggg,0010-00FF) reserves the block of its group
// (PS3.5 7.8.1), and is compared without its padding, the space or NUL
// that makes its length even (PS3.5 6.2), and any surrounding space.
func creatorsOf(ds *dataset.Dataset, tags []tag.Tag) map[blockKey]string {
	creators := map[blockKey]string{}
	for _, t := range tags {
		if isCreator(t) {
			if v, ok := elementText(ds, t); ok {
				creators[blockKey{t.Group(), t.Element()}] = strings.Trim(v, " \x00")
			}
		}
	}
	return creators
}

// handled reports whether the pipeline handles t in every file, whatever
// the profile says (profile.Pipeline): the one list the profile language
// refuses to name, so the engine and the language cannot drift apart.
func handled(t tag.Tag) bool {
	h, _ := profile.Pipeline(uint32(t))
	return h != profile.NotHandled
}

// privateCreator returns the creator of the block a private data element
// is in, "" for a standard element or one whose block has none.
func privateCreator(t tag.Tag, creators map[blockKey]string) (blockKey, string) {
	if t.Group()%2 == 1 && t.Element()>>8 >= 0x10 {
		bk := blockKey{t.Group(), t.Element() >> 8}
		return bk, creators[bk]
	}
	return blockKey{}, ""
}

// fixed records an element the engine treats by a fixed rule, and plans
// its removal when kind is opRemove.
func (r *run) fixed(ds *dataset.Dataset, t tag.Tag, elem *dataelem.DataElement, path string, kind opKind, reason string) {
	e := Entry{Path: path, Tag: uint32(t), VR: effectiveVR(t, elem), Action: "keep", Rule: -1, Reason: reason}
	if kind == opRemove {
		e.Action, e.Changed = "remove", true
		r.ops = append(r.ops, op{kind: opRemove, ds: ds, tag: t})
	}
	r.record.Entries = append(r.record.Entries, e)
}

// element plans the change to one element by the rule the profile's
// precedence chooses, or by the floor, and reports whether the element is
// removed.
func (r *run) element(ds *dataset.Dataset, t tag.Tag, elem *dataelem.DataElement, seqs []uint32, path string, sc scope, creator string) (bool, error) {
	vr := effectiveVR(t, elem)
	unItems := unknownItems(elem, vr)
	if unItems != nil {
		vr = "SQ"
	}
	if err := checkText(elem, vr, sc.charset); err != nil {
		return false, &Failure{Cause: CauseBadValue, Path: path}
	}
	loc := profile.Location{Sequences: seqs, Tag: uint32(t), Creator: creator, VR: vr}
	if sc.valueType != "" {
		loc.ContentItem, loc.ValueType = sc.concept, sc.valueType
	}
	unread, err := r.withValue(&loc, elem, path)
	if err != nil {
		return false, err
	}
	dec := Decide(r.en.dec, loc, r.facts)
	if err := patternFailure(dec, unread, path, ruleLabel(dec)); err != nil {
		return false, err
	}
	// The value element of a content item the table decides takes the
	// table's action (content.go).
	dec, tabled := r.contentDecision(loc, sc, dec)
	if err := patternFailure(dec, unread, path, ruleLabel(dec)); err != nil {
		return false, err
	}
	if dec.Rule < 0 && !tabled {
		r.noteUnnamed(uint32(t), creator, vr)
	}
	e := Entry{Path: path, Tag: uint32(t), VR: vr, Action: dec.Action.Kind.String(), Rule: dec.Rule, RuleName: dec.Name, Origin: dec.Origin, Reason: dec.Reason, PatternMatches: len(dec.PatternMatches)}
	raw, _ := elementText(ds, t)
	nvr := needleVR(t, vr, raw, sc.source)
	c := &target{ds: ds, tag: t, elem: elem, vr: vr, nvr: nvr, seqs: seqs, path: path, entry: len(r.record.Entries), sc: sc}
	switch {
	case dec.Rule >= 0:
		c.byRule = true
		c.rule = ruleLabel(dec)
	case tabled:
		// The table decided, as a rule would: what it removes or replaces
		// is a needle, searched for after.
		c.byRule = true
		c.rule = contentTableLabel
	}
	act := dec.Action
	if dec.Rule < 0 && act.Kind == ActKeep && r.overlayGoes(loc) {
		act = Action{Kind: ActRemove}
		e.Action, e.Reason = act.Kind.String(), "the rest of an overlay whose Overlay Data the profile does not keep (PS3.3 C.9.2)"
	}
	if why := floorReason(uint32(t), vr, nvr); why != "" {
		c.floor = true
		if fa, changed := floorAction(act, t.Group()%2 == 1); changed {
			act = fa
			e.Action, e.Rule, e.RuleName, e.Origin, e.PatternMatches = fa.Kind.String(), -1, "", "", 0
			e.Reason = "the engine never keeps " + why + ", whatever the profile decides"
			c.byRule, c.rule = false, ""
		}
	}
	// The floor goes first: what it covers it removes.
	if ra, remapped := vocabularyRemap(uint32(t), act); remapped && !c.floor {
		act = ra
		e.Action, e.Rule, e.RuleName, e.Origin, e.PatternMatches = ra.Kind.String(), -1, "", "", 0
		e.Reason = "a vocabulary's UID that is not public may name the institution, so it is remapped unless the standard registers it (PS3.16 8)"
		c.byRule, c.rule = false, ""
	}
	c.seq, _ = elem.GetValue().(*sequence.Sequence)
	c.unItems = unItems
	if act.Kind == ActKeep && vr == "UN" && creator != "" && !c.floor {
		r.keepSafePrivate(c, creator, &e)
	}
	if r.locs != nil {
		r.locs[len(r.record.Entries)] = loc
	}
	r.record.Entries = append(r.record.Entries, e)
	r.patternNeedles(dec, act, vr, loc.Value, path)
	if tabled && act.Kind == ActRemove {
		for _, d := range sc.besides[uint32(t)] {
			if d.identifies {
				r.identifyingNeedle(ds, t, path, d)
				break
			}
		}
	}
	if _, other := contentElement(loc, sc); other || creator == "" && profile.IsContentValue(sc.valueType, uint32(t)) {
		if err := r.layerNeedles(loc, sc, dec.Rule, nvr, naming.TrimValue(vr, raw), path, sc.source); err != nil {
			return false, err
		}
	}
	if act.Kind == ActKeep && !c.floor && c.seq == nil && c.unItems == nil {
		r.noteKeptValue(ds, t, loc, sc, raw)
		r.noteKeptDevice(ds, t, loc, dec, raw)
	}
	if uint32(t) == tagReferencedContentItem && c.seq == nil && (act.Kind == ActKeep || act.Kind == ActClean || act.Kind == ActRedact) {
		r.references = append(r.references, &itemReference{at: sc.place, ds: ds, elem: elem, vr: vr, entry: c.entry})
	}
	return r.act(c, act, dec.VRs)
}

// charsetVRs are the VRs whose value is text in the data set's character set
// (PS3.5 6.1.2.3, 6.2): every one the library decodes into UTF-8.
var charsetVRs = map[string]bool{
	"AE": true, "AS": true, "CS": true, "DA": true, "DS": true, "DT": true, "IS": true, "LO": true, "LT": true,
	"PN": true, "SH": true, "ST": true, "TM": true, "UC": true, "UI": true, "UR": true, "UT": true,
}

// checkText refuses a text value the engine could not search or clean
// safely: one outside the default repertoire under a character set the
// library did not decode it from, or one that is not valid UTF-8 where the
// library decoded it into UTF-8. A needle taken from such a value, or a
// clean of it, would compare bytes of different sets.
func checkText(elem *dataelem.DataElement, vr string, cs charsetKind) error {
	if !charsetVRs[vr] {
		return nil
	}
	b, ok := elem.Bytes()
	if !ok || isASCII(string(b)) {
		return nil
	}
	if cs == charsetOther || !utf8.Valid(b) {
		return errNotText
	}
	return nil
}

// items plans the changes inside a sequence's items, and returns the items
// PS3.15 Table E.3.4-1 removes, by index (content.go); dummies says which
// layers of the profile give a Content Sequence a dummy, nil for none. placed
// is the sequence's place in a report (place), nil for none.
func (r *run) items(seq *sequence.Sequence, seqs []uint32, t tag.Tag, path string, sc scope, dummies []bool, placed *placedSequence) ([]int, error) {
	if seq.Length() == 0 {
		return nil, nil
	}
	if len(seqs)+1 > MaxDepth {
		return nil, &Failure{Cause: CauseTooDeep, Path: path}
	}
	inner := slices.Concat(seqs, []uint32{uint32(t)})
	var removed []int
	for i, it := range seq.Items() {
		// An item that is removed is not walked, where the context is read.
		if err := r.ctx.Err(); err != nil {
			return nil, err
		}
		item, ok := it.(*dataset.Dataset)
		if !ok {
			return nil, &Failure{Cause: CauseBadValue, Path: path}
		}
		isc := scope{charset: charsetOf(item, sc.charset), source: sc.source}
		if src, ok := r.rawSources[item]; ok {
			isc.source = src
		}
		isc.concept, isc.valueType = contentItemOf(item)
		if uint32(t) == tagConceptNameCode {
			isc.meanings = meaningsOf(sc.items)
		}
		if placed != nil {
			isc.place = placed.items[i]
		}
		at := path + "[" + strconv.Itoa(i) + "]"
		if r.en.content != nil && profile.IsContentItemSequence(uint32(t)) {
			isc.version = conceptVersionOf(item)
			decided, gone := r.decideItem(item, inner, isc, dummies)
			if gone != nil {
				if err := r.removeItem(item, inner, at, *gone, isc.valueType, dummies); err != nil {
					return nil, err
				}
				removed = append(removed, i)
				if placed != nil {
					placed.items[i].gone = true
				}
				continue
			}
			isc.items = decided
			isc.besides = r.besides(item, isc.valueType, dummies)
		}
		if err := r.walk(item, inner, at+"/", isc); err != nil {
			return nil, err
		}
	}
	return removed, nil
}

// changesValue reports whether an action removes or changes a value of VR
// vr: every action but keep and clean (which leave what they do not
// recognize) and redact (which keeps what it does not cut, its cuts being
// needles of their own), a generalization that leaves the value as it is
// (an age under 90), and a constant equal to the value.
func changesValue(a Action, vr, value string) bool {
	switch a.Kind {
	case ActKeep, ActClean, ActRedact:
		return false
	case ActGeneralize:
		var out string
		var err error
		if vr == "AS" {
			out, err = generalizeAge(value)
		} else {
			out, err = generalizeDate(value)
		}
		return err != nil || out != value
	case ActReplace, ActSet:
		return a.Template != "" || a.Constant != value
	}
	return true
}

// shiftDays returns the patient's date shift, working it out the first
// time a date needs it.
func (r *run) shiftDays(path, rule string) (int, error) {
	if r.shift > 0 {
		return r.shift, nil
	}
	id, ok := r.patient, r.patient != ""
	if !ok {
		id, ok = r.identity, r.hasIdentity
	}
	if !ok || id == "" {
		return 0, &Failure{Cause: CauseNoPatient, Path: path, Rule: rule}
	}
	r.shift = ShiftDays(r.en.keys.Date, id, r.en.dec.DateShiftDays())
	return r.shift, nil
}

// receivedValue is a top-level element's value as received, for a
// template's placeholder.
func (r *run) receivedValue(t uint32) (string, bool) {
	v, ok := r.received[t]
	if ok && v != "" {
		// A Patient ID whose identity could not be read answers absent,
		// so the template fails (CauseBadValue) rather than hash it alone.
		v, ok = r.hashInput(r.top, tag.Tag(t), v)
	}
	return v, ok
}

// text returns an element's value as text without its padding, refusing a
// value not in memory or longer than MaxValueLength.
func (r *run) text(ds *dataset.Dataset, t tag.Tag, vr string) (string, error) {
	elem, ok := ds.Get(t)
	if !ok {
		return "", errNotText
	}
	b, ok := elem.Bytes()
	if !ok || len(b) > MaxValueLength {
		return "", errNotText
	}
	return naming.TrimValue(vr, string(b)), nil
}
