// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"testing"

	"github.com/amrshadid/go-dicom/uid"
)

// TestAnUnknownTransferSyntaxIsRefused guards every user of the engine
// (reception, a run over archived files, a trial, a copy made as it is
// sent) against a data set in a syntax PS3.6 Table A-1 does not hold: it is
// refused as unreadable with nothing changed, while a data set in any syntax
// of the table, and one that names none, is worked on.
func TestAnUnknownTransferSyntaxIsRefused(t *testing.T) {
	en := newTestEngine(t, testKeys, Options{})
	made := func(syntax string) (*Failure, string) {
		ds := build(t, el{0x00080018, "UI", "1.2.3.4.99"}, el{0x00100010, "PN", "Doe^Jane"})
		ds.SetTransferSyntaxUID(syntax)
		_, err := en.Apply(context.Background(), ds, Reception{})
		var f *Failure
		if err != nil && !errors.As(err, &f) {
			t.Fatal(err)
		}
		return f, mustText(t, ds, 0x00100010)
	}
	for _, syntax := range []string{"1.2.840.113619.5.2", "1.2.840.10008.1.2.4.9999", "1.2.840.10008.5.1.4.1.1.2"} {
		if f, name := made(syntax); f == nil || f.Cause != CauseUnreadable || name != "Doe^Jane" {
			t.Errorf("%s: %+v, and the data set holds %q; want unreadable and it unchanged", syntax, f, name)
		}
	}
	for _, f := range uid.AllTransferSyntaxFacts() {
		if got, _ := made(f.UID); got != nil {
			t.Errorf("%s was refused: %+v", f.UID, got)
		}
	}
	if got, _ := made(""); got != nil {
		t.Errorf("a data set that names no syntax was refused: %+v", got)
	}
}
