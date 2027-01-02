// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"bytes"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
)

// TestEveryValueOfTheRootIsDecided guards the value elements of a report's
// root, a content item no table removes (PS3.3 C.17.3): a Text Value
// (0040,A160) is cleaned under the Clean Structured Content Option and goes
// under the basic profile alone, also where the root's Value Type is TEXT, so
// declares it; where the data set has no Content Sequence; where it has no
// Value Type either, its SOP class a report's; and in an image, as the element
// belongs to content items alone. A name and a date there have their rows of
// PS3.15 Table E.1-1.
func TestEveryValueOfTheRootIsDecided(t *testing.T) {
	alone, option := contentBases()
	const image = "1.2.840.10008.5.1.4.1.1.2"
	for name, c := range map[string]struct {
		sop, valueType string
		content        bool
	}{
		"declared a text":        {srStorage, "TEXT", true},
		"declared, no content":   {srStorage, "TEXT", false},
		"no type and no content": {srStorage, "", false},
		"an image":               {image, "", false},
		"an image, declared":     {image, "TEXT", false},
	} {
		t.Run(name, func(t *testing.T) {
			report := func() *dataset.Dataset {
				els := []el{{tSOPClass, "UI", c.sop}, {tSOPInstance, "UI", "1.2.3.4"}, {tPatientID, "LO", "PAT001"}, {tPatientName, "PN", srTypedName},
					{0x0040A160, "UT", srTyped}, {0x0040A123, "PN", srObserver}, {0x0040A121, "DA", "20240102"}}
				if c.valueType != "" {
					els = append(els, el{0x0040A040, "CS", c.valueType})
				}
				if c.content {
					els = append(els, el{0x0040A730, "SQ", []*dataset.Dataset{measurement(t)}})
				}
				return build(t, els...)
			}
			ds := report()
			apply(t, reportEngine(t, option), ds)
			if got, _ := text(ds, 0x0040A160); strings.Contains(got, "Johnathan") || !strings.Contains(got, "called") {
				t.Errorf("under the option the text is %q, want the name alone cut", got)
			}
			ds = report()
			apply(t, reportEngine(t, alone), ds)
			if got, has := text(ds, 0x0040A160); has {
				t.Errorf("under the basic profile alone the text is %q, want it removed", got)
			}
			file := writeFile(t, ds)
			for _, v := range []string{"Reader", "20240102"} {
				if bytes.Contains(file, []byte(v)) {
					t.Errorf("%q is in the written file", v)
				}
			}
		})
	}
	// The concept's row decides here too: an organization's name goes, declared
	// or not.
	org := build(t, el{tagCodeValue, "SH", "121009"}, el{tagCodingScheme, "SH", "DCM"}, el{0x00080104, "LO", "Person Observer's Organization Name"})
	for _, declared := range []bool{false, true} {
		ds := build(t, el{tSOPClass, "UI", srStorage}, el{tSOPInstance, "UI", "1.2.3.4"}, el{tPatientID, "LO", "PAT001"},
			el{tagConceptNameCode, "SQ", []*dataset.Dataset{org}}, el{0x0040A160, "UT", "Saint Example Hospital"})
		if declared {
			if err := ds.Add(dataelem.NewDataElement(tagOf(0x0040A040), "CS", []byte("TEXT"))); err != nil {
				t.Fatal(err)
			}
		}
		apply(t, reportEngine(t, option), ds)
		if got, has := text(ds, 0x0040A160); has {
			t.Errorf("the organization of a root that declares it (%v) is %q, want it removed", declared, got)
		}
	}
}

// TestAContentValueInNoContentItemIsDecided guards a Text Value (0040,A160)
// that stands in a report but in no content item: in a table, its cell or a
// column's definition (PS3.3 C.18.10), and in an item of a measured value, a
// concept's name, a code or a reference, the concept's name of a kept
// container among them. It is cleaned under the option and removed without it,
// as no value of an item says what it is. A name, a date, a time and a UID
// there are decided by their rows of PS3.15 Table E.1-1.
func TestAContentValueInNoContentItemIsDecided(t *testing.T) {
	alone, option := contentBases()
	const uid = "1.2.3.77"
	stray := []el{{0x0040A160, "UT", srTyped}, {0x0040A123, "PN", srObserver}, {0x0040A121, "DA", "20240102"}, {0x0040A120, "DT", "20240103"},
		{0x0040A122, "TM", "101112"}, {0x0040A124, "UI", uid}}
	with := func(own ...el) []*dataset.Dataset { return []*dataset.Dataset{build(t, append(own, stray...)...)} }
	for name, c := range map[string]struct {
		item func() *dataset.Dataset
		at   []uint32
	}{
		"a cell": {func() *dataset.Dataset { return tableItem(t, with(el{0x00720072, "DS", "14"})...) }, []uint32{0x0040A801, 0x0040A808}},
		"a table": {func() *dataset.Dataset { return localItem(t, "LOC1", "TABLE", el{0x0040A801, "SQ", with()}) },
			[]uint32{0x0040A801}},
		"a column": {func() *dataset.Dataset {
			return localItem(t, "LOC1", "TABLE", el{0x0040A801, "SQ", []*dataset.Dataset{build(t, el{0x0040A807, "SQ", with()})}})
		}, []uint32{0x0040A801, 0x0040A807}},
		"a measured value": {func() *dataset.Dataset {
			return localItem(t, "LOC1", "NUM", el{0x0040A300, "SQ", with(el{0x0040A30A, "DS", "14"})})
		},
			[]uint32{0x0040A300}},
		"a code": {func() *dataset.Dataset {
			return localItem(t, "LOC1", "CODE", el{0x0040A168, "SQ", with(el{tagCodeValue, "SH", "A1"}, el{tagCodingScheme, "SH", "99LOCAL"})})
		}, []uint32{0x0040A168}},
		"a reference": {func() *dataset.Dataset { return localItem(t, "LOC1", "IMAGE", el{0x00081199, "SQ", with()}) }, []uint32{0x00081199}},
		"a container's concept": {func() *dataset.Dataset {
			return build(t, el{0x0040A040, "CS", "CONTAINER"}, el{tagConceptNameCode, "SQ", with(el{tagCodeValue, "SH", "A1"}, el{tagCodingScheme, "SH", "99LOCAL"})})
		}, []uint32{tagConceptNameCode}},
	} {
		t.Run(name, func(t *testing.T) {
			ds := namedReport(t, nil, c.item())
			apply(t, reportEngine(t, option), ds)
			in := item(t, ds, 0x0040A730, 0)
			for _, s := range c.at {
				in = item(t, in, s, 0)
			}
			if got, _ := text(in, 0x0040A160); strings.Contains(got, "Johnathan") || !strings.Contains(got, "called") {
				t.Errorf("under the option the text is %q, want the name alone cut", got)
			}
			if got, _ := text(in, 0x0040A124); got != RemapUID(testKeys.UID, uid) {
				t.Errorf("the UID is %q, want it remapped", got)
			}
			// A cleaned Content Sequence keeps the item without the option.
			cleaned := namedReport(t, nil, c.item())
			apply(t, reportEngine(t, alone, rule("r", kw("ContentSequence"), aClean)), cleaned)
			dummied := namedReport(t, nil, c.item())
			apply(t, reportEngine(t, alone), dummied)
			for how, file := range map[string][]byte{"the option": writeFile(t, ds), "the basic profile": writeFile(t, dummied), "it, the report cleaned": writeFile(t, cleaned)} {
				for _, v := range []string{"called", "Reader", "20240102", "20240103", "101112"} {
					if bytes.Contains(file, []byte(v)) && (v != "called" || how != "the option") {
						t.Errorf("under %s %q is in the written file", how, v)
					}
				}
			}
			if name == "a container's concept" && len(conceptsOf(t, dummied)) != 1 {
				t.Error("the basic profile alone did not keep the container")
			}
		})
	}
}

// TestARuleThatKeepsBytesOfACellRecordsNoCode guards the codes of a file whose
// profile keeps the bytes of a table's cell, which the engine empties
// otherwise: by the element's tag, its VR or its group.
func TestARuleThatKeepsBytesOfACellRecordsNoCode(t *testing.T) {
	_, option := contentBases()
	for kwd, vr := range map[string]string{"SelectorOBValue": "OB", "SelectorOWValue": "OW", "SelectorOFValue": "OF", "SelectorODValue": "OD",
		"SelectorOLValue": "OL", "SelectorOVValue": "OV"} {
		en := reportEngine(t, option, rule("r", kw(kwd), aKeep))
		if len(en.codes) != 0 {
			t.Errorf("a rule that keeps %s leaves the codes %v", kwd, en.codes)
		}
		if vr == "OB" {
			continue // its row of Table E.1-1 stands over a rule by VR
		}
		if en := reportEngine(t, option, rule("r", vrSel(vr), aKeep)); len(en.codes) != 0 {
			t.Errorf("a rule that keeps every %s leaves the codes %v", vr, en.codes)
		}
	}
	if en := reportEngine(t, option, rule("r", kw("SelectorOWValue"), aRemove)); len(en.codes) != 2 {
		t.Errorf("a rule that removes the bytes leaves the codes %v, want both", en.codes)
	}
}
