// SPDX-License-Identifier: Apache-2.0

package dicomweb

import (
	"encoding/json"
	"slices"
	"testing"
)

// TestLiteralPrefix guards the part of a pattern every match starts with,
// which a search of series by description's prefix reads its index by.
func TestLiteralPrefix(t *testing.T) {
	if LiteralPrefix("T1*x?") != "T1" || LiteralPrefix("abc") != "abc" || LiteralPrefix("*a") != "" {
		t.Error("literal prefix")
	}
}

// TestElementValuesReadsDICOMJSON guards the text a key is matched
// against, read from an element of DICOM JSON (PS3.18 F.2.2): a person's
// name by each component group it holds, as the search tables hold it.
func TestElementValuesReadsDICOMJSON(t *testing.T) {
	for raw, want := range map[string][]string{
		`{"vr":"CS","Value":["MR","CT"]}`:                 {"MR", "CT"},
		`{"vr":"IS","Value":[12]}`:                        {"12"},
		`{"vr":"PN","Value":[{"Alphabetic":"Doe^Jane"}]}`: {"Doe^Jane"},
		`{"vr":"PN","Value":[{"Alphabetic":"Yamada^Tarou","Ideographic":"山田^太郎","Phonetic":"やまだ^たろう"}]}`: {
			"Yamada^Tarou", "山田^太郎", "やまだ^たろう"},
		`{"vr":"PN","Value":[{"Ideographic":"山田^太郎"}]}`: {"山田^太郎"},
		`{"vr":"OB","InlineBinary":"AAAA"}`:             {},
		`not json`:                                      nil,
	} {
		got := ElementValues(json.RawMessage(raw))
		if !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q", raw, got, want)
		}
	}
}
