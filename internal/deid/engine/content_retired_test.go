// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"bytes"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/dataset"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/deid/profile"
)

// historyText is the text of a Social History item of the tests.
const historyText = "lives alone at 4 Elm Street"

// historyReport is a report holding one TEXT item whose concept is given
// as the Code Value element tag, the value and the scheme.
func historyReport(t testing.TB, valueTag uint32, vr, value, scheme string) *dataset.Dataset {
	t.Helper()
	concept := build(t, el{valueTag, vr, value}, el{tagCodingScheme, "SH", scheme}, el{0x00080104, "LO", "Social history"})
	it := build(t, el{0x0040A010, "CS", "CONTAINS"}, el{0x0040A040, "CS", "TEXT"},
		el{tagConceptNameCode, "SQ", []*dataset.Dataset{concept}}, el{0x0040A160, "UT", historyText})
	return build(t, el{tSOPClass, "UI", srStorage}, el{tSOPInstance, "UI", "1.2.3.4"}, el{tPatientID, "LO", "PAT001"},
		el{0x0040A730, "SQ", []*dataset.Dataset{it}})
}

// TestARetiredCodeIsReadAsItsCurrentConcept guards PS3.15 E.3.4 Note 3:
// a content item named with a SNOMED-RT style code (SRT, SNM3 or 99SDM,
// PS3.16 Table O-1) or with the Long Code Value is removed as its
// Table E.3.4-1 row says, as the item of the SCT code is; a retired code
// of no equivalence stays unlisted, so its text is only cleaned.
func TestARetiredCodeIsReadAsItsCurrentConcept(t *testing.T) {
	basic, option := profile.AnnexE("basic"), profile.AnnexE("clean-structured-content")
	for _, c := range []struct {
		name     string
		valueTag uint32
		vr       string
		value    string
		scheme   string
		removed  bool
	}{
		{"current", 0x00080100, "SH", "160476009", "SCT", true},
		{"SRT", 0x00080100, "SH", "F-02455", "SRT", true},
		{"SNM3", 0x00080100, "SH", "F-02455", "SNM3", true},
		{"99SDM", 0x00080100, "SH", "F-02455", "99SDM", true},
		{"long code value", 0x00080119, "UC", "160476009", "SCT", true},
		{"SRT code of no equivalence", 0x00080100, "SH", "F-99999", "SRT", false},
		{"a SNOMED-RT code under another scheme", 0x00080100, "SH", "F-02455", "99LOCAL", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			ds := historyReport(t, c.valueTag, c.vr, c.value, c.scheme)
			apply(t, reportEngine(t, []string{basic, option}), ds)
			_, err := ds.GetSequenceDataset(tagOf(0x0040A730), 0)
			if removed := err != nil; removed != c.removed {
				t.Fatalf("item removed = %v, want %v", removed, c.removed)
			}
			if !c.removed {
				if got, _ := text(item(t, ds, 0x0040A730, 0), 0x0040A160); got != historyText {
					t.Errorf("the unlisted text is %q, want it kept by clean", got)
				}
			}
			if bytes.Contains(writeFile(t, ds), []byte(historyText)) == c.removed {
				t.Errorf("the text's presence in the file is wrong for removed = %v", c.removed)
			}
		})
	}
}

// plantedText is what the content item of the retired and versioned concepts
// below holds: a text no other element does, so its place in the written
// file is the item's.
const plantedText = "fell at Elm Street 4 in 1987"

// conceptItem is a content item whose concept has the Coding Scheme Version
// given, "" for none.
func conceptItem(t testing.TB, value, scheme, version, valueType string, v el) *dataset.Dataset {
	t.Helper()
	els := []el{{tagCodeValue, "SH", value}, {tagCodingScheme, "SH", scheme}, {0x00080104, "LO", "A concept"}}
	if version != "" {
		els = append(els, el{tagCodingSchemeVersion, "SH", version})
	}
	return build(t, el{0x0040A010, "CS", "CONTAINS"}, el{0x0040A040, "CS", valueType},
		el{tagConceptNameCode, "SQ", []*dataset.Dataset{build(t, els...)}}, v)
}

// TestARetiredDCMCodeIsReadAsTheOneThatReplacedIt guards the codes of PS3.16
// Table D-1 a concept of PS3.15 Table E.3.4-1 replaced (PS3.15 E.3.4 Note 3):
// under the Clean Structured Content Option a history, and a slide's
// identifier, leave the report (X); a reason, an indication, a fetus' number
// and a substance's administration become a dummy (D); an irradiation event's
// UID is remapped; and none of the texts is in the written file. A retired
// code nothing in the table replaced stays unlisted.
func TestARetiredDCMCodeIsReadAsTheOneThatReplacedIt(t *testing.T) {
	bases := []string{profile.AnnexE("basic"), profile.AnnexE("clean-structured-content")}
	for _, c := range []struct {
		code string
		want string // the item's text after, "-" for an item removed
	}{
		{"121060", "-"}, {"121043", "-"},
		{"111401", "DUMMY"}, {"121109", "DUMMY"}, {"121037", "DUMMY"}, {"113922", "DUMMY"},
		{"121042", plantedText},
	} {
		t.Run(c.code, func(t *testing.T) {
			ds := build(t, el{tSOPClass, "UI", srStorage}, el{tSOPInstance, "UI", "1.2.3.4"}, el{tPatientID, "LO", "PAT001"},
				el{0x0040A730, "SQ", []*dataset.Dataset{conceptItem(t, c.code, "DCM", "", "TEXT", el{0x0040A160, "UT", plantedText})}})
			apply(t, reportEngine(t, bases), ds)
			got := "-"
			if len(conceptsOf(t, ds)) > 0 {
				got, _ = text(item(t, ds, 0x0040A730, 0), 0x0040A160)
			}
			if got != c.want {
				t.Errorf("the item's text is %q, want %q", got, c.want)
			}
			if in := bytes.Contains(writeFile(t, ds), []byte(plantedText)); in != (c.want == plantedText) {
				t.Errorf("the planted text in the written file: %v", in)
			}
		})
	}
	t.Run("113853", func(t *testing.T) {
		ds := build(t, el{tSOPClass, "UI", srStorage}, el{tSOPInstance, "UI", "1.2.3.4"}, el{tPatientID, "LO", "PAT001"},
			el{0x0040A730, "SQ", []*dataset.Dataset{conceptItem(t, "113853", "DCM", "", "UIDREF", el{0x0040A124, "UI", "1.2.3.77"})}})
		rec := apply(t, reportEngine(t, bases), ds)
		if got, _ := text(item(t, ds, 0x0040A730, 0), 0x0040A124); got != RemapUID(testKeys.UID, "1.2.3.77") {
			t.Errorf("the irradiation event's UID is %q, want it remapped", got)
		}
		reason := ""
		for _, e := range rec.Entries {
			if e.Tag == 0x0040A124 {
				reason = e.Reason
			}
		}
		if !strings.Contains(reason, "113769") {
			t.Errorf("the record says %q, want the row of 113769", reason)
		}
	})
}

// TestTheIdentifierOfARetiredCodeIsSearchedFor guards the needle of a slide's
// identifier written with the retired code 121043: as a specimen container's
// (111700), it is cut out of a description the file keeps.
func TestTheIdentifierOfARetiredCodeIsSearchedFor(t *testing.T) {
	ds := build(t, el{tSOPClass, "UI", srStorage}, el{tSOPInstance, "UI", "1.2.3.4"}, el{tPatientID, "LO", "PAT001"},
		el{tStudyDesc, "LO", "slide S87-4411-B2 read"},
		el{0x0040A730, "SQ", []*dataset.Dataset{conceptItem(t, "121043", "DCM", "", "TEXT", el{0x0040A160, "UT", "S87-4411-B2"})}})
	apply(t, reportEngine(t, []string{profile.AnnexE("basic"), profile.AnnexE("clean-structured-content"), profile.AnnexE("clean-descriptors")}), ds)
	if got := mustText(t, ds, tStudyDesc); got == "" || strings.Contains(got, "4411") {
		t.Errorf("the description is %q, want the slide's identifier cut and the rest kept", got)
	}
}

// TestANCDRConceptIsKnownByItsVersion guards the concepts Table E.3.4-1
// writes "NCDR [2.0b]", the Coding Scheme Designator NCDR with the Coding
// Scheme Version 2.0b (PS3.16 8.2): the Procedure Number in this admission
// (53, X) leaves the report whether the file gives that version or none, and
// an item of another version, which the table does not list, is only cleaned.
func TestANCDRConceptIsKnownByItsVersion(t *testing.T) {
	for _, c := range []struct {
		scheme, version string
		removed         bool
	}{{"NCDR", "2.0b", true}, {"NCDR", "", true}, {"NCDR [2.0b]", "", true}, {"NCDR", "4.4", false}, {"99NCDR", "2.0b", false}} {
		t.Run(c.scheme+" "+c.version, func(t *testing.T) {
			ds := build(t, el{tSOPClass, "UI", srStorage}, el{tSOPInstance, "UI", "1.2.3.4"}, el{tPatientID, "LO", "PAT001"},
				el{0x0040A730, "SQ", []*dataset.Dataset{conceptItem(t, "53", c.scheme, c.version, "TEXT", el{0x0040A160, "UT", plantedText})}})
			apply(t, reportEngine(t, []string{profile.AnnexE("basic"), profile.AnnexE("clean-structured-content")}), ds)
			if removed := len(conceptsOf(t, ds)) == 0; removed != c.removed {
				t.Errorf("the item is removed %v, want %v", removed, c.removed)
			}
			if in := bytes.Contains(writeFile(t, ds), []byte(plantedText)); in == c.removed {
				t.Errorf("the planted text in the written file: %v", in)
			}
		})
	}
}

// TestAnOwnRuleThatKeepsATableItemRecordsNoCode guards the codes a file
// claims (PS3.15 E.1.1): a version whose own rule keeps or only cleans the
// text of an item Table E.3.4-1 removes, leaves the year of a date it removes,
// or cleans a report the basic profile alone gives a dummy, writes neither the basic profile's
// code nor the option's (113100, 113104), while a rule on the item of a
// concept the table does not list leaves both.
func TestAnOwnRuleThatKeepsATableItemRecordsNoCode(t *testing.T) {
	bases := []string{profile.AnnexE("basic"), profile.AnnexE("clean-structured-content")}
	for _, c := range []struct {
		name  string
		rule  *v1.ProfileRule
		codes int
	}{
		{"keep the comment", rule("r", itemSel("DCM", "121106", "TEXT"), aKeep), 0},
		{"clean the comment", rule("r", itemSel("DCM", "121106", "TEXT"), aClean), 0},
		{"keep every text", rule("r", kw("TextValue"), aKeep), 0},
		{"keep every text by its VR", rule("r", vrSel("UT"), aKeep), 0},
		{"clean every text by its VR", rule("r", vrSel("UT"), aClean), 0},
		{"keep the group", rule("r", &v1.ProfileSelector{Kind: &v1.ProfileSelector_Group{Group: "0040"}}, aKeep), 0},
		{"keep every value", rule("r", &v1.ProfileSelector{Kind: &v1.ProfileSelector_ValuePattern{ValuePattern: &v1.ValuePatternSelector{Pattern: ".*"}}}, aKeep), 0},
		{"keep every meaning", rule("r", kw("CodeMeaning"), aKeep), 0},
		{"generalize every date", rule("r", kw("Date"), aGeneralize), 0},
		{"clean the report as the option does", rule("r", kw("ContentSequence"), aClean), 2},
		{"remove every text", rule("r", kw("TextValue"), aRemove), 2},
		{"keep a local item", rule("r", itemSel("99LOCAL", "LOC02", "TEXT"), aKeep), 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			ds := structuredReport(t)
			apply(t, reportEngine(t, bases, c.rule), ds)
			if codes := readCodes(readFile(t, writeFile(t, ds))); len(codes) != c.codes {
				t.Errorf("the written file records the codes %v, want %d", codes, c.codes)
			}
		})
	}
	// Under the basic profile alone an unlisted text leaves the report; a
	// clean of the report brings it back.
	const typed = "a finding of the ward"
	for name, rules := range map[string][]*v1.ProfileRule{"basic": nil, "basic, the report cleaned": {rule("r", kw("ContentSequence"), aClean)}} {
		ds := oneItemReport(t, conceptItem(t, "LOC1", "99LOCAL", "", "TEXT", el{0x0040A160, "UT", typed}))
		apply(t, reportEngine(t, bases[:1], rules...), ds)
		file := writeFile(t, ds)
		stays, codes := bytes.Contains(file, []byte(typed)), readCodes(readFile(t, file))
		if stays != (rules != nil) || (len(codes) == 0) != stays {
			t.Errorf("%s: the text stays is %v, and the file records the codes %v", name, stays, codes)
		}
	}
}
