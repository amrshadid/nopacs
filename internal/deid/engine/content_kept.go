// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"slices"
	"strconv"
	"strings"

	"github.com/amrshadid/go-dicom/anonymize"
	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/sequence"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/deid/textmatch"
)

// The values of content items PS3.15 Table E.3.4-1 keeps, and the check
// after.
//
// An option can keep a value at one place of a report that the tables take
// out at another: under Retain Device Identity the Device Observer UID
// (121012) stays, while the same UID under Device Role in Procedure
// (113876), a coded item the table does not list, goes with that item. The
// value taken out is searched for, and its kept copy would hold every such
// file for what the profile says to keep.
//
// So the engine says where such values stay (Written.Kept), and which of the
// values it took out may stand there (Needle.Identity). The check after
// passes over a match only when the place is one the engine names, the needle
// names the same kind of thing the option keeps there, a device or an
// institution, and the match is the whole of the value there. The place is
// excused, never the value: a copy in any other element holds the file, as
// does a longer text that holds the value.
//
// What may be excused is a list (identityItems, and one attribute), and
// anything not on it holds the file: a Patient ID, a telephone number or a
// study's UID typed where a device's or an organization's name belongs is the
// patient's, and a list of what is the patient's would miss the attribute
// nobody thought of. Nor is a value excused that another content item has too
// (heldElsewhere).
//
// A device's UID has one place more, outside the report: the Device UID
// (0018,1002) at the top of the data set (noteKeptDevice). Retain Device
// Identity keeps it too (PS3.15 Table E.1-1), and in a report it is expected to
// be the Device Observer UID (PS3.3 C.7.5.1).
//
// Two things are let through. A text outside the content items that makes no
// needle, a description, a patient's comment or a private value, may have held
// the same value: it goes as the profile says and is searched for nowhere, so
// it does not stop the excuse. And an issuer, a signer's organization or a
// device's UID that is in truth the patient's (an identifier typed in the
// wrong item) passes where the option keeps its copy, when nothing else in the
// file says so.

// RetainedIdentity is whose identity an option of PS3.15 Annex E retains.
type RetainedIdentity uint8

// The identities. The zero value is none: a value that is searched for
// everywhere.
const (
	// IdentityDevice is a device's (Retain Device Identity, PS3.15 E.3.8).
	IdentityDevice RetainedIdentity = iota + 1
	// IdentityInstitution is an institution's (Retain Institution Identity,
	// PS3.15 E.3.11).
	IdentityInstitution
)

// KeptPlace is where a value stays that the tables take out elsewhere: a
// content item's by PS3.15 Table E.3.4-1, or the Device UID (0018,1002) at the
// top of the data set by Table E.1-1.
type KeptPlace struct {
	// Path is the value's path in the data set as written.
	Path string
	// Identity is whose identity the option that keeps it retains.
	Identity RetainedIdentity
}

// tagVerifyingObserver is the Verifying Observer Sequence (0040,A073), and
// tagVerifyingOrganization the Verifying Organization (0040,A027) in an item
// of it: the organization of one who signed the report (PS3.3 C.17.2), which
// no option keeps. It is the one attribute whose value may stand where an
// item of the same identity is kept. The attributes the options keep beside
// the report (Station Name, Institution Name) are not taken out where they
// keep the items, but by a person's own rule.
const (
	tagVerifyingObserver     = 0x0040A073
	tagVerifyingOrganization = 0x0040A027
)

// identityItem is a concept of PS3.16 and the value type it is used with.
type identityItem struct {
	concept   profile.Concept
	valueType string
}

// identityItems are the content items whose value may stand where an item of
// the same identity is kept. A UID is a device's only by its item's concept:
// the same attribute, UID (0040,A124), holds a study's or a subject's in
// another. Not here: the items of a device that is the subject of the report
// (121196, 121198) and a Unique Device Identifier (LN 74711-3), for that
// device can be the patient's implant; and the names and serial numbers the
// options keep wherever they stand (121009, 121013), which are never taken
// out where another is kept.
var identityItems = map[identityItem]RetainedIdentity{
	{profile.Concept{Scheme: "DCM", Value: "121012"}, "UIDREF"}: IdentityDevice,      // Device Observer UID
	{profile.Concept{Scheme: "DCM", Value: "113872"}, "TEXT"}:   IdentityInstitution, // Person ID Issuer
}

// tagDeviceUID is the Device UID (0018,1002), in a report the same UID as its
// Device Observer UID (121012), as PS3.3 C.7.5.1 expects.
const tagDeviceUID = 0x00181002

// noteKeptDevice notes the element at loc of ds, whose value raw the decision
// dec keeps, when it is the Device UID at the top of the data set, Retain
// Device Identity keeps it in every layer of the profile built on the basic
// profile, and every other layer says nothing of it or keeps it by Annex E. One
// in a sequence may be another device's, and one a rule of a person's own
// names, even to keep it, is that person's to judge: neither is noted.
func (r *run) noteKeptDevice(ds *dataset.Dataset, t tag.Tag, loc profile.Location, dec Decision, raw string) {
	if uint32(t) != tagDeviceUID || len(loc.Sequences) != 0 || len(raw) > maxKeptValue || r.en.content == nil {
		return
	}
	retained := false
	for _, ct := range r.en.content.tables {
		if ct == nil {
			continue
		}
		if retained = ct.has(anonymize.ColumnRetainDeviceIdentity); !retained {
			return
		}
	}
	decisions := []Decision{dec}
	if r.en.layers != nil {
		decisions = append(decisions, r.en.layers.DecideLayers(loc, r.facts)...)
	}
	for _, d := range decisions {
		if _, _, annexE := profile.AnnexEName(d.Origin); d.Action.Kind != ActKeep || d.Rule >= 0 && !annexE {
			return
		}
	}
	if retained {
		r.keptValues = append(r.keptValues, keptValue{item: ds, tag: t, attribute: true, value: foldKept(raw), identity: IdentityDevice})
	}
}

// keptIdentity is whose identity the option that keeps the value of a row of
// the table retains, 0 for an option of another purpose (Retain UIDs).
func (ct *contentTable) keptIdentity(row anonymize.ContentItemEntry) RetainedIdentity {
	switch {
	case ct.has(anonymize.ColumnRetainDeviceIdentity) && row.Code(anonymize.ColumnRetainDeviceIdentity) == "K":
		return IdentityDevice
	case ct.has(anonymize.ColumnRetainInstitutionIdentity) && row.Code(anonymize.ColumnRetainInstitutionIdentity) == "K":
		return IdentityInstitution
	}
	return 0
}

// keptValue is an element whose value the tables keep whole: the value of a
// content item, or the Device UID of the data set.
type keptValue struct {
	item *dataset.Dataset
	tag  tag.Tag
	// concept and valueType are what the item said it was, as received.
	concept   profile.Concept
	valueType string
	// attribute is set for the Device UID of the data set, which is no item.
	attribute bool
	// value is the value, folded (foldKept), and identity whose it is.
	value    string
	identity RetainedIdentity
}

// foldKept is the form in which the check after compares texts, without
// padding, so what is one value to it is one here.
func foldKept(v string) string { return strings.Trim(profile.FoldText(strings.Trim(v, " \x00")), " ") }

// maxKeptValue and maxKeptBytes bound one value that may be excused and all of
// them together, in bytes: a name or a UID is short (PS3.5 6.2), and the
// search for the values holds tens of bytes for each of theirs.
const (
	maxKeptValue = 1024
	maxKeptBytes = 256 << 10
)

// noteKeptValue notes the element at loc of ds, in a scope sc, whose value raw
// the profile keeps, when it is the value of a content item whose row of Table
// E.3.4-1 keeps it (K), for an identity, in every layer of the profile that
// has a table; the table keeps no row for two identities. An item the table
// does not list, or cleans, and one only a rule of a person's own keeps, is
// not noted: a value there may have stayed unseen.
func (r *run) noteKeptValue(ds *dataset.Dataset, t tag.Tag, loc profile.Location, sc scope, raw string) {
	if value, _ := contentElement(loc, sc); !value || sc.concept == nil || len(raw) > maxKeptValue {
		return
	}
	var identity RetainedIdentity
	for k, ct := range r.en.content.tables {
		if ct == nil {
			continue
		}
		if identity = sc.items[k].keeps; identity == 0 {
			return
		}
	}
	if identity != 0 {
		r.keptValues = append(r.keptValues, keptValue{item: ds, tag: t, concept: *sc.concept, valueType: sc.valueType, value: foldKept(raw), identity: identity})
	}
}

// matchKept marks the needles that may stand where a value of keptValues does
// (Needle.Identity): of the same value, from an element that names a device or
// an institution, no person's own rule having a say in it (identitySources).
// The kept values no needle matches are dropped, so the record names few
// places. It reads the data set as received, before the plan is applied.
func (r *run) matchKept() {
	if len(r.keptValues) == 0 {
		return
	}
	type match struct {
		value    string
		identity RetainedIdentity
	}
	values := map[string]bool{}
	for _, k := range r.keptValues {
		values[k.value] = true
	}
	may := func(n *Needle) bool {
		return (n.Kind == NeedleText || n.Kind == NeedleUID) && values[foldKept(n.Value)]
	}
	sources := identities{at: map[string]RetainedIdentity{}, known: map[valuePlace]bool{}}
	for i := range r.record.Needles {
		if n := &r.record.Needles[i]; may(n) {
			sources.at[n.Path] = 0
		}
	}
	if len(sources.at) == 0 {
		r.keptValues = nil
		return
	}
	r.identitySources(sources)
	if !r.heldElsewhere(values, sources.known) {
		r.keptValues = nil
		return
	}
	matched := map[match]bool{}
	for i := range r.record.Needles {
		if n := &r.record.Needles[i]; may(n) && sources.at[n.Path] != 0 {
			n.Identity = sources.at[n.Path]
			matched[match{foldKept(n.Value), n.Identity}] = true
		}
	}
	r.keptValues = slices.DeleteFunc(r.keptValues, func(k keptValue) bool { return !matched[match{k.value, k.identity}] })
}

// valuePlace is an element of a content item.
type valuePlace struct {
	item *dataset.Dataset
	tag  tag.Tag
}

// identities is what identitySources reads and answers.
type identities struct {
	// at is whose identity the element at each path names, by the paths of
	// needles, 0 for none.
	at map[string]RetainedIdentity
	// known are the values of content items that are kept or name an identity.
	known map[valuePlace]bool
}

// identitySources sets in s.at whose identity the element at each path names,
// leaving 0 for an element that is not one of identityItems or the Verifying
// Organization, and for one a person's own rule changes, itself, a content item
// it is in or a sequence that holds it: that person wants the value gone
// wherever it is. Only the Verifying Observer Sequence and the content tree are
// looked into. It adds to s.known the values it finds so, and the kept ones.
func (r *run) identitySources(s identities) {
	note := func(path string, identity RetainedIdentity) {
		if _, wanted := s.at[path]; wanted {
			s.at[path] = identity
		}
	}
	r.eachItem(r.top, tagVerifyingObserver, "", nil, scope{}, false, func(item *dataset.Dataset, base string, seqs []uint32, site bool) {
		path := base + formatTag(tagVerifyingOrganization)
		if !site && !r.siteChanges(item, tagVerifyingOrganization, path, seqs, scope{}) {
			note(path, IdentityInstitution)
		}
	})
	for _, k := range r.keptValues {
		s.known[valuePlace{k.item, k.tag}] = true
	}
	var walk func(ds *dataset.Dataset, base string, seqs []uint32, sc scope, site bool)
	walk = func(ds *dataset.Dataset, base string, seqs []uint32, sc scope, site bool) {
		r.eachItem(ds, tagContentSequence, base, seqs, sc, site, func(item *dataset.Dataset, base string, seqs []uint32, site bool) {
			var isc scope
			isc.concept, isc.valueType = contentItemOf(item)
			var values []tag.Tag
			for _, t := range item.Tags() {
				if profile.IsContentValue(isc.valueType, uint32(t)) {
					values = append(values, t)
					site = site || r.siteChanges(item, uint32(t), base+formatTag(uint32(t)), seqs, isc)
				}
			}
			var identity RetainedIdentity
			if isc.concept != nil && !site {
				identity = identityItems[identityItem{*isc.concept, isc.valueType}]
			}
			if identity != 0 {
				for _, t := range values {
					note(base+formatTag(uint32(t)), identity)
					s.known[valuePlace{item, t}] = true
				}
			}
			walk(item, base, seqs, isc, site)
		})
	}
	walk(r.top, "", nil, scope{}, false)
}

// heldElsewhere sets to false each of values, the kept values folded
// (foldKept), that an element of a content item not in known has too, or one
// of a sequence in it, in any sequence of content items at any depth: the
// table gives some identifiers a dummy (Subject ID, 121030), which makes no
// needle of the value, and an item with no Value Type is not decided by it at
// all. A text has a value it holds anywhere in it; a UID only one it is,
// whole, for a UID another is made from (an irradiation event's from its
// device's) is another. It returns false when some item could not be read, a
// sequence held as UN bytes among them, or the values are too many: none is
// then excused. The work is one pass over the texts, however many the values
// are.
func (r *run) heldElsewhere(values map[string]bool, known map[valuePlace]bool) bool {
	size := 0
	names := make([]string, 0, len(values))
	patterns := make([][]byte, 0, len(values))
	for v := range values {
		if v == "" {
			continue
		}
		size += len(v)
		names, patterns = append(names, v), append(patterns, []byte(v))
	}
	if len(patterns) == 0 || size > maxKeptBytes {
		return false
	}
	m := textmatch.New(patterns)
	budget := int64(maxCleanWork)
	look := func(item *dataset.Dataset, t tag.Tag, elem *dataelem.DataElement) bool {
		v, ok := elementText(item, t)
		if !ok {
			return false
		}
		if effectiveVR(t, elem) == "UI" {
			for part := range strings.SplitSeq(v, `\`) {
				if f := foldKept(part); values[f] {
					values[f] = false
				}
			}
			return true
		}
		_, err := m.Scan(r.ctx, []byte(profile.FoldText(v)), &budget, func(pat, _ int) { values[names[pat]] = false })
		return err == nil
	}
	var walk func(ds *dataset.Dataset, item bool, depth int) bool
	walk = func(ds *dataset.Dataset, item bool, depth int) bool {
		if depth > MaxDepth {
			return false
		}
		for _, t := range ds.Tags() {
			elem, ok := ds.Get(t)
			if !ok {
				continue
			}
			content := profile.IsContentItemSequence(uint32(t))
			if seq, ok := elem.GetValue().(*sequence.Sequence); ok {
				for _, it := range seq.Items() {
					if inner, ok := it.(*dataset.Dataset); !ok || !walk(inner, item || content, depth+1) {
						return false
					}
				}
				continue
			}
			if t.Group()%2 == 0 && (content || unknownItems(elem, string(elem.GetVR())) != nil) {
				if b, ok := elem.Bytes(); !ok || len(b) > 0 {
					return false
				}
			}
			if item && !known[valuePlace{ds, t}] && !look(ds, t, elem) {
				return false
			}
		}
		return true
	}
	return walk(r.top, false, 0)
}

// eachItem calls f for each item of the sequence t of ds, which is at base in
// the sequences seqs, with the item's own base and sequences. site is whether a
// person's own rule changes what ds is in; f is told whether one changes that
// or the sequence.
func (r *run) eachItem(ds *dataset.Dataset, t uint32, base string, seqs []uint32, sc scope, site bool, f func(item *dataset.Dataset, base string, seqs []uint32, site bool)) {
	elem, ok := ds.Get(tag.Tag(t))
	if !ok {
		return
	}
	seq, ok := elem.GetValue().(*sequence.Sequence)
	if !ok {
		return
	}
	site = site || r.siteChanges(ds, t, base+formatTag(t), seqs, sc)
	inner := slices.Concat(seqs, []uint32{t})
	for i, it := range seq.Items() {
		if item, ok := it.(*dataset.Dataset); ok {
			f(item, base+formatTag(t)+"["+strconv.Itoa(i)+"]/", inner, site)
		}
	}
}

// siteChanges reports whether, in any layer of the profile, a rule a person
// wrote, or one of a base outside Annex E, decides the element t of ds, at
// path in the sequences seqs and the scope sc, other than by keeping it. An
// element that cannot be judged is taken for one.
func (r *run) siteChanges(ds *dataset.Dataset, t uint32, path string, seqs []uint32, sc scope) bool {
	elem, ok := ds.Get(tag.Tag(t))
	if !ok {
		return true
	}
	loc := profile.Location{Sequences: seqs, Tag: t, VR: effectiveVR(tag.Tag(t), elem)}
	if sc.valueType != "" {
		loc.ContentItem, loc.ValueType = sc.concept, sc.valueType
	}
	if unread, err := r.withValue(&loc, elem, path); unread != "" || err != nil {
		return true
	}
	decisions := []Decision{Decide(r.en.dec, loc, r.facts)}
	if r.en.layers != nil {
		decisions = r.en.layers.DecideLayers(loc, r.facts)
	}
	return slices.ContainsFunc(decisions, func(d Decision) bool {
		_, _, annexE := profile.AnnexEName(d.Origin)
		return d.Rule >= 0 && !annexE && d.Action.Kind != ActKeep
	})
}

// noteKept says in the record where each value of keptValues is in the data
// set as changed: the items removed before one move it up its sequence, so
// its place is known only once every change is made. An item whose concept
// name or value type a rule took out or changed is no longer the item the
// table keeps, and is not named.
func (r *run) noteKept() {
	if len(r.keptValues) == 0 {
		return
	}
	kept := map[*dataset.Dataset][]keptValue{}
	for _, k := range r.keptValues {
		if k.attribute {
			kept[k.item] = append(kept[k.item], k)
		} else if concept, valueType := contentItemOf(k.item); concept != nil && *concept == k.concept && valueType == k.valueType {
			kept[k.item] = append(kept[k.item], k)
		}
	}
	var walk func(ds *dataset.Dataset, base string)
	walk = func(ds *dataset.Dataset, base string) {
		for _, k := range kept[ds] {
			r.record.Written.Kept = append(r.record.Written.Kept, KeptPlace{Path: base + formatTag(uint32(k.tag)), Identity: k.identity})
		}
		for _, t := range ds.Tags() {
			elem, ok := ds.Get(t)
			if !ok {
				continue
			}
			seq, ok := elem.GetValue().(*sequence.Sequence)
			if !ok {
				continue
			}
			for i, it := range seq.Items() {
				if item, ok := it.(*dataset.Dataset); ok {
					walk(item, base+formatTag(uint32(t))+"["+strconv.Itoa(i)+"]/")
				}
			}
		}
	}
	walk(r.top, "")
}
