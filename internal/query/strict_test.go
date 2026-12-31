// SPDX-License-Identifier: Apache-2.0

package query

import (
	"bytes"
	"encoding/binary"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/filebase"
	"github.com/amrshadid/go-dicom/filereader"
)

// The transfer syntaxes the strict tests write.
const (
	implicitLittle = "1.2.840.10008.1.2"
	explicitLittle = "1.2.840.10008.1.2.1"
)

// rawElement writes one data element (PS3.5 7.1), in implicit VR when vr is
// "", its value padded to an even length with a space.
func rawElement(tag uint32, vr string, value string) []byte {
	if len(value)%2 != 0 {
		value += " "
	}
	b := binary.LittleEndian.AppendUint16(nil, uint16(tag>>16))
	b = binary.LittleEndian.AppendUint16(b, uint16(tag)) // #nosec G115 -- the tag's low half.
	n := uint32(len(value))                              // #nosec G115 -- a short test value.
	switch {
	case vr == "":
		b = binary.LittleEndian.AppendUint32(b, n)
	case strings.Contains("OB OW SQ UN UT UC", vr):
		b = binary.LittleEndian.AppendUint32(append(b, vr[0], vr[1], 0, 0), n)
	default:
		b = binary.LittleEndian.AppendUint16(append(b, vr...), uint16(n)) // #nosec G115 -- a short test value.
	}
	return append(b, value...)
}

// rawItem writes a sequence's item that holds the elements.
func rawItem(elements ...[]byte) string {
	body := bytes.Join(elements, nil)
	return string(binary.LittleEndian.AppendUint32([]byte{0xFE, 0xFF, 0x00, 0xE0}, uint32(len(body)))) + string(body) // #nosec G115 -- a short test item.
}

// readRaw returns the data set of a file of the elements, as the library
// reads it: its text decoded, what each element was read from kept.
func readRaw(t *testing.T, syntax string, elements ...[]byte) *dataset.Dataset {
	t.Helper()
	meta := rawElement(0x00020010, "UI", syntax+"\x00")
	file := append(make([]byte, 128), "DICM"...)
	file = append(file, rawElement(0x00020000, "UL", string(binary.LittleEndian.AppendUint32(nil, uint32(len(meta)))))...) // #nosec G115 -- a short test header.
	file = append(append(file, meta...), bytes.Join(elements, nil)...)
	df, err := filereader.ReadDICOMFileWithOptions(filebase.NewFileReader(bytes.NewReader(file)), filereader.ReadOptions{Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	return df.GetDataset()
}

// TestStrictKeepsWhatCannotBeRead guards that no strict condition answers
// over a value that is there and cannot be read for certain, whatever the
// form and whatever the condition asks: "not", absent, present, != and in
// are each an error, so a rule that drops files keeps the file; but bytes
// that are there, whatever they mean, are present, and not absent. The plain
// reading, which routing uses, refuses none of them.
func TestStrictKeepsWhatCannotBeRead(t *testing.T) {
	creator := func(vr string) []byte { return rawElement(0x00110010, vr, "ACME") }
	const private = `(0011,"ACME",01)`
	charset := func(term string) []byte { return rawElement(0x00080005, "CS", term) }
	for name, c := range map[string]struct {
		field, value string
		ds           *dataset.Dataset
	}{
		"a private number of an implicit file": {private, `"A"`, readRaw(t, implicitLittle, creator(""), rawElement(0x00111001, "", "\x41\x00"))},
		"a private zero of an implicit file":   {private, `"A"`, readRaw(t, implicitLittle, creator(""), rawElement(0x00111001, "", "\x00\x00"))},
		"UN bytes that are not text":           {private, `"A"`, readRaw(t, explicitLittle, creator("LO"), rawElement(0x00111001, "UN", "\xff\xfe"))},
		"UN bytes with a backslash":            {private, `"A"`, readRaw(t, explicitLittle, creator("LO"), rawElement(0x00111001, "UN", `B\A`))},
		"bytes of VR OB":                       {private, `"A"`, readRaw(t, explicitLittle, creator("LO"), rawElement(0x00111001, "OB", "AB"))},
		"a number of a wrong length":           {`Rows`, `512`, readRaw(t, explicitLittle, rawElement(0x00280010, "UL", "\x01\x00"))},
		"a value of blanks":                    {`BodyPartExamined`, `"CHEST"`, readRaw(t, explicitLittle, rawElement(0x00180015, "CS", "  "))},
		"a sequence on the path that is text": {`ReferencedStudySequence.ReferencedSOPClassUID`, `"1.2"`,
			readRaw(t, explicitLittle, rawElement(0x00081110, "LO", "1.2"))},
		"a sequence on the path held as UN bytes": {private + `.Modality`, `"CT"`,
			readRaw(t, explicitLittle, creator("LO"), rawElement(0x00111001, "UN", rawItem(rawElement(0x00080060, "", "CT"))))},
		"a path into a private sequence that is OB": {private + `.Modality`, `"CT"`, readRaw(t, explicitLittle, creator("LO"), rawElement(0x00111001, "OB", "AB"))},
		"text not valid in its character set": {`StudyDescription`, `"Head"`,
			readRaw(t, explicitLittle, charset("ISO_IR 192"), rawElement(0x00081030, "LO", "H\xe9ad"))},
		"text past ASCII with no character set": {`StudyDescription`, `"Head"`, readRaw(t, explicitLittle, rawElement(0x00081030, "LO", "H\xe9ad"))},
		"text of a character set not known": {`StudyDescription`, `"Head"`,
			readRaw(t, explicitLittle, charset("ISO_IR 999"), rawElement(0x00081030, "LO", "H\xe9ad"))},
		"a code past ASCII": {`Modality`, `"CT"`, readRaw(t, explicitLittle, charset("ISO_IR 100"), rawElement(0x00080060, "CS", "C\xe9"))},
		"one value of several": {`ImageType`, `"LOCALIZER"`,
			readRaw(t, explicitLittle, charset("ISO_IR 192"), rawElement(0x00080008, "CS", "LOCALIZER\\\xff"))},
		"text with a NUL inside": {`Modality`, `"CT"`, readRaw(t, explicitLittle, rawElement(0x00080060, "CS", "C\x00T "))},
		"text not valid in an item's own character set": {`RequestAttributesSequence.ScheduledProcedureStepDescription`, `"Head"`,
			readRaw(t, explicitLittle, charset("ISO_IR 100"), rawElement(0x00400275, "SQ", rawItem(charset("ISO_IR 192"), rawElement(0x00400007, "LO", "H\xe9ad"))))},
		"a private attribute whose creator is missing": {private, `"A"`, readRaw(t, explicitLittle, rawElement(0x00111001, "LO", "A"))},
		"a private attribute twice": {private, `"A"`, readRaw(t, explicitLittle, creator("LO"), rawElement(0x00110011, "LO", "ACME"),
			rawElement(0x00111001, "LO", "A"), rawElement(0x00111101, "LO", "B"))},
		"a creator that does not decode": {private, `"A"`,
			readRaw(t, explicitLittle, charset("ISO_IR 192"), rawElement(0x00110010, "LO", "AC\xffME"), rawElement(0x00111001, "LO", "A"))},
		"a character set that is damaged": {`SpecificCharacterSet`, `"ISO_IR 100"`,
			readRaw(t, explicitLittle, charset("ISO\xff100"), rawElement(0x00080060, "CS", "CT"))},
		"the file meta information": {`MediaStorageSOPClassUID`, `"1.2"`, readRaw(t, explicitLittle, rawElement(0x00080060, "CS", "CT"))},
	} {
		there := slices.Contains([]string{"a private number of an implicit file", "UN bytes that are not text", "UN bytes with a backslash",
			"bytes of VR OB", "a number of a wrong length"}, name)
		for cond, want := range map[string]Truth{c.field + ` present`: True, c.field + ` absent`: False, `not (` + c.field + ` present)`: False} {
			r, err := Eval(mustParse(t, cond), Input{Dataset: c.ds, Strict: true})
			var re *ReadError
			if there && (err != nil || r.Truth != want) || !there && !errors.As(err, &re) {
				t.Errorf("%s: %s: %v (%v), want it refused, or %v: %v", name, cond, r.Truth, err, want, there)
			}
		}
		for _, cond := range []string{
			`not (` + c.field + ` == ` + c.value + `)`,
			c.field + ` != ` + c.value, c.field + ` in (` + c.value + `, ` + c.value[:1] + strings.Repeat("1", 2) + c.value[len(c.value)-1:] + `)`,
		} {
			n := mustParse(t, cond)
			var re *ReadError
			if r, err := Eval(n, Input{Dataset: c.ds, Strict: true}); !errors.As(err, &re) {
				t.Errorf("%s: %s: %v (%v), want it refused", name, cond, r.Truth, err)
			}
			if _, err := Eval(n, Input{Dataset: c.ds}); err != nil {
				t.Errorf("%s: %s, not strict: %v", name, cond, err)
			}
		}
	}
}

// TestStrictComparisonsRefused guards the values a strict reading knows are
// there, but not what a comparison takes them for: digits of an unknown VR
// compared with a number, which they may be the bytes of, and a sequence
// compared with a value.
func TestStrictComparisonsRefused(t *testing.T) {
	digits := readRaw(t, implicitLittle, rawElement(0x00110010, "", "ACME"), rawElement(0x00111001, "", "10"))
	seq := readRaw(t, explicitLittle, rawElement(0x00110010, "LO", "ACME"), rawElement(0x00111001, "SQ", rawItem(rawElement(0x00080060, "CS", "CT"))))
	for _, c := range []struct {
		cond string
		ds   *dataset.Dataset
		want Truth
		fail bool
	}{
		{`(0011,"ACME",01) = 10`, digits, False, true},
		{`(0011,"ACME",01) != "12"`, digits, False, true},
		{`(0011,"ACME",01) == "abc"`, digits, False, false},
		{`(0011,"ACME",01) present`, digits, True, false},
		{`not ((0011,"ACME",01) == "abc")`, seq, False, true},
		{`(0011,"ACME",01) present`, seq, True, false},
		{`(0011,"ACME",01).Modality == "CT"`, seq, True, false},
	} {
		r, err := Eval(mustParse(t, c.cond), Input{Dataset: c.ds, Strict: true})
		if (err != nil) != c.fail || !c.fail && r.Truth != c.want {
			t.Errorf("%s: %v (%v), want %v, refused %v", c.cond, r.Truth, err, c.want, c.fail)
		}
	}
}

// TestStrictReadsWhatCanBeRead guards that a strict reading refuses no more
// than that: text of the character sets files declare, an element with no
// bytes, which is absent, a private attribute found in the second block of
// its creator, and values of every readable kind.
func TestStrictReadsWhatCanBeRead(t *testing.T) {
	charset := func(term string) []byte { return rawElement(0x00080005, "CS", term) }
	ds := func(elements ...[]byte) *dataset.Dataset { return readRaw(t, explicitLittle, elements...) }
	for _, c := range []struct {
		cond string
		ds   *dataset.Dataset
	}{
		{`StudyDescription == "Kopf schräg"`, ds(charset("ISO_IR 100"), rawElement(0x00081030, "LO", "Kopf schr\xe4g"))},
		{`StudyDescription == "頭部"`, ds(charset("ISO_IR 192"), rawElement(0x00081030, "LO", "頭部"))},
		{`StudyDescription == "山田"`, ds(charset(`\ISO 2022 IR 87`), rawElement(0x00081030, "LO", "\x1b$B;3ED\x1b(B"))},
		{`StudyDescription == "Head"`, ds(charset("ISO_IR 999"), rawElement(0x00081030, "LO", "Head"))},
		{`RequestAttributesSequence.ScheduledProcedureStepDescription == "Schädel"`, ds(charset("ISO_IR 100"),
			rawElement(0x00400275, "SQ", rawItem(rawElement(0x00400007, "LO", "Sch\xe4del"))))},
		{`StudyDescription absent`, ds(rawElement(0x00081030, "LO", ""))},
		{`StudyDescription absent`, ds(rawElement(0x00080060, "CS", "CT"))},
		{`RequestAttributesSequence absent`, ds(rawElement(0x00400275, "SQ", ""))},
		{`RequestAttributesSequence.ScheduledProcedureStepDescription absent`, ds(rawElement(0x00400275, "SQ", ""))},
		{`ImageType[2] absent`, ds(rawElement(0x00080008, "CS", `ORIGINAL\PRIMARY`))},
		{`ImageType[2] == "LOCALIZER"`, ds(rawElement(0x00080008, "CS", `ORIGINAL\\LOCALIZER`))},
		{`StudyInstanceUID == "1.2.3"`, ds(rawElement(0x0020000D, "UI", "1.2.3\x00"))},
		{`Rows = 512`, ds(rawElement(0x00280010, "US", "\x00\x02"))},
		{`StudyDate < 2025-01-01`, ds(rawElement(0x00080020, "DA", "20240229"))},
		{`(0011,"ACME",01) == "A"`, ds(rawElement(0x00110010, "LO", "ACME"), rawElement(0x00110011, "LO", "ACME"), rawElement(0x00111101, "LO", "A"))},
	} {
		if r, err := Eval(mustParse(t, c.cond), Input{Dataset: c.ds, Strict: true}); err != nil || r.Truth != True {
			t.Errorf("%s: %v (%v), want it to hold", c.cond, r.Truth, err)
		}
	}
}

// TestConditionsReadWhatTheFileDeclared guards the two fields that say how a
// file was written, in both readings: its transfer syntax, which no data set
// holds, and its character set, which the data set gives as the UTF-8 its text
// was decoded into. Taken for absent, or for UTF-8, "not" over either would
// hold for every file. Of metadata kept without the file neither is known.
func TestConditionsReadWhatTheFileDeclared(t *testing.T) {
	latin := readRaw(t, explicitLittle, rawElement(0x00080005, "CS", "ISO_IR 100"), rawElement(0x00081030, "LO", "Kopf schr\xe4g"))
	none := readRaw(t, implicitLittle, rawElement(0x00080060, "", "CT"))
	kept := dataset.NewDataset()
	for _, c := range []struct {
		cond string
		ds   *dataset.Dataset
		want Truth
	}{
		{`TransferSyntaxUID == "1.2.840.10008.1.2.1"`, latin, True},
		{`TransferSyntaxUID == "1.2.840.10008.1.2.1"`, none, False},
		{`not (TransferSyntaxUID prefix "1.2.840.10008.1.2")`, none, False},
		{`TransferSyntaxUID absent`, latin, False},
		{`SpecificCharacterSet == "ISO_IR 100"`, latin, True},
		{`SpecificCharacterSet == "ISO_IR 192"`, latin, False},
		{`SpecificCharacterSet absent`, none, True},
		{`TransferSyntaxUID present`, kept, Unknown},
		{`not (SpecificCharacterSet == "ISO_IR 100")`, kept, Unknown},
	} {
		for _, strict := range []bool{false, true} {
			if r, err := Eval(mustParse(t, c.cond), Input{Dataset: c.ds, Strict: strict}); err != nil || r.Truth != c.want {
				t.Errorf("%s, strict %v: %v (%v), want %v", c.cond, strict, r.Truth, err, c.want)
			}
		}
	}
}

// TestPresentOfAValueTooLongToCompare guards that "present" is answered for
// a value longer than a comparison reads, such as a maker's private header,
// where a comparison of it is refused.
func TestPresentOfAValueTooLongToCompare(t *testing.T) {
	ds := readRaw(t, explicitLittle, rawElement(0x00290010, "LO", "SIEMENS CSA HEADER"), rawElement(0x00291010, "OB", strings.Repeat("\x01", 3000)),
		rawElement(0x00081030, "LO", strings.Repeat("a", 3000)))
	for _, strict := range []bool{false, true} {
		for _, cond := range []string{`(0029,"SIEMENS CSA HEADER",10) present`, `StudyDescription present`} {
			if r, err := Eval(mustParse(t, cond), Input{Dataset: ds, Strict: strict}); err != nil || r.Truth != True {
				t.Errorf("%s, strict %v: %v (%v), want it to hold", cond, strict, r.Truth, err)
			}
		}
		if _, err := Eval(mustParse(t, `StudyDescription = "a"`), Input{Dataset: ds, Strict: strict}); err == nil {
			t.Errorf("a comparison with 3000 bytes is answered, strict %v", strict)
		}
	}
}
