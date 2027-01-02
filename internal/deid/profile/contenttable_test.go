// SPDX-License-Identifier: Apache-2.0

package profile

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/anonymize"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestEveryRetiredCodeNamesAConceptOfTheContentTable guards the equivalences
// of PS3.16 Tables O-1 and D-1 against Table E.3.4-1 of PS3.15: each SCT
// concept of the library's table has a retired code here, each retired code,
// of SNOMED or DCM, maps to a concept the table lists, no code the table
// itself lists is read as another, and a code is mapped under its own scheme
// alone.
func TestEveryRetiredCodeNamesAConceptOfTheContentTable(t *testing.T) {
	listed := map[Concept]bool{}
	for e := range anonymize.ContentItemEntries() {
		listed[Concept{Scheme: e.CodingScheme, Value: e.CodeValue}] = true
	}
	mapped := map[string]bool{}
	for _, sct := range retiredSNOMED {
		mapped[sct] = true
		if !listed[Concept{Scheme: "SCT", Value: sct}] {
			t.Errorf("SCT %s is mapped but Table E.3.4-1 does not list it", sct)
		}
	}
	for c := range listed {
		if c.Scheme == "SCT" && !mapped[c.Value] {
			t.Errorf("SCT %s of Table E.3.4-1 has no retired code", c.Value)
		}
		if got := currentConcept(c); got != c {
			t.Errorf("%v, which the table lists, is read as %v", c, got)
		}
	}
	for old, c := range retiredDCM {
		if !listed[c] {
			t.Errorf("DCM %s is read as %v, which Table E.3.4-1 does not list", old, c)
		}
		if got := currentConcept(Concept{Scheme: "99LOCAL", Value: old}); got.Scheme != "99LOCAL" {
			t.Errorf("a local code %s was read as %v", old, got)
		}
	}
	if got := currentConcept(Concept{Scheme: "DCM", Value: "F-02455"}); got.Scheme != "DCM" {
		t.Errorf("a DCM code was read as %v", got)
	}
}

// TestTheContentTableIsFrozen guards that PS3.15 Table E.3.4-1 is the one the
// bases of this edition were made with: the engine reads it from the DICOM
// library as a file is processed, not from a stored version, so a library
// whose table differs would change what every stored version does to a
// structured report. The checksum is over each row's key, its value type and
// its code in every column, in the order of the keys; a row added, removed or
// changed fails here, and is then a decision to make, not a silent change.
func TestTheContentTableIsFrozen(t *testing.T) {
	const wantRows, want = 214, "24b4226d5afd8501411520935fffa0dedef3715aa2ab4a3d759c833b00ec4ddc"
	var rows []string
	for e := range anonymize.ContentItemEntries() {
		row := []string{e.CodingScheme, e.CodeValue, e.ValueType, e.Basic()}
		for _, b := range annexE {
			if b.column != anonymize.ColumnBasic {
				row = append(row, fmt.Sprintf("%s=%s", b.name, e.Code(b.column)))
			}
		}
		rows = append(rows, strings.Join(row, "|"))
	}
	slices.Sort(rows)
	sum := sha256.Sum256([]byte(strings.Join(rows, "\n")))
	if got := hex.EncodeToString(sum[:]); len(rows) != wantRows || got != want {
		t.Errorf("Table E.3.4-1 of edition %s has %d rows of checksum %s, want %d of %s", anonymize.ContentItemTableEdition, len(rows), got, wantRows, want)
	}
}

// TestARuleThatKeepsATableItemIsWarnedOf guards the warning on a version of
// its own rule that names the value of a content item and leaves more of it
// than PS3.15 Table E.3.4-1 does (keeps_base_change), and so the codes its
// files claim (KeepsBaseChange): a keep, a clean or a redact of what the
// table removes or replaces, by whichever selector, under a retired code
// too; a generalize of a date it does, whose year stays; a clean of a sequence
// of items the basic profile removes or gives a dummy, but not where an
// option of the version cleans it itself; a keep of the text or the UID of a
// table's cell (PS3.3 C.18.10) or of a text in the report's root, which no
// row lists; not a rule that takes the value out or writes another, one on an item
// the table does not list or keeps, nor one over a version without the basic
// profile, which the table does not decide.
func TestARuleThatKeepsATableItemIsWarnedOf(t *testing.T) {
	item := func(scheme, value, vt string) *v1.ProfileSelector {
		return &v1.ProfileSelector{Kind: &v1.ProfileSelector_ContentItem{ContentItem: &v1.ContentItemSelector{Scheme: scheme, Value: value, ValueType: vt}}}
	}
	kw := func(k string) *v1.ProfileSelector {
		return &v1.ProfileSelector{Kind: &v1.ProfileSelector_Keyword{Keyword: k}}
	}
	path := func(p string) *v1.ProfileSelector {
		return &v1.ProfileSelector{Kind: &v1.ProfileSelector_Path{Path: p}}
	}
	vr := func(v string) *v1.ProfileSelector {
		return &v1.ProfileSelector{Kind: &v1.ProfileSelector_Vr{Vr: v}}
	}
	group40 := &v1.ProfileSelector{Kind: &v1.ProfileSelector_Group{Group: "0040"}}
	anyValue := &v1.ProfileSelector{Kind: &v1.ProfileSelector_ValuePattern{ValuePattern: &v1.ValuePatternSelector{Pattern: ".*"}}}
	cleans := &v1.ProfileAction{Kind: &v1.ProfileAction_Clean{Clean: &v1.CleanAction{}}}
	redacts := &v1.ProfileAction{Kind: &v1.ProfileAction_Redact{Redact: &v1.RedactAction{Pattern: `MRN\d{6}`}}}
	hashes := &v1.ProfileAction{Kind: &v1.ProfileAction_Hash{Hash: &v1.HashAction{}}}
	generalizes := &v1.ProfileAction{Kind: &v1.ProfileAction_Generalize{Generalize: &v1.GeneralizeAction{}}}
	removes := &v1.ProfileAction{Kind: &v1.ProfileAction_Remove{Remove: &v1.RemoveAction{}}}
	basic, option := AnnexE("basic"), AnnexE("clean-structured-content")
	both := []string{basic, option}
	descriptors := []string{basic, option, AnnexE("clean-descriptors")}
	for _, c := range []struct {
		name  string
		bases []string
		sel   *v1.ProfileSelector
		act   *v1.ProfileAction
		says  string // "" for no warning
	}{
		{"keep a removed item", both, item("DCM", "121106", "TEXT"), keepAction, "DCM 121106 TEXT (PS3.15 Table E.3.4-1, remove)"},
		{"keep it with no value type", both, item("DCM", "121106", ""), keepAction, "0040A120"},
		{"keep it under the basic profile alone", []string{basic}, item("DCM", "121106", "TEXT"), keepAction, "DCM 121106 TEXT"},
		{"clean a removed item", both, item("DCM", "121106", "TEXT"), cleans, "does not recognize"},
		{"redact a removed item", both, item("DCM", "121106", "TEXT"), redacts, "does not cut"},
		{"clean a replaced item", both, item("DCM", "121071", "TEXT"), cleans, "DCM 121071 TEXT (PS3.15 Table E.3.4-1, dummy)"},
		{"keep a retired code", both, item("DCM", "121060", "TEXT"), keepAction, "LN 11329-0 TEXT"},
		{"keep an NCDR item", both, item("NCDR", "53", "TEXT"), keepAction, "NCDR [2.0b] 53 TEXT"},
		{"keep a removed code", both, item("DCM", "121032", "CODE"), keepAction, "DCM 121032 CODE"},
		{"keep every text by keyword", both, kw("TextValue"), keepAction, "PS3.15 Table E.3.4-1"},
		{"clean every text by path", both, path("**/ContentSequence[*]/TextValue"), cleans, "PS3.15 Table E.3.4-1"},
		{"keep every image reference", both, kw("ReferencedSOPSequence"), keepAction, "IMAGE (PS3.15 Table E.3.4-1, remove)"},
		{"keep what an option cleans", descriptors, item("DCM", "121106", "TEXT"), keepAction, "clean)"},
		{"keep an unlisted item of a dummied report", []string{basic}, item("99LOCAL", "X1", "TEXT"), keepAction, "does not list"},
		{"keep every text by its VR", both, vr("UT"), keepAction, "PS3.15 Table E.3.4-1, dummy"},
		{"clean every text by its VR", both, vr("UT"), cleans, "PS3.15 Table E.3.4-1, dummy"},
		{"keep the group", both, group40, keepAction, "PS3.15 Table E.3.4-1, dummy"},
		{"keep every value", both, anyValue, keepAction, "PS3.15 Table E.3.4-1, dummy"},
		{"keep every meaning", both, kw("CodeMeaning"), keepAction, "the meaning of the concept of a container"},
		{"keep the concepts' meanings", both, path("**/ConceptNameCodeSequence[*]/CodeMeaning"), keepAction, "the meaning of the concept of a container"},
		{"clean the report", []string{basic}, kw("ContentSequence"), cleans, "0040A730 (annex-e/basic:"},
		{"clean the report by path", []string{basic}, path("ContentSequence"), cleans, "0040A730 (annex-e/basic:"},
		{"clean the acquisition context", []string{basic}, kw("AcquisitionContextSequence"), cleans, "00400555 (annex-e/basic:"},
		{"keep the report", []string{basic}, kw("ContentSequence"), keepAction, "0040A730 (annex-e/basic:"},
		{"keep the text of the root", both, path("TextValue"), keepAction, "in no content item (0040A160, clean)"},
		{"keep a text of a table", both, path("**/TabulatedValuesSequence[*]/TextValue"), keepAction, "in no content item (0040A160, clean)"},
		{"clean the text of the root under the basic profile alone", []string{basic}, path("TextValue"), cleans, "(0040A160, remove)"},
		{"keep the bytes of every cell", both, kw("SelectorOWValue"), keepAction, "the bytes of a cell of a structured report's table (00720069, empty)"},
		{"keep the bytes of every cell by their VR", both, vr("OF"), keepAction, "(00720067, empty)"},
		{"keep every cell's text", both, kw("SelectorUCValue"), keepAction, "a structured report's table (0072006F, clean)"},
		{"keep every cell's text by its VR", both, vr("UC"), keepAction, "(0072006F, clean)"},
		{"keep the cells' group", both, &v1.ProfileSelector{Kind: &v1.ProfileSelector_Group{Group: "0072"}}, keepAction, "(0072007F, uid)"},
		{"keep the cells' text by path", both, path("**/CellValuesSequence[*]/SelectorUCValue"), keepAction, "(0072006F, clean)"},
		{"clean every cell's text under the basic profile alone", []string{basic}, kw("SelectorUCValue"), cleans, "(0072006F, empty)"},
		{"keep every cell's UID", both, kw("SelectorUIValue"), keepAction, "(0072007F, uid)"},
		{"generalize every date", both, kw("Date"), generalizes, "DATE (PS3.15 Table E.3.4-1, remove)"},
		{"generalize a removed date", both, item("DCM", "111060", "DATE"), generalizes, "keeps the year"},
		{"generalize a date of a dummied report", []string{basic}, item("99LOCAL", "X1", "DATE"), generalizes, "does not list"},

		{"clean the report the option cleans", both, kw("ContentSequence"), cleans, ""},
		{"clean the acquisition context the option cleans", both, kw("AcquisitionContextSequence"), cleans, ""},
		{"clean every sequence, which the base names by their tags", []string{basic}, vr("SQ"), cleans, ""},
		{"generalize a study's date", both, kw("StudyDate"), generalizes, ""},
		{"generalize dates an option keeps", []string{basic, option, AnnexE("retain-longitudinal-full-dates")}, item("DCM", "111060", "DATE"), generalizes, ""},
		{"keep dates by their VR, which the base names by their tags", both, vr("DA"), keepAction, ""},
		{"remove every text by its VR", both, vr("UT"), removes, ""},
		{"keep the meanings of other codes", both, path("AnatomicRegionSequence[*]/CodeMeaning"), keepAction, ""},
		{"clean what an option cleans", descriptors, item("DCM", "121106", "TEXT"), cleans, ""},
		{"keep what an option keeps", []string{basic, option, AnnexE("retain-device-identity")}, item("DCM", "121013", "TEXT"), keepAction, ""},
		{"keep an unlisted item", both, item("99LOCAL", "X1", "TEXT"), keepAction, ""},
		{"keep a reference the table dummies", both, item("DCM", "121233", "IMAGE"), keepAction, ""},
		{"hash a removed item", both, item("DCM", "121106", "TEXT"), hashes, ""},
		{"remove every text", both, kw("TextValue"), removes, ""},
		{"clean the text of the root", both, path("TextValue"), cleans, ""},
		{"remove the bytes of every cell", both, kw("SelectorOWValue"), removes, ""},
		{"keep a selector's bytes outside a report", both, path("00720022[*]/SelectorOWValue"), keepAction, ""},
		{"clean every cell's text", both, kw("SelectorUCValue"), cleans, ""},
		{"remove every cell's text by its VR", both, vr("UC"), removes, ""},
		{"keep the UIDs of cells an option keeps", []string{basic, option, AnnexE("retain-uids")}, kw("SelectorUIValue"), keepAction, ""},
		{"keep a selector's text outside a report", both, path("00720022[*]/SelectorUCValue"), keepAction, ""},
		{"keep the numbers of cells", both, kw("SelectorDSValue"), keepAction, ""},
		{"keep another element", both, kw("KVP"), keepAction, ""},
		{"keep a text without the basic profile", []string{option}, item("DCM", "121106", "TEXT"), keepAction, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, problems := Expand(&v1.ProfileDocument{Bases: c.bases, Rules: []*v1.ProfileRule{{Name: "own", Selector: c.sel, Action: c.act}}}, Shipped())
			if problems != nil {
				t.Fatal(problems)
			}
			ws, err := Warnings(e)
			if err != nil {
				t.Fatal(err)
			}
			got := ""
			for _, w := range ws {
				if w.Code == CodeKeepsBaseChange {
					got = w.Message
					if w.Rule != 1 || w.RuleName != "own" {
						t.Errorf("the warning names rule %d %q", w.Rule, w.RuleName)
					}
				}
			}
			if (got == "") != (c.says == "") || !strings.Contains(got, c.says) {
				t.Errorf("warned %q, want %q in it", got, c.says)
			}
			if weakened, err := KeepsBaseChange(e); err != nil || weakened != (c.says != "") {
				t.Errorf("KeepsBaseChange = %v, %v", weakened, err)
			}
		})
	}
}
