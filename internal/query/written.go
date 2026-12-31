// SPDX-License-Identifier: Apache-2.0

package query

import (
	"strings"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"
)

// tagTransferSyntax is Transfer Syntax UID (0002,0010).
const tagTransferSyntax = tag.Tag(0x00020010)

// FileMeta reports whether the field is one of the file meta information
// (group 0002, PS3.10 7.1), which no data set holds: a condition reads the
// Transfer Syntax UID of it alone.
func FileMeta(f Field) bool {
	return f.Catalog == "" && len(f.Path) == 1 && f.Path[0].Creator == "" && f.Path[0].Tag>>16 == 0x0002
}

// TransferSyntax reports whether the field is Transfer Syntax UID (0002,0010).
func TransferSyntax(f Field) bool {
	return FileMeta(f) && tag.Tag(f.Path[0].Tag) == tagTransferSyntax
}

// ofTheFile reports whether the field says how the file was written, which the
// library keeps beside the data set and not in it: the transfer syntax, and
// Specific Character Set (0008,0005), which a data set decoded into UTF-8
// always gives as ISO_IR 192.
func ofTheFile(f Field) bool {
	if f.Catalog != "" || len(f.Path) == 0 {
		return false
	}
	last := f.Path[len(f.Path)-1]
	return TransferSyntax(f) || last.Creator == "" && tag.Tag(last.Tag) == tagCharacterSet
}

// Read returns the values of a DICOM field that are not empty, as a condition
// evaluated over s reads them: none for a value that cannot be read.
func (s Input) Read(f Field) []string {
	if s.Dataset == nil || f.Catalog != "" || len(f.Path) == 0 {
		return nil
	}
	r := reading{f: f, bigEndian: s.BigEndian, file: true}
	if err := r.collect(s.Dataset, f.Path, nil); err != nil {
		return nil
	}
	return r.values
}

// asWritten gives the values of a field ofTheFile as the file declared them,
// and false when the field is another, or ds was not read from a file.
func (r *reading) asWritten(ds *dataset.Dataset) ([]string, bool) {
	if !r.file || !ofTheFile(r.f) {
		return nil, false
	}
	src, ok := ds.SourceEncoding()
	switch {
	case !ok:
		return nil, false
	case !TransferSyntax(r.f):
		return src.CharacterSet, true
	case src.TransferSyntaxUID == "":
		return nil, false
	}
	return []string{src.TransferSyntaxUID}, true
}

// holds reports whether the element holds a value for certain, whatever it is:
// what "present" and "absent" ask, which a value too long to compare, or of a
// VR that is no text and no number (OB, OW), answers as well as any. False
// leaves the answer to the values read.
func holds(elem *dataelem.DataElement, s Step) bool {
	b, ok := elem.Bytes()
	if !ok {
		return true // Left in the file for its length.
	}
	if len(b) == 0 {
		return false
	}
	vr := vrOf(elem, s)
	switch {
	case splitVRs[vr] || textVRs[vr]:
		return len(b) > MaxReadLength && strings.Trim(string(b), " \x00\\=") != ""
	case vr == "UN" || vr == "":
		return strings.Trim(string(b), " \x00") != ""
	}
	return true
}
