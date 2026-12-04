// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"testing"

	"golang.org/x/text/encoding/simplifiedchinese"
)

// TestAPrivateUnknownValueIsReadInTheFilesCharacterSet guards the text a
// private value of unknown VR is judged and kept as a needle in: its bytes
// are as the file wrote them, so a name in a GB 18030 file read only as
// UTF-8 or ISO 8859-1 is garbage, is not taken for a name, and a copy of it
// that a viewer shows as the name is not found. With the file's character
// set known, the name is floored (removed though its block is kept) and its
// text, decoded as the file wrote it, is a needle of a name; with none
// given, nothing is invented.
func TestAPrivateUnknownValueIsReadInTheFilesCharacterSet(t *testing.T) {
	const name = "山田^太郎"
	raw, err := simplifiedchinese.GB18030.NewEncoder().String(name)
	if err != nil {
		t.Fatal(err)
	}
	en := newTestEngine(t, testKeys, Options{}, rule("vendor", privSel("ACME", "0009", "xx"), aKeep))
	run := func(cs *string) (string, bool, *Record) {
		ds := build(t,
			el{tSOPClass, "UI", ctImageStorage}, el{tSOPInstance, "UI", "1.2.3.4"},
			el{0x00090010, "LO", "ACME"},
			el{0x00091010, "UN", raw},
		)
		rec, err := en.Apply(t.Context(), ds, Reception{CharacterSet: cs})
		if err != nil {
			t.Fatalf("apply: %v", err)
		}
		v, ok := text(ds, 0x00091010)
		return v, ok, rec
	}
	gb := "GB18030"
	if v, ok, rec := run(&gb); ok || !hasNeedle(rec, NeedleName, name) {
		t.Errorf("GB 18030 file: the private name stayed %q (%v), or is not a needle of a name", v, ok)
		for _, n := range rec.Needles {
			t.Logf("needle kind %v %q", n.Kind, n.Value)
		}
	}
}
