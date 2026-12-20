// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/anonymize"
	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"
)

// TestRecordDefacingAddsToTheRecord guards the record of defacing in a data
// set a profile de-identified: the defacing method is added to the values
// of De-identification Method after the profile's, the Clean Recognizable
// Visual Features code (113102) to the code sequence after the profile's
// codes, each once however often the step runs, the check's record is
// brought to what the data set holds, and Patient Identity Removed and
// Burned In Annotation are left as they were. A method that is not one LO
// value is refused. Without RecordDefacing no file says its face was
// removed.
func TestRecordDefacingAddsToTheRecord(t *testing.T) {
	ds := dataset.NewDataset()
	if err := anonymize.RecordDeidentificationMethod(ds, []anonymize.MethodCode{anonymize.MethodBasicProfile.Code()},
		anonymize.MethodRecord{}); err != nil {
		t.Fatal(err)
	}
	for _, e := range []*dataelem.DataElement{
		dataelem.NewDataElement(tag.Tag(tagDeidMethod), dataelem.LO, "Basic Profile"),
		dataelem.NewDataElement(tag.New(0x0012, 0x0062), dataelem.CS, "YES"),
		dataelem.NewDataElement(tag.New(0x0028, 0x0301), dataelem.CS, "NO"),
	} {
		if tg, ok := e.Tag(); ok {
			ds.Remove(tg)
		}
		if err := ds.Add(e); err != nil {
			t.Fatal(err)
		}
	}
	const method = "NoPACs 0.2.0 defacing, MNI ICBM152 2009c"
	var written Written
	for range 2 {
		if err := RecordDefacing(ds, method, &written); err != nil {
			t.Fatal(err)
		}
	}
	got, _ := elementText(ds, tag.Tag(tagDeidMethod))
	if got = strings.TrimRight(got, "\x00 "); got != `Basic Profile\`+method {
		t.Errorf("De-identification Method is %q", got)
	}
	if written.Method != got {
		t.Errorf("the check's record names %q, the data set %q", written.Method, got)
	}
	var values []string
	for _, c := range readCodes(ds) {
		values = append(values, c.Value)
	}
	if strings.Join(values, " ") != "113100 113102" {
		t.Errorf("the method codes are %v, want the profile's then 113102, once each", values)
	}
	if len(written.MethodCodes) != 2 {
		t.Errorf("the check's record holds %d codes, want 2", len(written.MethodCodes))
	}
	for _, c := range []struct {
		t    tag.Tag
		want string
	}{{tag.New(0x0012, 0x0062), "YES"}, {tag.New(0x0028, 0x0301), "NO"}} {
		if v, _ := elementText(ds, c.t); strings.TrimRight(v, " ") != c.want {
			t.Errorf("%v is %q, want %q left as it was", c.t, v, c.want)
		}
	}
	for _, bad := range []string{"", `two\values`, strings.Repeat("x", 65)} {
		if err := RecordDefacing(dataset.NewDataset(), bad, nil); err == nil {
			t.Errorf("the method %q was taken", bad)
		}
	}
}

// TestDefacedReadsTheRecord guards the reading a masked key's pictures of a
// head are judged by: a data set is defaced only when its code sequence
// holds 113102, as RecordDefacing writes it; none, a nil one, and one a
// profile de-identified without defacing are not.
func TestDefacedReadsTheRecord(t *testing.T) {
	if Defaced(nil) || Defaced(dataset.NewDataset()) {
		t.Error("a data set with no record is read as defaced")
	}
	ds := dataset.NewDataset()
	if err := anonymize.RecordDeidentificationMethod(ds, []anonymize.MethodCode{anonymize.MethodBasicProfile.Code()},
		anonymize.MethodRecord{}); err != nil {
		t.Fatal(err)
	}
	if Defaced(ds) {
		t.Error("a data set de-identified without defacing is read as defaced")
	}
	if err := RecordDefacing(ds, "a defacing method", nil); err != nil {
		t.Fatal(err)
	}
	if !Defaced(ds) {
		t.Error("a data set RecordDefacing recorded is not read as defaced")
	}
}
