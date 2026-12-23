// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"bytes"
	"testing"

	"github.com/amrshadid/go-dicom/anonymize"
	"github.com/amrshadid/go-dicom/dataset"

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

// TestEveryContentTableConceptOfSNOMEDHasItsRetiredCode guards the
// equivalences of PS3.16 Table O-1 against the table of PS3.15 E.3.4-1:
// each SCT concept of the library's table has a retired code here, and
// each retired code maps to a concept of the table.
func TestEveryContentTableConceptOfSNOMEDHasItsRetiredCode(t *testing.T) {
	listed := map[string]bool{}
	for e := range anonymize.ContentItemEntries() {
		if e.CodingScheme == "SCT" {
			listed[e.CodeValue] = true
		}
	}
	mapped := map[string]bool{}
	for _, sct := range retiredSNOMED {
		mapped[sct] = true
		if !listed[sct] {
			t.Errorf("%s is mapped but Table E.3.4-1 does not list it", sct)
		}
	}
	for sct := range listed {
		if !mapped[sct] {
			t.Errorf("SCT %s of Table E.3.4-1 has no retired code", sct)
		}
	}
	if got := currentConcept(&profile.Concept{Scheme: "DCM", Value: "F-02455"}); got.Scheme != "DCM" {
		t.Errorf("a DCM code was mapped to %v", got)
	}
}
