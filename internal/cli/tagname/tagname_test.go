// SPDX-License-Identifier: Apache-2.0

package tagname

import (
	"testing"

	"github.com/amrshadid/go-dicom/tag"
)

// TestOfNamesStandardAndPrivateElements guards the names a header is read
// by: a standard element by its PS3.6 name and keyword; a creator element as
// Private Creator; a private data element from the private dictionary under
// the creator that reserved its block, whichever block the file used; one the
// dictionary does not know as "private" with its creator, or bare when the
// header holds no creator for it.
func TestOfNamesStandardAndPrivateElements(t *testing.T) {
	header := map[string]string{
		"00290011": "SIEMENS CSA HEADER ",
		"00430010": "ACME LAB",
	}
	creator := func(k string) string { return header[k] }
	for _, c := range []struct {
		tag           tag.Tag
		name, keyword string
	}{
		{tag.New(0x0010, 0x0020), "Patient ID", "PatientID"},
		{tag.New(0x0008, 0x103E), "Series Description", "SeriesDescription"},
		{tag.New(0x0029, 0x0011), "Private Creator", "PrivateCreator"},
		{tag.New(0x0029, 0x1110), "CSA Image Header Info", "CSAImageHeaderInfo"},
		{tag.New(0x0029, 0x1199), "private (SIEMENS CSA HEADER)", None},
		{tag.New(0x0043, 0x1001), "private (ACME LAB)", None},
		{tag.New(0x0045, 0x1001), "private", None},
	} {
		name, keyword := Of(c.tag, creator)
		if name != c.name || keyword != c.keyword {
			t.Errorf("Of(%s) = %q, %q; want %q, %q", c.tag, name, keyword, c.name, c.keyword)
		}
	}
}
