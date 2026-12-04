// SPDX-License-Identifier: Apache-2.0

package search

import (
	"slices"
	"testing"
)

// TestExtractKeepsOrderAndWholeNames guards the row read from a header in
// the DICOM JSON Model, the form an archive step and a rebuild read: a
// multi-valued attribute keeps its values in the order the file wrote them
// (Image Type's ORIGINAL first), an empty value between two keeps its place,
// and a person's name stays one value with its component groups joined by
// "=" (PS3.5 6.2.1.2), while the values tables are given one row per group,
// each with its place, and Assemble gives the cell back from those rows.
func TestExtractKeepsOrderAndWholeNames(t *testing.T) {
	js := []byte(`{"00080008":{"vr":"CS","Value":["ORIGINAL","PRIMARY","M","ND"]},` +
		`"00180020":{"vr":"CS","Value":["SE","IR"]},` +
		`"00081070":{"vr":"PN","Value":[{"Alphabetic":"Roe^Ann"},null,{"Alphabetic":"Doe^Jo"}]},` +
		`"00100010":{"vr":"PN","Value":[{"Alphabetic":"Yamada^Tarou","Ideographic":"山田^太郎","Phonetic":"やまだ^たろう"}]},` +
		`"00080030":{"vr":"TM","Value":["101500.250"]}}`)
	r := ExtractJSON(js, "1.2.3")
	want := map[string][]string{
		"ImageType":        {"ORIGINAL", "PRIMARY", "M", "ND"},
		"ScanningSequence": {"SE", "IR"},
		"OperatorsName":    {"Roe^Ann", "", "Doe^Jo"},
		"PatientName":      {"Yamada^Tarou=山田^太郎=やまだ^たろう"},
		"StudyTime":        {"101500.25"},
	}
	for field, w := range want {
		if c, _ := r.Cell(field); !slices.Equal(c.Texts, w) {
			t.Errorf("%s is %q, want %q", field, c.Texts, w)
		}
	}
	parts := map[string][]Part{}
	var groups []string
	for _, v := range Values(r) {
		key := map[string]string{"series_search_image_type": "ImageType", "series_search_scanning_sequence": "ScanningSequence",
			"series_search_operators_name": "OperatorsName", "series_search_patient_name": "PatientName"}[v.Table]
		// The rows are given back in the reverse order: Assemble sorts them.
		parts[key] = append([]Part{{Place: v.Place, Group: v.Group, Text: v.Text}}, parts[key]...)
		if key == "PatientName" {
			groups = append(groups, v.Text)
		}
	}
	if w := []string{"Yamada^Tarou", "山田^太郎", "やまだ^たろう"}; !slices.Equal(groups, w) {
		t.Errorf("the name's rows hold %q, want one for each group %q, so each matches", groups, w)
	}
	for field, ps := range parts {
		if got := Assemble(ps); !slices.Equal(got, want[field]) {
			t.Errorf("%s assembled from its rows is %q, want %q", field, got, want[field])
		}
	}
}

// TestAssembleNameGroupsInPlace guards a name with only some of its groups:
// a missing group in the middle stays as an empty group, one at the end is
// left out, and a value with no row between two others is an empty value.
func TestAssembleNameGroupsInPlace(t *testing.T) {
	for _, c := range []struct {
		parts []Part
		want  []string
	}{
		{[]Part{{0, 1, "山田^花子"}}, []string{"=山田^花子"}},
		{[]Part{{0, 2, "やまだ"}, {0, 0, "Yamada"}}, []string{"Yamada==やまだ"}},
		{[]Part{{2, 0, "C"}, {0, 0, "A"}}, []string{"A", "", "C"}},
		{nil, nil},
	} {
		if got := Assemble(c.parts); !slices.Equal(got, c.want) {
			t.Errorf("Assemble(%v) = %q, want %q", c.parts, got, c.want)
		}
	}
}
