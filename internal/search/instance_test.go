// SPDX-License-Identifier: Apache-2.0

package search

import (
	"fmt"
	"strings"
	"testing"
)

// rowText writes an instance row as "keyword=value" for each attribute
// that holds one, numbers as Go prints them and texts joined by "\", so a
// test compares one string.
func rowText(r InstanceRow) string {
	var parts []string
	for _, a := range InstanceAttributes() {
		c, _ := r.Cell(a.Keyword)
		switch {
		case c.Number != nil:
			parts = append(parts, fmt.Sprintf("%s=%v", a.Keyword, *c.Number))
		case len(c.Texts) > 0:
			parts = append(parts, a.Keyword+"="+strings.Join(c.Texts, `\`))
		}
	}
	return strings.Join(parts, " ")
}

// instanceDataset is the DICOM JSON (PS3.18 F.2) of an instance with a
// value of each instance attribute, an empty Image Type value between two
// others, and attributes of other levels the row does not hold.
const instanceDataset = `{
	"00080008": {"vr": "CS", "Value": ["DERIVED", "", "LOCALIZER"]},
	"00080016": {"vr": "UI", "Value": ["1.2.840.10008.5.1.4.1.1.4"]},
	"00080018": {"vr": "UI", "Value": ["1.2.3.4"]},
	"00080023": {"vr": "DA", "Value": ["20260102"]},
	"00080033": {"vr": "TM", "Value": ["101112"]},
	"00100010": {"vr": "PN", "Value": [{"Alphabetic": "Doe^Jane"}]},
	"00180086": {"vr": "IS", "Value": [2]},
	"00200012": {"vr": "IS", "Value": [5]},
	"00200013": {"vr": "IS", "Value": [17]},
	"00200100": {"vr": "IS", "Value": [3]},
	"00280008": {"vr": "IS", "Value": [4]}
}`

// TestExtractInstanceJSONReadsEachAttribute guards the instance row read
// from a line's data set: each attribute of the instance level takes its
// value (PS3.3 C.7.6.1, C.7.6.6, C.12.1), Image Type keeps every value in its
// place with the empty one kept between the others (PS3.5 6.4), and nothing
// of another level enters the row.
func TestExtractInstanceJSONReadsEachAttribute(t *testing.T) {
	got := rowText(ExtractInstanceJSON([]byte(instanceDataset)))
	want := `SOPClassUID=1.2.840.10008.5.1.4.1.1.4 InstanceNumber=17 AcquisitionNumber=5 ContentDate=20260102 ContentTime=101112 ` +
		`NumberOfFrames=4 EchoNumbers=2 TemporalPositionIdentifier=3 ImageType=DERIVED\\LOCALIZER`
	if got != want {
		t.Fatalf("row\n%s\nwant\n%s", got, want)
	}
	if strings.Contains(fmt.Sprint(ExtractInstanceJSON([]byte(instanceDataset))), "Doe") {
		t.Fatal("the row holds the patient's name, an attribute of another level")
	}
}

// TestExtractInstanceJSONOfNoDatasetIsEmpty guards an instance whose line
// holds no data set, or one that cannot be read: its row holds no value,
// so the catalog's columns alone are written for it and no value is taken
// from another instance.
func TestExtractInstanceJSONOfNoDatasetIsEmpty(t *testing.T) {
	for name, js := range map[string]string{"empty": "", "null": "null", "not JSON": "{", "an array": "[1]"} {
		if r := ExtractInstanceJSON([]byte(js)); rowText(r) != "" {
			t.Errorf("%s: row %q, want none", name, rowText(r))
		}
	}
}

// TestExtractInstanceLineReadsTheDatasetMember guards the row read from a
// whole metadata line: its "dataset" member is the data set read, and a line
// whose data set was omitted (null or missing) gives a row without values.
func TestExtractInstanceLineReadsTheDatasetMember(t *testing.T) {
	line := `{"sop_instance_uid":"1.2.3.4","dataset":` + instanceDataset + `}`
	if got, want := rowText(ExtractInstanceLine([]byte(line))), rowText(ExtractInstanceJSON([]byte(instanceDataset))); got != want || got == "" {
		t.Fatalf("line row %q, want %q", got, want)
	}
	for name, l := range map[string]string{
		"omitted":  `{"sop_instance_uid":"1.2.3.4","dataset":null,"dataset_omitted":true}`,
		"missing":  `{"sop_instance_uid":"1.2.3.4"}`,
		"empty":    ``,
		"not JSON": `{"dataset":`,
	} {
		if r := ExtractInstanceLine([]byte(l)); rowText(r) != "" {
			t.Errorf("%s: row %q, want none", name, rowText(r))
		}
	}
}

// TestInstanceColumnNames guards the column names of the instance table,
// which its migration fixes: a run of capitals keeps together as one word
// ("SOPClassUID" is "sop_class_uid"), and every series column keeps the name
// its migration gave it under the earlier rule, an underscore before each
// capital that follows anything but a capital.
func TestInstanceColumnNames(t *testing.T) {
	var got []string
	for _, a := range InstanceAttributes() {
		got = append(got, a.Column())
	}
	want := "sop_class_uid instance_number acquisition_number content_date content_time number_of_frames echo_numbers temporal_position_identifier image_type"
	if strings.Join(got, " ") != want {
		t.Fatalf("columns %v, want %s", got, want)
	}
	earlier := func(k string) string {
		var b strings.Builder
		for i := 0; i < len(k); i++ {
			c := k[i]
			if 'A' <= c && c <= 'Z' {
				if i > 0 && (k[i-1] < 'A' || k[i-1] > 'Z') {
					b.WriteByte('_')
				}
				c += 'a' - 'A'
			}
			b.WriteByte(c)
		}
		return b.String()
	}
	for _, a := range Attributes() {
		if a.Column() != earlier(a.Keyword) {
			t.Errorf("series column of %s is %s, its migration named it %s", a.Keyword, a.Column(), earlier(a.Keyword))
		}
	}
}

// BenchmarkExtractInstanceJSON measures the instance row read at archive
// from each line's data set, on the reception's hot path: a small header,
// and one of about 200 KiB (a long private text beside the attributes
// read), whose members the row never decodes.
func BenchmarkExtractInstanceJSON(b *testing.B) {
	large := strings.Replace(instanceDataset, `"00080008"`,
		`"00291010": {"vr": "LT", "Value": ["`+strings.Repeat("x", 200<<10)+`"]}, "00080008"`, 1)
	for name, js := range map[string]string{"small": instanceDataset, "200KiB": large} {
		b.Run(name, func(b *testing.B) {
			b.SetBytes(int64(len(js)))
			for b.Loop() {
				if len(ExtractInstanceJSON([]byte(js)).Cells) == 0 {
					b.Fatal("no row")
				}
			}
		})
	}
}

// TestInstanceArgsFollowTheUpsert guards the arguments of one instance's
// row against its statement: as many as the statement has places for one
// row, the UID's place after the series', and a text cut to the bound of its
// column.
func TestInstanceArgsFollowTheUpsert(t *testing.T) {
	r := ExtractInstanceJSON([]byte(instanceDataset))
	args := InstanceArgs(7, "1.2.3.4", r)
	if n := strings.Count(InstanceUpsertSQL(1), "?"); n != len(args) {
		t.Fatalf("%d arguments for %d places", len(args), n)
	}
	if n := strings.Count(InstanceUpsertSQL(3), "?"); n != 3*len(args) {
		t.Fatalf("%d places for three rows of %d", n, len(args))
	}
	if args[0] != int64(7) || args[1] != "1.2.3.4" || args[2] != "1.2.840.10008.5.1.4.1.1.4" {
		t.Fatalf("arguments %v", args)
	}
	vals := InstanceValues(r)
	if len(vals) != 2 || vals[0].Text != "DERIVED" || vals[0].Place != 0 || vals[1].Text != "LOCALIZER" || vals[1].Place != 2 {
		t.Fatalf("values %+v, want DERIVED at 0 and LOCALIZER at 2", vals)
	}
}
