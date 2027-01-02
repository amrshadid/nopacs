// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"strings"

	"github.com/amrshadid/go-dicom/anonymize"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/deid/profile"
)

// The content items of a structured report, by PS3.15 Table E.3.4-1.
//
// A content item (PS3.3 C.17.3) is not known by the tags of its
// elements, which every item shares, but by its concept name and value
// type: an item named Person Observer Name holds a name, one named
// Finding a finding. Table E.3.4-1 lists the concepts whose items can
// identify a patient, an observer or a time, with a code in the basic
// profile's column and in the columns of the options that apply to
// content items. The DICOM library holds the table
// (anonymize.LookupContentItem); nopacs keeps no copy of it.
//
// Over a version built on the basic profile (profile.ContentColumns), each
// item of a content item sequence whose concept the table lists is treated
// by its row, the options among the version's bases taking precedence over
// the basic profile as they do for an attribute (PS3.15 E.3): X removes the
// item, with what it holds; D replaces its value by a dummy of its value
// type; K keeps the value; C cleans it. The rest of the item (its
// Observation DateTime, its references, the sequences in it) is walked by
// the profile's rules as any data set is, so a nested Content Sequence is
// decided item by item too. A rule of the version's own, or of a base
// outside Annex E, that decides the item's value element stands: it is what
// the site wrote; and a version that removes every element no rule names
// keeps removing a value the table would keep or clean (tableDecides). Only
// a rule that names the item (a content item selector, or a tag or a place
// of its value element) keeps an item the table removes: a rule over a
// whole VR or group was not written for it (siteDecides). In a profile that
// stacks layers each layer's table and rules decide the item apart, as the
// layer alone would, and the strictest decision stands (content_layers.go).
// The value of an item the table removes is searched for in what the file
// keeps, as a replaced one is (removeItem).
//
// An item of a concept the table does not list, such as one of a private
// template, is treated by its value type, as the DICOM library treats it
// (unlisted): a text is cleaned and a name replaced by a dummy; a date or
// a time follows the date option among the version's bases, as the dates
// of Table E.1-1 do; a UID reference is remapped, and kept under Retain
// UIDs. A coded, numeric, coordinate, reference or container value keeps
// the profile's rules: it says what was observed, not of whom.
//
// Under the basic profile without the option, Table E.1-1 gives Content
// Sequence (0040,A730) a dummy (D). A dummy of a sequence is read here as
// the report with each item a dummy of itself: its items go through the
// table's basic column, so a name becomes a dummy name and a removed item
// goes, and an item of a concept the table does not list is removed,
// since E.3.4 lets a report's content stay only under the option (its
// Note 2: a de-identifier without it creates a significant risk). A
// CONTAINER the table does not list is kept as the frame of what it
// holds: it has no value of its own, and its children are decided the
// same way; the meaning of its concept name, a free text a template's
// author wrote ("Report on" and a name), is given a dummy. A report all of
// whose items go keeps a Content Sequence of no items, as before.
//
// A value an item holds beside the one its Value Type declares and the cells
// of its tables are decided in content_beside.go, and an item that names
// another by its position in content_reference.go.

// tagContentSequence is Content Sequence (0040,A730).
const tagContentSequence = 0x0040A730

// contentTableLabel names the table, in place of a rule's name, in a
// failure of a content item's value the table decided.
const contentTableLabel = "PS3.15 Table E.3.4-1"

// contentTable is what an Engine reads of Table E.3.4-1: the columns of
// the options its version is built on.
type contentTable struct {
	options []anonymize.ProfileColumn
}

// newContentTable returns the table of a version built on bases, nil when
// the basic profile is not among them: the table's codes are the basic
// profile's and its options', and say nothing of a version of rules alone.
func newContentTable(bases []string) *contentTable {
	basic, options := profile.ContentColumns(bases)
	if !basic {
		return nil
	}
	return &contentTable{options: options}
}

// itemDecision is what the table decides for one content item.
type itemDecision struct {
	// remove is set when the item is removed from its sequence.
	remove bool
	// value, when set, is the action on the item's value element; nil
	// leaves the element to the profile's rules.
	value *Action
	// reason says which row and column decided, for the record.
	reason string
	// identifies is set for an item the table removes (X) whose value
	// names a person, an organization, a device or a place, or identifies
	// (identifyingItem): its value is searched for in what the file keeps,
	// as the top-level attribute twin of the same meaning is (0 for a name
	// or a UID, whose VR gives the kind, or for an identifier of its own).
	identifies bool
	twin       uint32
	// keeps is set when the table's own row keeps the value (K) under an
	// option that retains an identity, and says which: the check after may
	// then pass over the value there (content_kept.go). It is not set for an
	// item the table does not list, whatever keeps that.
	keeps RetainedIdentity
	// meaning is set for a container kept as the frame of a report the
	// basic profile gives a dummy: the Code Meaning of its concept name is
	// given a dummy.
	meaning bool
}

// decide decides a content item of concept (nil for none), written with the
// Coding Scheme Version version, and value type vt. dummy is set inside a
// Content Sequence the basic profile gives a dummy, where an item the table
// does not list is removed but a CONTAINER. ok is false when the table says
// nothing of the item, which then keeps the profile's rules.
//
// An item the table lists only under the code that replaced its own, or by
// its scheme's version (profile.LookupContentItem's byMap), takes the
// stricter of its row and of what an unlisted item is given: a version
// stored before those codes were known took it for unlisted, and must not
// come to keep more of it.
func (ct *contentTable) decide(concept *profile.Concept, version, vt string, dummy bool) (itemDecision, bool) {
	var row anonymize.ContentItemEntry
	var current profile.Concept
	byMap, listed := false, false
	if concept != nil {
		row, current, byMap, listed = profile.LookupContentItem(*concept, version, vt)
	}
	if !listed {
		return ct.notListed(vt, dummy)
	}
	d := ct.byRow(row, current, vt)
	if !byMap {
		return d, true
	}
	u, ok := ct.notListed(vt, dummy)
	switch {
	case d.remove:
		// A date an unlisted item's dummy replaced was searched for after.
		d.identifies = d.identifies || u.value != nil && u.value.Kind == ActDummy
		return d, true
	case u.remove:
		return u, true
	case !ok && d.value != nil && d.value.Kind == ActKeep:
		return u, false
	case ok && d.value != nil && u.value != nil && !profile.AtLeastAsStrict(tableDecision(*d.value, "").lang, tableDecision(*u.value, "").lang):
		return u, true
	}
	return d, true
}

// notListed is decide for an item of a concept the table does not list.
func (ct *contentTable) notListed(vt string, dummy bool) (itemDecision, bool) {
	switch {
	case !dummy:
		return ct.unlisted(vt)
	case vt == "CONTAINER":
		return itemDecision{meaning: true, reason: "a container of a report the basic profile gives a dummy, kept as the frame of the items it holds, the meaning of its concept a dummy (PS3.15 E.3.4)"}, true
	}
	return itemDecision{remove: true, reason: "an item of a concept PS3.15 Table E.3.4-1 does not list, in a report the basic profile gives a dummy (Content Sequence, Table E.1-1, D): its content stays only under the Clean Structured Content Option (PS3.15 E.3.4)"}, true
}

// byRow is what the table's row for an item of concept, under its current
// code, and value type vt does to it.
func (ct *contentTable) byRow(row anonymize.ContentItemEntry, current profile.Concept, vt string) itemDecision {
	code, col := profile.ContentItemCode(row, ct.options)
	why := "PS3.15 Table E.3.4-1, " + col.String() + ": " + row.Meaning + " (" + row.CodeValue + ", " + row.CodingScheme + ", " + vt + "), " + code
	switch code {
	case "X":
		twin, identifies := identifyingItem(current, vt)
		return itemDecision{remove: true, identifies: identifies, twin: twin, reason: why}
	case "K":
		if profile.IsContentReference(vt) {
			return itemDecision{reason: why}
		}
		return itemDecision{value: &Action{Kind: ActKeep}, keeps: ct.keptIdentity(row), reason: why}
	case "C":
		return itemDecision{value: cleanOf(vt, col), reason: why}
	}
	// D. A reference's value is a Referenced SOP Sequence, whose UIDs the
	// profile's rules remap as they remap the instance's own (Table E.1-1,
	// U): the remapped reference is its dummy. A UID is remapped too, as
	// UID (0040,A124) is (Table E.1-1, U): a dummy UID would be the same
	// for every item, and a remapped one says nothing of the original.
	switch {
	case profile.IsContentReference(vt):
		return itemDecision{reason: why}
	case vt == "UIDREF":
		return itemDecision{value: &Action{Kind: ActUID}, reason: why}
	}
	return itemDecision{value: &Action{Kind: ActDummy}, reason: why}
}

// unlisted decides an item of value type vt whose concept Table E.3.4-1
// does not list, outside a report the basic profile gives a dummy: by what
// its value can hold (the DICOM library's unlistedContentItem). ok is false
// for a value type whose value says what was observed, not of whom (a
// code, a number, coordinates, a reference, a container), which keeps the
// profile's rules.
func (ct *contentTable) unlisted(vt string) (itemDecision, bool) {
	const why = "an item of a concept PS3.15 Table E.3.4-1 does not list, treated by its value type (PS3.15 E.3.4): "
	switch vt {
	case "TEXT":
		return itemDecision{value: &Action{Kind: ActClean}, reason: why + "a text, cleaned"}, true
	case "PNAME":
		return itemDecision{value: &Action{Kind: ActDummy}, reason: why + "a name, a dummy"}, true
	case "DATE", "TIME", "DATETIME":
		switch {
		case ct.has(anonymize.ColumnRetainLongitudinalFullDates):
			return itemDecision{value: &Action{Kind: ActKeep}, reason: why + "a date or time, kept under Retain Longitudinal Temporal Information with Full Dates"}, true
		case ct.has(anonymize.ColumnRetainLongitudinalModifiedDates):
			return itemDecision{value: cleanOf(vt, anonymize.ColumnRetainLongitudinalModifiedDates), reason: why + "a date or time, as Retain Longitudinal Temporal Information with Modified Dates treats one"}, true
		}
		return itemDecision{value: &Action{Kind: ActDummy}, reason: why + "a date or time, a dummy"}, true
	case "UIDREF":
		if ct.has(anonymize.ColumnRetainUIDs) {
			return itemDecision{value: &Action{Kind: ActKeep}, reason: why + "a UID, kept under Retain UIDs"}, true
		}
		return itemDecision{value: &Action{Kind: ActUID}, reason: why + "a UID, remapped"}, true
	case "CONTAINER":
		return itemDecision{meaning: true, reason: why + "a container, the meaning of its concept a dummy"}, true
	}
	return itemDecision{}, false
}

// identifierTwin stands, in identifyingTwins, for an identifier with no
// top-level attribute of the same meaning: its value is an identifier
// needle.
const identifierTwin = 0xFFFFFFFF

// nameTwin stands, in identifyingTwins, for a text that names a person (or
// an organization): its value is a name needle, as a Person Name's is.
const nameTwin = 0xFFFFFFFE

// identifyingTwins are the rows of PS3.15 Table E.3.4-1 of value type TEXT
// whose value names a person, an organization, a device or a place, or
// identifies, each with the top-level attribute of the same meaning
// (identifierTags), whose needle it is; an issuer is an organization, as
// Institution Name is. A text of any other row (a comment, a finding, a
// conclusion, a Device Description) is removed with no needle: ordinary
// words ("Normal", "CT scanner") would be found in the meanings of the
// codes a report keeps, and hold it.
var identifyingTwins = map[profile.Concept]uint32{
	{Scheme: "DCM", Value: "121009"}: 0x00080080,     // Person Observer's Organization Name: Institution Name
	{Scheme: "DCM", Value: "113873"}: 0x00080080,     // Organization Name: Institution Name
	{Scheme: "DCM", Value: "122128"}: 0x00080080,     // Patient Transferred From
	{Scheme: "DCM", Value: "113872"}: 0x00080080,     // Person ID Issuer
	{Scheme: "DCM", Value: "110190"}: 0x00080080,     // Issuer of Identifier
	{Scheme: "DCM", Value: "111724"}: 0x00080080,     // Issuer of Specimen Identifier
	{Scheme: "DCM", Value: "111706"}: 0x00080080,     // Issuer of Parent Specimen Identifier
	{Scheme: "DCM", Value: "121435"}: nameTwin,       // Service Performer: a person or an organization
	{Scheme: "DCM", Value: "121013"}: 0x00081010,     // Device Observer Name: Station Name
	{Scheme: "DCM", Value: "113877"}: 0x00081010,     // Device Name: Station Name
	{Scheme: "DCM", Value: "121016"}: 0x00181000,     // Device Observer Serial Number: Device Serial Number
	{Scheme: "DCM", Value: "121196"}: 0x00181000,     // Device Subject Serial Number
	{Scheme: "DCM", Value: "113880"}: 0x00181000,     // Device Serial Number
	{Scheme: "DCM", Value: "121122"}: 0x00181000,     // Equipment Identification
	{Scheme: "LN", Value: "74711-3"}: 0x00181009,     // Unique Device Identifier
	{Scheme: "DCM", Value: "121017"}: 0x00400243,     // Device Observer Physical Location During Observation: Performed Location
	{Scheme: "DCM", Value: "121197"}: 0x00400243,     // Device Subject Physical Location during observation
	{Scheme: "DCM", Value: "121434"}: 0x00400243,     // Service Delivery Location
	{Scheme: "DCM", Value: "121121"}: 0x00400243,     // Room Identification
	{Scheme: "DCM", Value: "110119"}: 0x00080055,     // Station AE Title
	{Scheme: "DCM", Value: "121022"}: 0x00080050,     // Accession Number
	{Scheme: "DCM", Value: "121020"}: 0x00402016,     // Placer Number: Placer Order Number
	{Scheme: "DCM", Value: "121021"}: 0x00402017,     // Filler Number: Filler Order Number
	{Scheme: "DCM", Value: "113871"}: identifierTwin, // Person ID
	{Scheme: "DCM", Value: "121030"}: identifierTwin, // Subject ID
	{Scheme: "DCM", Value: "125010"}: identifierTwin, // Identifier
	{Scheme: "DCM", Value: "128775"}: identifierTwin, // Identifier within Person Observer's Role
	{Scheme: "DCM", Value: "128774"}: identifierTwin, // Person Observer's Login Name
	{Scheme: "DCM", Value: "121041"}: identifierTwin, // Specimen Identifier
	{Scheme: "DCM", Value: "126070"}: identifierTwin, // Subject Time Point Identifier
	{Scheme: "DCM", Value: "126071"}: identifierTwin, // Protocol Time Point Identifier
	{Scheme: "DCM", Value: "113516"}: identifierTwin, // Prescription Identifier
	{Scheme: "DCM", Value: "111700"}: identifierTwin, // Specimen Container Identifier
	{Scheme: "DCM", Value: "113511"}: identifierTwin, // Radiopharmaceutical Dispense Unit Identifier
	{Scheme: "DCM", Value: "113512"}: identifierTwin, // Radiopharmaceutical Lot Identifier
	{Scheme: "DCM", Value: "113513"}: identifierTwin, // Reagent Vial Identifier
	{Scheme: "DCM", Value: "113514"}: identifierTwin, // Radionuclide Identifier
}

// identifyingItem reports whether an item of concept, under its current
// code, and value type vt the table removes holds a value searched for
// after, and the attribute whose needle it is: every name (PNAME) and UID
// (UIDREF), whose VR gives the kind, and the texts of identifyingTwins.
func identifyingItem(concept profile.Concept, vt string) (uint32, bool) {
	switch {
	case vt == "PNAME", vt == "UIDREF":
		return 0, true
	case vt != "TEXT":
		return 0, false
	}
	twin, ok := identifyingTwins[concept]
	return twin, ok
}

// has reports whether the version is built on the option of column c.
func (ct *contentTable) has(c anonymize.ProfileColumn) bool {
	for _, o := range ct.options {
		if o == c {
			return true
		}
	}
	return false
}

// cleanOf is the action of C on an item's value: a date shifted and a time
// kept under the Retain Longitudinal Temporal Information with Modified
// Dates option (PS3.15 E.3.6), as its column of Table E.1-1 is read
// (annexEAction), text cleaned, and any other value a dummy, which holds
// nothing of the original.
func cleanOf(vt string, col anonymize.ProfileColumn) *Action {
	switch {
	case col == anonymize.ColumnRetainLongitudinalModifiedDates && (vt == "DATE" || vt == "DATETIME"):
		return &Action{Kind: ActShift}
	case col == anonymize.ColumnRetainLongitudinalModifiedDates && vt == "TIME":
		return &Action{Kind: ActKeep}
	case vt == "TEXT":
		return &Action{Kind: ActClean}
	case vt == "UIDREF":
		return &Action{Kind: ActUID}
	}
	return &Action{Kind: ActDummy}
}

// tableDecides reports whether the table's action a on a content item's
// value element takes the place of dec: a rule of an Annex E base, or a
// default. A rule of the version's own, or of a base of another family, is
// what a site wrote, and stands. So does the default of a version that
// removes every element no rule names, against an action that keeps a
// value or only cleans or shifts it: such a version asks for less to stay
// than the table lets stay, and a text kept and cleaned holds what clean
// does not know to look for (an address, a telephone number).
func tableDecides(dec Decision, a Action) bool {
	if dec.Rule < 0 {
		return dec.Action.Kind != ActRemove || a.Kind != ActKeep && a.Kind != ActClean && a.Kind != ActShift
	}
	_, _, annexE := profile.AnnexEName(dec.Origin)
	return annexE
}

// siteDecides returns the action by which a rule of the layer's own, or of
// a base outside Annex E, that names the value element of the content item
// item (in the sequences seqs, its scope sc) decides it other than by
// removing or emptying it, 0 for none: the layer's table then leaves the
// item to the rules (tableDecides), so a value the site keeps, replaces or
// refuses the file for is treated as it says. A rule names the element by
// its place (a content item selector, a path) or its tag; one over a VR, a
// group or a value pattern was written for every element it covers, not for
// this item, and leaves the item to the table: a clean of every UT would
// otherwise keep an organization's name the table removes. One the site
// removes goes with the item, which takes out more. A quarantine is the one
// returned where the item has several value elements, and any says so.
func (r *run) siteDecides(item *dataset.Dataset, seqs []uint32, sc scope, layer int) ActionKind {
	var by ActionKind
	for _, t := range item.Tags() {
		if !profile.IsContentValue(sc.valueType, uint32(t)) {
			continue
		}
		elem, ok := item.Get(t)
		if !ok {
			continue
		}
		loc := profile.Location{Sequences: seqs, Tag: uint32(t), VR: effectiveVR(t, elem), ContentItem: sc.concept, ValueType: sc.valueType}
		dec := r.en.content.decisions(loc, r.facts, Decide(r.en.dec, loc, r.facts))[layer]
		if r.en.content.saysNothing(layer, dec) {
			continue
		}
		if dec.Tier >= profile.TierTag && !tableDecides(dec, Action{Kind: ActRemove}) && dec.Action.Kind != ActRemove && dec.Action.Kind != ActEmpty &&
			(by == 0 || dec.Action.Kind == ActQuarantine) {
			by = dec.Action.Kind
		}
	}
	return by
}

// removeItem records a content item the table removes from its sequence, at
// path (the sequence's path and the item's index), and keeps as needles the
// values in it the profile's rules or the floor would remove or change
// where they stand (subtreeItemNeedles), as of a sequence a rule removes:
// a name or a date in it is then searched for in what the file keeps. The
// value of an item that names or identifies (d.identifies) is one too, of
// the kind of its twin attribute where it stands, as a value the table
// replaces is: the rules may keep a text where it stands that the table
// takes out. So is that of each item nested in it, which goes with it though
// the table would have removed it where it stands (nestedNeedles). Such a
// needle is dropped when the file keeps the same value whole at its top level
// (keptItemNeedles); one that names a device or an institution is passed over
// where the table keeps it in another item (content_kept.go).
func (r *run) removeItem(item *dataset.Dataset, seqs []uint32, path string, d itemDecision, valueType string, dummies []bool) error {
	last := seqs[len(seqs)-1]
	r.record.Entries = append(r.record.Entries, Entry{Path: path, Tag: last, VR: "SQ", Action: "remove", Rule: -1,
		Reason: d.reason, Changed: true})
	r.identifyingNeedles(item, path, d, valueType)
	r.besideNeedles(item, path, valueType, dummies)
	sc := scope{valueType: valueType}
	sc.concept, _ = contentItemOf(item)
	r.nestedNeedles(item, seqs, sc, path, len(seqs))
	return r.subtreeItemNeedles(item, seqs, path+"/", len(seqs), subtreeByPlace)
}

// identifyingNeedles keeps as needles the values of an item, of the value
// type given and at path, that names or identifies (d.identifies).
func (r *run) identifyingNeedles(item *dataset.Dataset, path string, d itemDecision, valueType string) {
	if !d.identifies {
		return
	}
	for _, t := range item.Tags() {
		if profile.IsContentValue(valueType, uint32(t)) {
			r.identifyingNeedle(item, t, path+"/"+formatTag(uint32(t)), d)
		}
	}
}

// identifyingNeedle is identifyingNeedles for the element t of item, at path.
func (r *run) identifyingNeedle(item *dataset.Dataset, t tag.Tag, path string, d itemDecision) {
	elem, ok := item.Get(t)
	if !ok {
		return
	}
	raw, ok := elementText(item, t)
	if !ok {
		return
	}
	src := r.sourceOf(item)
	vr := effectiveVR(t, elem)
	nvr := needleVR(t, vr, raw, src)
	kind := needleKindOf(uint32(t), nvr, basisPlace)
	switch {
	case nvr == "PN" || nvr == "UI" || d.twin == 0:
	case d.twin == identifierTwin:
		kind = NeedleText
	case d.twin == nameTwin:
		kind = NeedleName
	default:
		kind = needleKindOf(d.twin, nvr, basisPlace)
	}
	from := len(r.record.Needles)
	r.needle(kind, nvr, vr, naming.TrimValue(vr, raw), path, src)
	for i := from; i < len(r.record.Needles); i++ {
		r.itemNeedles = append(r.itemNeedles, i)
	}
}

// keptItemNeedles drops the needles of removed content items (removeItem)
// whose value the file keeps whole in a top-level element the version
// keeps as received: the version writes that value into the file itself,
// so it is no trace of what the report held, and searched for it would
// hold every such file for a value the version chose to keep (a
// Manufacturer that is also the observer's organization). Their copies in
// other text stay where clean would have cut them.
func (r *run) keptItemNeedles() {
	if len(r.itemNeedles) == 0 {
		return
	}
	kept := map[string]bool{}
	for _, e := range r.record.Entries {
		if e.Action != "keep" || e.Changed || strings.Contains(e.Path, "/") {
			continue
		}
		if v, ok := topText(r.top, e.Tag); ok && v != "" {
			kept[profile.NFC(v)] = true
		}
	}
	drop := map[int]bool{}
	for _, i := range r.itemNeedles {
		if kept[r.record.Needles[i].Value] {
			drop[i] = true
		}
	}
	if len(drop) == 0 {
		return
	}
	out := r.record.Needles[:0]
	for i, n := range r.record.Needles {
		if !drop[i] {
			out = append(out, n)
		}
	}
	r.record.Needles = out
	r.itemNeedles = nil
}
