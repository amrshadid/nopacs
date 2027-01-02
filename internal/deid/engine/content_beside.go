// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"maps"
	"slices"
	"strings"

	"github.com/amrshadid/go-dicom/anonymize"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/deid/profile"
)

// Values of a structured report no Value Type declares, and the cells of its
// tables.
//
// A content item says in Value Type (0040,A040) which element holds its
// value (PS3.3 C.17.3). Nothing stops a file from holding another beside it:
// a Text Value in an item typed NUM or CODE, or in one with no type. What the
// item declares says nothing of that element, and PS3.15 Table E.1-1 has no
// row for Text Value (0040,A160), so a name typed there stayed. So each value
// element an item holds beside the declared one is decided by the value type
// it belongs to, as the value of an item Table E.3.4-1 does not list
// (contentTable.notListed): under the Clean Structured Content Option a text
// is cleaned, a name given a dummy, a UID remapped; in a report the basic
// profile gives a dummy the element goes. Where the item's concept has a row
// for that value type that takes out more, a removal or a dummy, the row
// decides, and a value it removes that names or identifies is searched for.
// The root of the report is a content item too, which no table decides: each of
// its value elements is, the one its Value Type declares with them.
//
// A Text Value may stand where no content item is: in a table, its cell or a
// column's definition, in an item of a measured value, a code or a reference, or
// in a file that is no report. PS3.3 gives the element to content items alone,
// so wherever it is, it is a text a person typed: cleaned under the option and
// removed without it. The other value elements have their rows of Table E.1-1,
// at any depth.
//
// A cell of a TABLE item holds its value in an element named for its VR, a
// Selector Attribute's (PS3.3 C.18.10). Table E.1-1 has rows for most of them
// and none for Selector UC Value (0072,006F), the one free text a cell may
// hold: it is cleaned under the option and left empty without it (PS3.15
// E.3.4). Of the others with no row, Selector UI Value is decided as any UID of
// a report, and those of bytes no reader looks into, which a cell may not
// hold, are left empty as Selector OB Value is given a dummy. Numbers and
// codes say what was observed, and stay.
//
// These decisions only tighten: the profile's own decision stands wherever it
// takes out as much (tableOver).

// inReportContent reports whether an element in the sequences seqs is in the
// content of a structured report: in a content item, or in the table of one.
func inReportContent(seqs []uint32) bool {
	return slices.ContainsFunc(seqs, func(s uint32) bool { return s == profile.TagTabulatedValues || profile.IsContentItemSequence(s) })
}

// isLoose reports whether the element at loc is one loose decides, where it is
// neither the value of a content item nor one beside it: a cell's, or a Text
// Value anywhere.
func isLoose(loc profile.Location) bool {
	switch {
	case loc.Creator != "":
		return false
	case loc.Tag == profile.TagTextValue:
		return true
	}
	return (loc.Tag == profile.SelectorUCValue || loc.Tag == profile.SelectorUIValue || profile.IsSelectorBytes(loc.Tag)) &&
		inReportContent(loc.Sequences)
}

// loose returns what the table's version does to the element of tag t of a
// table's cell, or to a Text Value in no content item (isLoose), nil for no
// version built on the basic profile.
func (ct *contentTable) loose(t uint32) (*Action, string) {
	const typed = "a text in no content item (PS3.3 C.17.3), which PS3.15 Table E.1-1 has no row for: "
	const why = "a cell of a structured report's table (PS3.3 C.18.10), which PS3.15 Table E.1-1 has no row for: "
	switch {
	case ct == nil:
		return nil, ""
	case t == profile.TagTextValue && ct.has(anonymize.ColumnCleanStructuredContent):
		return &Action{Kind: ActClean}, typed + "cleaned (PS3.15 E.3.4)"
	case t == profile.TagTextValue:
		return &Action{Kind: ActRemove}, typed + "it stays only under the Clean Structured Content Option (PS3.15 E.3.4)"
	case t == profile.SelectorUIValue && ct.has(anonymize.ColumnRetainUIDs):
		return &Action{Kind: ActKeep}, why + "a UID, kept under Retain UIDs"
	case t == profile.SelectorUIValue:
		return &Action{Kind: ActUID}, why + "a UID, remapped"
	case t == profile.SelectorUCValue && ct.has(anonymize.ColumnCleanStructuredContent):
		return &Action{Kind: ActClean}, why + "a text, cleaned (PS3.15 E.3.4)"
	case t == profile.SelectorUCValue:
		return &Action{Kind: ActEmpty}, why + "a text, which stays only under the Clean Structured Content Option (PS3.15 E.3.4)"
	}
	return &Action{Kind: ActEmpty}, why + "bytes nothing here reads"
}

// besides returns what each layer's table says of the value elements of item
// that its Value Type valueType does not declare, by tag, of every one for a
// valueType of ""; nil when it holds none. dummies is as in decideItem.
func (r *run) besides(item *dataset.Dataset, valueType string, dummies []bool) map[uint32][]itemDecision {
	var out map[uint32][]itemDecision
	for _, t := range item.Tags() {
		kind := profile.ContentValueType(uint32(t))
		if kind == "" || profile.IsContentValue(valueType, uint32(t)) {
			continue
		}
		if out == nil {
			out = map[uint32][]itemDecision{}
		}
		concept, version := conceptOf(item), conceptVersionOf(item)
		says := make([]itemDecision, len(r.en.content.tables))
		for k, ct := range r.en.content.tables {
			if ct != nil {
				says[k] = ct.beside(concept, version, kind, dummies != nil && dummies[k])
			}
		}
		out[uint32(t)] = says
	}
	return out
}

// beside is what the table does to a value element of value type kind in an
// item of concept (nil for none) that declares another: its value, nil where
// the profile's rules decide it.
func (ct *contentTable) beside(concept *profile.Concept, version, kind string, dummy bool) itemDecision {
	const why = "a value in a report's root, or one its content item's Value Type does not declare (PS3.3 C.17.3): "
	out, _ := ct.notListed(kind, dummy)
	if concept != nil {
		if d, ok := ct.decide(concept, version, kind, dummy); ok && (d.remove || !out.remove && d.value != nil && d.value.Kind == ActDummy) {
			out = d
		}
	}
	// Of the item no more than this value goes: what it declares stands.
	if out.remove {
		out.value = &Action{Kind: ActRemove}
	}
	return itemDecision{value: out.value, identifies: out.identifies, twin: out.twin, reason: why + out.reason}
}

// srClasses begins the UID of every SOP class of structured reports, the
// retired ones and the Key Object Selection among them (PS3.4 B.5, PS3.6
// Table A-1).
const srClasses = "1.2.840.10008.5.1.4.1.1.88."

// rootBesides is besides for every value element of the root of the report,
// whose Concept Name is at the top of the data set (PS3.3 C.17.3); nil for a
// data set that is no report: one with no Value Type and no Content Sequence,
// of another SOP class.
func (r *run) rootBesides() map[uint32][]itemDecision {
	_, valueType := contentItemOf(r.top)
	sop, _ := r.facts.sopClass()
	if r.en.content == nil || valueType == "" && !r.top.Contains(tag.Tag(tagContentSequence)) && !strings.HasPrefix(sop, srClasses) {
		return nil
	}
	loc := profile.Location{Tag: tagContentSequence, VR: "SQ"}
	dummies := make([]bool, len(r.en.content.tables))
	for k, d := range r.en.content.decisions(loc, r.facts, Decide(r.en.dec, loc, r.facts)) {
		// Without the report cleaned or kept the text of its root goes too.
		dummies[k] = d.Action.Kind != ActKeep && d.Action.Kind != ActClean
	}
	return r.besides(r.top, "", dummies)
}

// tableOver reports whether the action a of a table on a value no Value Type
// declares, or on a cell, takes the place of the layer's decision d: wherever
// d is a default's or an Annex E rule's and takes out less. A rule of the
// version's own stands, but one that names the element only by its VR, its
// group or its value does not keep what the table removes, as it keeps no
// item the table removes (siteDecides); a refusal of the file stands always.
func tableOver(d Decision, a Action) bool {
	if profile.AtLeastAsStrict(d.lang, tableDecision(a, "").lang) {
		return false
	}
	_, _, annexE := profile.AnnexEName(d.Origin)
	return d.Rule < 0 || annexE || a.Kind == ActRemove && d.Tier < profile.TierTag
}

// misreadVR reports whether the rule of d chose the element at loc only for a
// VR the file wrote that is not the element's own: a rule over every LT, over a
// Text Value (UT) written as LT. It was not written for the element, no check
// of the version could say that it may decide it, and the codes its files
// claim would be false were it to keep what the table takes out.
func misreadVR(loc profile.Location, d Decision) bool {
	vr := profile.ContentElementVR(loc.Tag)
	return d.Rule >= 0 && (d.Tier == profile.TierVR || d.Tier == profile.TierValue) && vr != "" && !slices.Contains(d.VRs, vr)
}

// besideNeedles keeps as needles the values of item, at path, beside its
// declared one that a layer's table removes and that name or identify: the
// item goes, and they with it. dummies is as in decideItem.
func (r *run) besideNeedles(item *dataset.Dataset, path, valueType string, dummies []bool) {
	says := r.besides(item, valueType, dummies)
	for _, t := range slices.Sorted(maps.Keys(says)) {
		for _, d := range says[t] {
			if d.identifies {
				r.identifyingNeedle(item, tag.Tag(t), path+"/"+formatTag(t), d)
				break
			}
		}
	}
}
