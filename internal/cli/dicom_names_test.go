// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestAttributeNamesCarryTheirTag guards the words an attribute is shown in
// for a person: the keyword PS3.6 gives and the tag, whichever way the
// attribute was written; a private or unknown one stays as written.
func TestAttributeNamesCarryTheirTag(t *testing.T) {
	for in, want := range map[string]string{
		"StationName":       "StationName (0008,1010)",
		"00081010":          "StationName (0008,1010)",
		"(0008,1010)":       "StationName (0008,1010)",
		"0008,1010":         "StationName (0008,1010)",
		"0009,0010":         "0009,0010",
		"NotAKeyword":       "NotAKeyword",
		"SeriesDescription": "SeriesDescription (0008,103E)",
	} {
		if got := attributeName(in); got != want {
			t.Errorf("attributeName(%q) = %q, want %q", in, got, want)
		}
	}
	text := "the rule keeps 00081010 but 00081010 is in the removed list; UID 1.2.00081010.5 stays"
	got := nameTagsIn(text)
	if strings.Count(got, "StationName (0008,1010)") != 2 || !strings.Contains(got, "1.2.00081010.5") {
		t.Errorf("nameTagsIn: %q", got)
	}
}

// TestRuleWordsArePlain guards a rule's selector and action in plain words
// where a comparison of profile versions shows them.
func TestRuleWordsArePlain(t *testing.T) {
	sel := &v1.ProfileSelector{Kind: &v1.ProfileSelector_Tag{Tag: "00081010"}}
	if got := selectorWords(sel); got != "StationName (0008,1010)" {
		t.Errorf("selector: %q", got)
	}
	act := &v1.ProfileAction{Kind: &v1.ProfileAction_RemoveUnlessRequired{RemoveUnlessRequired: &v1.RemoveUnlessRequiredAction{}}}
	if got := ruleActionWords(act); got != "removed unless required, else a dummy" {
		t.Errorf("action: %q", got)
	}
	rep := &v1.ProfileAction{Kind: &v1.ProfileAction_Replace{Replace: &v1.ReplaceAction{Value: &v1.ReplaceAction_Constant{Constant: "ANON"}}}}
	if got := ruleActionWords(rep); got != `replaced by a fixed text: "ANON"` {
		t.Errorf("replace: %q", got)
	}
}

// TestHeaderRows guards the table of a header: keyword, tag, VR and value in
// tag order, a person name by its alphabetic form, a sequence by its count,
// binary and bulk data as what they are, and a header that is not the DICOM
// JSON model refused so the caller can show it as sent.
func TestHeaderRows(t *testing.T) {
	rows, err := headerRows(`{"00100010":{"vr":"PN","Value":[{"Alphabetic":"DOE^J"}]},"00080060":{"vr":"CS","Value":["MR","CT"]},` +
		`"00081140":{"vr":"SQ","Value":[{},{}]},"7FE00010":{"vr":"OB","InlineBinary":"AAAA"},"00091001":{"vr":"LO","Value":["x"]},"00200013":{"vr":"IS"}}`)
	if err != nil {
		t.Fatal(err)
	}
	want := [][]string{
		{"Modality", "Modality", "(0008,0060)", "CS", `MR\CT`},
		{"Referenced Image Sequence", "ReferencedImageSequence", "(0008,1140)", "SQ", "(2 items)"},
		{"Patient's Name", "PatientName", "(0010,0010)", "PN", "DOE^J"},
		{"Instance Number", "InstanceNumber", "(0020,0013)", "IS", "-"},
		{"private", "-", "(0009,1001)", "LO", "x"},
		{"Pixel Data", "PixelData", "(7FE0,0010)", "OB", "(binary)"},
	}
	// Private tags sort by their digits, between the standard ones.
	if len(rows) != len(want) {
		t.Fatalf("%d rows, want %d: %v", len(rows), len(want), rows)
	}
	got := map[string][]string{}
	for _, r := range rows {
		got[r[2]] = r
	}
	for _, w := range want {
		if g := got[w[2]]; strings.Join(g, "|") != strings.Join(w, "|") {
			t.Errorf("row %s = %v, want %v", w[2], g, w)
		}
	}
	if _, err := headerRows("not json"); err == nil {
		t.Error("a header that is not JSON is accepted")
	}
	if got := transferSyntaxName("1.2.840.10008.1.2.1"); got != "Explicit VR Little Endian (1.2.840.10008.1.2.1)" {
		t.Errorf("transferSyntaxName = %q", got)
	}
}

// TestHeaderRowsNamePrivateElements guards the names of private elements,
// which PS3.6 does not list: a creator element is PrivateCreator; a data
// element is named from the private dictionary under the creator that
// reserved its block, whichever block the file used; one the dictionary does
// not know is "private" with its creator, so a reader still sees whose it is.
func TestHeaderRowsNamePrivateElements(t *testing.T) {
	rows, err := headerRows(`{"00290011":{"vr":"LO","Value":["SIEMENS CSA HEADER "]},` +
		`"00291110":{"vr":"OB","InlineBinary":"AAAA"},"00291199":{"vr":"LO","Value":["y"]},` +
		`"00430010":{"vr":"LO","Value":["ACME LAB"]},"00431001":{"vr":"LO","Value":["z"]}}`)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"(0029,0011)": "Private Creator|PrivateCreator",
		"(0029,1110)": "CSA Image Header Info|CSAImageHeaderInfo",
		"(0029,1199)": "private (SIEMENS CSA HEADER)|-",
		"(0043,0010)": "Private Creator|PrivateCreator",
		"(0043,1001)": "private (ACME LAB)|-",
	}
	for _, r := range rows {
		if w, ok := want[r[2]]; !ok || r[0]+"|"+r[1] != w {
			t.Errorf("row %s named %q, want %q", r[2], r[0]+"|"+r[1], w)
		}
		delete(want, r[2])
	}
	for k := range want {
		t.Errorf("no row for %s", k)
	}
}
