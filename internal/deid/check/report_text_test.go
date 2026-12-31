// SPDX-License-Identifier: Apache-2.0

package check

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/dataset"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/deid/profile"
)

// TestReportTextStaysWithoutTheBasicProfile guards what the warning about
// the Clean Structured Content Option without the basic profile says
// (CodeKeepsReportText): the text of a content item, of a concept PS3.15
// Table E.3.4-1 lists or not, at any depth, is written as it was typed; an
// address and a telephone number pass the check after; a text holding the
// patient's name is not cleaned, and the check after finds it. An empty of
// TextValue, the cure the warning names, leaves none of it.
func TestReportTextStaysWithoutTheBasicProfile(t *testing.T) {
	const typed = "lives at 12 Elm Street, telephone 555-0199, seen by Olga Outside"
	const named = "told Robert Reader by telephone"
	textItem := func(code, scheme, value string) *dataset.Dataset {
		concept := build(t, el{0x00080100, "SH", code}, el{0x00080102, "SH", scheme}, el{0x00080104, "LO", "A concept"})
		return build(t, el{0x0040A040, "CS", "TEXT"}, el{0x0040A043, "SQ", []*dataset.Dataset{concept}}, el{0x0040A160, "UT", value})
	}
	report := func(values ...string) el {
		items := []*dataset.Dataset{textItem("121106", "DCM", values[0]), textItem("LOC1", "99LOCAL", values[0])}
		container := build(t, el{0x0040A040, "CS", "CONTAINER"}, el{0x0040A730, "SQ", []*dataset.Dataset{textItem("LOC2", "99LOCAL", values[len(values)-1])}})
		return el{0x0040A730, "SQ", append(items, container)}
	}
	option := profile.AnnexE("clean-structured-content")
	empty := &v1.ProfileRule{Name: "report-text", Reason: "typed by a person",
		Selector: &v1.ProfileSelector{Kind: &v1.ProfileSelector_Keyword{Keyword: "TextValue"}},
		Action:   &v1.ProfileAction{Kind: &v1.ProfileAction_Empty{Empty: &v1.EmptyAction{}}}}
	run := func(rules []*v1.ProfileRule, values ...string) (written []byte, err error) {
		e, problems := profile.Expand(&v1.ProfileDocument{Bases: []string{option}, Rules: rules}, profile.Shipped())
		if problems != nil {
			t.Fatal(problems)
		}
		k := func(b byte) []byte { return bytes.Repeat([]byte{b}, 32) }
		en, err := engine.New(e, engine.Keys{UID: k('u'), Date: k('d'), Hash: k('h')}, engine.Options{Method: "report@1"})
		if err != nil {
			t.Fatal(err)
		}
		path, rec := deidentifyName(t, en, "Reader^Robert", report(values...))
		_, err = checkWritten(t, path, rec.Needles, rec.Written)
		return readBytes(t, path), err
	}

	written, err := run(nil, typed)
	if err != nil {
		t.Errorf("the check after holds a file whose report holds an address and a telephone number: %v", err)
	}
	if got := strings.Count(string(written), typed); got != 3 {
		t.Errorf("the typed text is in the file %d times, want 3, one per item", got)
	}

	written, err = run(nil, named)
	if _, held := errors.AsType[*Residual](err); !held {
		t.Errorf("a report holding the patient's name gave %v, want the file held", err)
	}
	if !strings.Contains(string(written), "Robert Reader") {
		t.Error("the patient's name was cleaned out of the report's text, which the warning says does not happen")
	}

	written, err = run([]*v1.ProfileRule{empty}, typed, named)
	if err != nil {
		t.Errorf("with TextValue emptied the file is held: %v", err)
	}
	if strings.Contains(string(written), "Elm Street") || strings.Contains(string(written), "Robert Reader") {
		t.Error("typed text stays in the file although TextValue is emptied")
	}
}

// TestACutALayerLostHoldsTheFile guards a text one layer's redact would cut
// out of a report's finding while another layer's table (PS3.15 Table
// E.3.4-1) replaces the finding whole: a copy of it kept in the meaning of a
// code is found by the check after, whichever layer is above, and the file is
// held.
func TestACutALayerLostHoldsTheFile(t *testing.T) {
	const copied = "was MRN123456"
	concept := func() *dataset.Dataset {
		return build(t, el{0x00080100, "SH", "121071"}, el{0x00080102, "SH", "DCM"}, el{0x00080104, "LO", "Finding"})
	}
	table := &v1.ProfileDocument{Bases: []string{profile.AnnexE("basic"), profile.AnnexE("clean-structured-content")}}
	redact := &v1.ProfileDocument{Rules: []*v1.ProfileRule{{Name: "mrn", Reason: "a record number",
		Selector: &v1.ProfileSelector{Kind: &v1.ProfileSelector_Keyword{Keyword: "TextValue"}},
		Action:   &v1.ProfileAction{Kind: &v1.ProfileAction_Redact{Redact: &v1.RedactAction{Pattern: `MRN\d{6}`}}}}}}
	for name, docs := range map[string][]*v1.ProfileDocument{"redact above": {table, redact}, "redact below": {redact, table}} {
		t.Run(name, func(t *testing.T) {
			var layers []profile.Layer
			for i, doc := range docs {
				e, problems := profile.Expand(doc, profile.Shipped())
				if problems != nil {
					t.Fatal(problems)
				}
				kind := profile.LayerTenant + profile.LayerKind(i)
				layers = append(layers, profile.Layer{Kind: kind, Name: kind.String(), Expanded: e})
			}
			eff, problems := profile.Stack(layers...)
			if problems != nil {
				t.Fatal(problems)
			}
			k := func(b byte) []byte { return bytes.Repeat([]byte{b}, 32) }
			en, err := engine.New(eff.Expanded(), engine.Keys{UID: k('u'), Date: k('d'), Hash: k('h')}, engine.Options{Method: "report@1"})
			if err != nil {
				t.Fatal(err)
			}
			finding := build(t, el{0x00080100, "SH", "X1"}, el{0x00080102, "SH", "99LOCAL"}, el{0x00080104, "LO", copied})
			local := build(t, el{0x00080100, "SH", "LOC1"}, el{0x00080102, "SH", "99LOCAL"}, el{0x00080104, "LO", "Coded"})
			path, rec := deidentifyName(t, en, "Reader^Robert", el{0x0040A730, "SQ", []*dataset.Dataset{
				build(t, el{0x0040A040, "CS", "TEXT"}, el{0x0040A043, "SQ", []*dataset.Dataset{concept()}}, el{0x0040A160, "UT", "seen MRN123456 mass"}),
				build(t, el{0x0040A040, "CS", "CODE"}, el{0x0040A043, "SQ", []*dataset.Dataset{local}}, el{0x0040A168, "SQ", []*dataset.Dataset{finding}}),
			}})
			if !strings.Contains(string(readBytes(t, path)), copied) {
				t.Fatal("the meaning of the code is not in the file, so nothing is proven")
			}
			_, err = checkWritten(t, path, rec.Needles, rec.Written)
			if _, held := errors.AsType[*Residual](err); !held {
				t.Errorf("the check after answers %v, want the file held for the number", err)
			}
		})
	}
}
