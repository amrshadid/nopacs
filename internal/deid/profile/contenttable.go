// SPDX-License-Identifier: Apache-2.0

package profile

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/amrshadid/go-dicom/anonymize"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// What PS3.15 Table E.3.4-1 says of a structured report's content items, as
// the engine applies it and as the warnings on a version (Warnings) judge a
// rule against it: which row a concept has, under its current code or a
// retired one, and which code of the row a version's bases take. The DICOM
// library holds the table.

// contentItemSequences are the sequences whose items are content items
// (PS3.15 E.3.4, PS3.3 C.17.3, C.4.10): Content Sequence, Acquisition
// Context Sequence and a specimen preparation step's Specimen Preparation
// Step Content Item Sequence. Waveform Annotation Sequence (0040,B020) is
// not among them: its items carry no Value Type (PS3.3 C.10.10.1.2).
var contentItemSequences = map[uint32]bool{
	0x0040A730: true, // Content Sequence
	0x00400555: true, // Acquisition Context Sequence
	0x00400612: true, // Specimen Preparation Step Content Item Sequence
}

// IsContentItemSequence reports whether the items of the sequence of tag t
// are content items PS3.15 Table E.3.4-1 decides.
func IsContentItemSequence(t uint32) bool { return contentItemSequences[t] }

// Retired concept names of a content item.
//
// PS3.15 E.3.4 (Note 3) says the codes of Table E.3.4-1 change as the
// standard and the external coding schemes are maintained, that an
// implementation may keep sending the retired ones, and that a
// de-identifier must still recognize them. The standard gives the
// equivalences in two places: PS3.16 Annex O, Table O-1 (SNOMED Concept ID
// to SNOMED ID Mapping), for the "SNOMED-RT style" Code Values under the
// Coding Scheme Designators SRT, SNM3 and 99SDM; and PS3.16 Annex D, Table
// D-1, whose note on a retired DCM code names the code that replaced it.
// Only the equivalences of concepts the table lists are kept here: any other
// retired code names a concept the table does not list under either code.

// retiredSchemes are the Coding Scheme Designators PS3.15 E.3.4 names for
// the SNOMED-RT style codes.
var retiredSchemes = map[string]bool{"SRT": true, "SNM3": true, "99SDM": true}

// retiredSNOMED maps the SNOMED ID (SRT) of Table O-1 to its SNOMED CT
// Concept ID, for each SCT concept of Table E.3.4-1.
var retiredSNOMED = map[string]string{
	"DD-60002": "116224001", // Complication of procedure
	"F-02455":  "160476009", // Social / personal history observable
	"F-00033":  "271921002", // Electrocardiogram finding
	"G-C0E3":   "363698007", // Finding site
	"R-42B89":  "371524004", // Clinical report
	"G-D320":   "397898000", // Stop time
	"DF-0070B": "398164008", // Anesthesia finish time
	"G-D321":   "398201009", // Start time
	"DF-0068E": "398325003", // Anesthesia start time
	"PA-30029": "440252007", // Administration of radiopharmaceutical
}

// retiredDCM maps each retired code of PS3.16 Table D-1 (2026e) that a
// concept of Table E.3.4-1 replaced to that concept.
var retiredDCM = map[string]Concept{
	"111401": {Scheme: "LN", Value: "18785-6"},    // Reason for Procedure: Indications for Procedure
	"113853": {Scheme: "DCM", Value: "113769"},    // Irradiation Event UID
	"113922": {Scheme: "SCT", Value: "440252007"}, // Radioactive Substance Administered: Administration of radiopharmaceutical
	"121037": {Scheme: "LN", Value: "11951-1"},    // Fetus number: Fetus ID
	"121043": {Scheme: "DCM", Value: "111700"},    // Slide Identifier: Specimen Container Identifier
	"121060": {Scheme: "LN", Value: "11329-0"},    // History
	"121109": {Scheme: "LN", Value: "18785-6"},    // Indications for Procedure
}

// The NCDR concepts of Table E.3.4-1 are written there "NCDR [2.0b]", which
// is PS3.16's notation for the Coding Scheme Designator NCDR with the Coding
// Scheme Version 2.0b; a file holds the two apart, in (0008,0102) and
// (0008,0103).
const (
	schemeNCDR      = "NCDR"
	versionNCDR     = "2.0b"
	tableSchemeNCDR = "NCDR [2.0b]"
)

// currentConcept is the concept Table E.3.4-1 knows c by: the concept that
// replaced a retired code, c itself otherwise.
func currentConcept(c Concept) Concept {
	switch {
	case retiredSchemes[c.Scheme]:
		if v, ok := retiredSNOMED[c.Value]; ok {
			return Concept{Scheme: "SCT", Value: v}
		}
	case c.Scheme == "DCM":
		if v, ok := retiredDCM[c.Value]; ok {
			return v
		}
	}
	return c
}

// LookupContentItem returns the row of PS3.15 Table E.3.4-1 for a content
// item of concept c, written with the Coding Scheme Version (0008,0103)
// version ("" for none), and value type vt; and the concept the table knows
// c by, which differs from c for a retired code. listed is false when the
// table has no row for it. byMap is set when the row is found only through
// the code that replaced a retired DCM code, or through the Coding Scheme
// Version of NCDR: the engine once took such an item for one the table does
// not list, so a stored version treats it as the stricter of the two, and
// never keeps more of it than it did. A concept of NCDR written with no version is
// taken for the version the table lists, since a code whose version is not
// known may be that one, and the table takes out more.
func LookupContentItem(c Concept, version, vt string) (row anonymize.ContentItemEntry, current Concept, byMap, listed bool) {
	current = currentConcept(c)
	scheme := current.Scheme
	if scheme == schemeNCDR && (version == "" || strings.EqualFold(version, versionNCDR)) {
		scheme, byMap = tableSchemeNCDR, true
	}
	if c.Scheme == "DCM" && current != c {
		byMap = true
	}
	row, listed = anonymize.LookupContentItem(current.Value, scheme, vt)
	return row, current, byMap && listed, listed
}

// ContentItemCode is the code of a row of Table E.3.4-1 for a version built
// on the basic profile and options, and the column it is of: an option's
// where the version is built on one that gives a code, the basic profile's
// otherwise, as PS3.15 E.3 says an option overrides the basic profile. Two
// options that give a code agree, or one keeps and one cleans and clean,
// which takes out more, stands; two that disagree otherwise leave the basic
// profile's code. A combined code of the basic profile is resolved toward
// keeping the item and replacing its value, X/D to D, as the DICOM library
// resolves the choices of Table E.1-1 (E.1.1: the next code where the first
// would leave a report its template does not allow).
func ContentItemCode(row anonymize.ContentItemEntry, options []anonymize.ProfileColumn) (string, anonymize.ProfileColumn) {
	code, col := "", anonymize.ColumnBasic
	agree := true
	for _, c := range options {
		cc := row.Code(c)
		switch {
		case cc == "":
		case code == "":
			code, col = cc, c
		case cc == code, code == "C" && cc == "K":
		case code == "K" && cc == "C":
			code, col = cc, c
		default:
			agree = false
		}
	}
	if code != "" && agree {
		return code, col
	}
	basic := row.Basic()
	return basic[strings.LastIndexByte(basic, '/')+1:], anonymize.ColumnBasic
}

// IsContentReference reports whether a value type's value is a reference to
// an instance, a Referenced SOP Sequence (PS3.3 C.18.3 to C.18.5).
func IsContentReference(vt string) bool {
	return vt == "IMAGE" || vt == "COMPOSITE" || vt == "WAVEFORM"
}

// LayerBases returns the bases of each layer of an expanded profile, lowest
// first: of a profile that stacks none, its bases; of a stacked one, whose
// bases are those of every layer together, the bases each layer's own rules
// came from. A base with no rules (Clean Pixel Data) is then in no layer;
// it says nothing of an element.
func LayerBases(e *v1.ExpandedProfile) [][]string {
	if len(e.GetLayers()) == 0 {
		return [][]string{e.GetBases()}
	}
	out := make([][]string, len(e.GetLayers()))
	rules := e.GetRules()
	for k, l := range e.GetLayers() {
		n := min(int(l.GetRules()), len(rules))
		for _, r := range rules[:n] {
			if o := r.GetOrigin(); o != "" && !slices.Contains(out[k], o) {
				out[k] = append(out[k], o)
			}
		}
		rules = rules[n:]
	}
	return out
}

// contentWarner judges the rules of one layer of a version against Table
// E.3.4-1 in the columns of the layer's bases.
type contentWarner struct {
	options []anonymize.ProfileColumn
	// dummied is set when the layer gives Content Sequence (0040,A730) a
	// dummy, so an item the table does not list is removed (PS3.15 E.3.4).
	dummied bool
	// tags are the layer's rules of a base that name an element by its tag,
	// which stand over a rule of the layer's own that names it only by its
	// group, its value or its VR.
	tags []rule
}

// contentWarners returns a contentWarner for each layer of p, the expanded
// profile e compiled; nil for a layer not built on the basic profile, which
// the table does not apply to.
func contentWarners(e *v1.ExpandedProfile, p *Program) []*contentWarner {
	bases := LayerBases(e)
	out := make([]*contentWarner, len(bases))
	layers := p.DecideLayers(Location{Tag: 0x0040A730, VR: "SQ"}, noFacts{})
	for k, b := range bases {
		if basic, options := ContentColumns(b); basic {
			from, to := 0, len(p.rules)
			if len(p.layers) > 0 {
				from, to = p.layers[k].from, p.layers[k].to
			}
			w := &contentWarner{options: options, dummied: actionKind(layers[k].Action) == "dummy"}
			for _, r := range p.rules[from:to] {
				if r.origin != "" && r.sel.tier == TierTag {
					w.tags = append(w.tags, r)
				}
			}
			out[k] = w
		}
	}
	return out
}

// weakened returns the content items whose value the rule r leaves more of
// than the table does, each with what the table does to it: for a rule that
// names the item's value (a content item selector, a tag or a path) and
// keeps, cleans or redacts it, and for one that names it only by its group,
// its value or its VR and does so. A rule of the second kind does not keep an
// item the table removes (the engine's siteDecides), so only the items whose
// value the table replaces or cleans count for it. A rule that leaves more of
// a Code Meaning counts too where the basic profile gives the meaning of a
// container's concept a dummy; so does one that cleans a sequence of content
// items the layer's bases remove or give a dummy, since it leaves items they
// take out. A rule that generalizes a date counts for one the table removes or
// replaces: the year it leaves is the true one. One that writes another value
// (a constant, a hash, a shifted date) leaves nothing of the value as it came.
func (w *contentWarner) weakened(r rule) []string {
	kind := actionKind(r.action)
	if w == nil || kind != "keep" && kind != "clean" && kind != "redact" && kind != "generalize" {
		return nil
	}
	out := w.cleanedSequences(r)
	add := func(row anonymize.ContentItemEntry, vt string) {
		if does := w.takesMore(row, vt, kind); does != "" {
			out = append(out, "the content item "+row.CodingScheme+" "+row.CodeValue+" "+vt+" (PS3.15 Table E.3.4-1, "+does+")")
		}
	}
	const unlisted = "the content items PS3.15 Table E.3.4-1 does not list (Content Sequence a dummy, remove)"
	switch {
	case r.sel.concept != nil:
		types := []string{r.sel.valueType}
		if r.sel.valueType == "" {
			types = ValueTypes()
		}
		found := false
		for _, vt := range types {
			if row, _, _, ok := LookupContentItem(*r.sel.concept, "", vt); ok {
				found = true
				add(row, vt)
			}
		}
		if !found && w.dummied && (kind != "generalize" || r.sel.valueType == "" || isDateType(r.sel.valueType)) {
			out = append(out, unlisted)
		}
	case (r.sel.tier == TierTag || r.sel.tier == TierPlace) && inContentItem(r.sel):
		any := false
		for _, vt := range ValueTypes() {
			any = any || IsContentValue(vt, r.sel.tag) && (kind != "generalize" || isDateType(vt))
		}
		if !any {
			break
		}
		for row := range anonymize.ContentItemEntries() {
			if IsContentValue(row.ValueType, r.sel.tag) {
				add(row, row.ValueType)
			}
		}
		if w.dummied {
			out = append(out, unlisted)
		}
	case r.sel.tier == TierGroup || r.sel.tier == TierValue || r.sel.tier == TierVR:
		for row := range anonymize.ContentItemEntries() {
			if code, _ := ContentItemCode(row, w.options); code == "X" {
				continue
			}
			if slices.ContainsFunc(contentValues[row.ValueType], func(v contentValue) bool { return w.decides(r, v.tag, v.vr) }) {
				add(row, row.ValueType)
			}
		}
	}
	out = append(out, w.leftInContent(r, kind)...)
	if w.keepsMeaning(r) {
		out = append(out, "the meaning of the concept of a container PS3.15 Table E.3.4-1 does not list (dummy)")
	}
	return out
}

// leftInContent returns what a rule of kind kind leaves more of than the layer
// does, of the values no row of a table lists: the text, the UID or the bytes of
// a table's cell (PS3.3 C.18.10), and a Text Value that is in no content item
// (the report's root, a table, a code's item), which a path names. A rule that
// names every Text Value is judged by the rows of its items already.
func (w *contentWarner) leftInContent(r rule, kind string) []string {
	if r.sel.concept != nil || kind == "generalize" {
		return nil
	}
	var out []string
	cleans := slices.Contains(w.options, anonymize.ColumnCleanStructuredContent)
	leaves := kind != "clean" || !cleans
	does := func(without string) string {
		if cleans {
			return "clean"
		}
		return without
	}
	inCell := !r.sel.path || slices.ContainsFunc(r.sel.steps, func(s step) bool {
		return s.anyDepth || s.tag == TagTabulatedValues || contentItemSequences[s.tag]
	})
	if inCell && leaves && w.decides(r, SelectorUCValue, "UC") {
		out = append(out, "the text of a cell of a structured report's table (0072006F, "+does("empty")+")")
	}
	if inCell && !slices.Contains(w.options, anonymize.ColumnRetainUIDs) && w.decides(r, SelectorUIValue, "UI") {
		out = append(out, "the UID of a cell of a structured report's table (0072007F, uid)")
	}
	for _, t := range slices.Sorted(maps.Keys(selectorBytes)) {
		// A clean of bytes removes them, or refuses the file.
		if inCell && kind == "keep" && w.decides(r, t, selectorBytes[t]) {
			out = append(out, fmt.Sprintf("the bytes of a cell of a structured report's table (%08X, empty)", t))
		}
	}
	if r.sel.path && !inContentItem(r.sel) && leaves && w.decides(r, TagTextValue, "UT") {
		out = append(out, "a text that is in no content item (0040A160, "+does("remove")+")")
	}
	return out
}

// isDateType reports whether a content item of value type vt holds a date.
func isDateType(vt string) bool { return vt == "DATE" || vt == "DATETIME" }

// cleanedSequences returns the sequences of content items r cleans, so walks,
// that the layer's bases remove or give a dummy. A keep of one is a keep of an
// element a base changes, as of any other (Warnings). Where the bases clean
// or keep it, as the Clean Structured Content Option does Content Sequence, a
// clean leaves no more than they do.
func (w *contentWarner) cleanedSequences(r rule) []string {
	if r.sel.concept != nil || actionKind(r.action) != "clean" {
		return nil
	}
	var out []string
	for _, t := range slices.Sorted(maps.Keys(contentItemSequences)) {
		var base *rule
		for i := range w.tags {
			// Of the rules of one tier the last decides (Program.Decide).
			if w.tags[i].sel.tag == t {
				base = &w.tags[i]
			}
		}
		if base == nil || !w.decides(r, t, "SQ") {
			continue
		}
		switch kind := actionKind(base.action); kind {
		case "keep", "clean", "quarantine":
		default:
			out = append(out, fmt.Sprintf("%s (%s, %s)", describe(*base), base.origin, kind))
		}
	}
	return out
}

// tagCodeMeaning is Code Meaning (0008,0104), and tagConceptNameCode the
// Concept Name Code Sequence (0040,A043) that holds a content item's.
const (
	tagCodeMeaning     = 0x00080104
	tagConceptNameCode = 0x0040A043
)

// keepsMeaning reports whether r may decide the Code Meaning of a content
// item's concept name.
func (w *contentWarner) keepsMeaning(r rule) bool {
	if r.sel.concept != nil || actionKind(r.action) == "generalize" {
		return false
	}
	if r.sel.path {
		if len(r.sel.steps) == 0 {
			return false
		}
		if last := r.sel.steps[len(r.sel.steps)-1]; !last.anyDepth && last.tag != tagConceptNameCode {
			return false
		}
	}
	return w.decides(r, tagCodeMeaning, "LO")
}

// decides reports whether r, which names no content item, may be the rule
// that decides the element t of VR vr: it selects it, and no rule of a base
// that names the element by its tag stands over it.
func (w *contentWarner) decides(r rule, t uint32, vr string) bool {
	return overlapStandard(t, []string{vr}, r.sel) &&
		(r.sel.tier >= TierTag || !slices.ContainsFunc(w.tags, func(b rule) bool { return b.sel.tag == t }))
}

// inContentItem reports whether a tag or path selector may select an element
// directly in a content item: a tag at any depth; a path whose last sequence
// is one of content items, or any.
func inContentItem(s selector) bool {
	if !s.path {
		return true
	}
	if len(s.steps) == 0 {
		return false
	}
	last := s.steps[len(s.steps)-1]
	return last.anyDepth || contentItemSequences[last.tag]
}

// takesMore returns what the table does to an item of row and value type vt
// ("remove", "dummy", "clean"), when a rule of the kind given that names its
// value leaves more of it; empty when it does not.
func (w *contentWarner) takesMore(row anonymize.ContentItemEntry, vt, kind string) string {
	code, col := ContentItemCode(row, w.options)
	if kind == "generalize" && !isDateType(vt) {
		return ""
	}
	switch code {
	case "X":
		return "remove"
	case "D":
		// A reference kept is walked, its UIDs remapped as they are under
		// the table.
		if !IsContentReference(vt) {
			return "dummy"
		}
	case "C":
		// Under Modified Dates a time is kept (PS3.15 E.3.6).
		if kind != "clean" && kind != "generalize" && (vt != "TIME" || col != anonymize.ColumnRetainLongitudinalModifiedDates) {
			return "clean"
		}
	}
	return ""
}
