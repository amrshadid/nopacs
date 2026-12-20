// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/amrshadid/go-dicom/anonymize"
	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"
	"github.com/amrshadid/go-dicom/valuerep"
)

// RecordDefacing adds to ds's record of how it was de-identified (PS3.15
// E.1.1) that its face and ears were removed, after the profile's run wrote
// that record and before the file is archived: the PS3.16 CID 7050 code of
// the Clean Recognizable Visual Features Option (113102, PS3.15 E.3.2) is
// added to De-identification Method Code Sequence (0012,0064), through the
// DICOM library's one writer of it, and method, the defacing method and its
// version, to the values of De-identification Method (0012,0063). Whatever
// the data set held there stays; neither is added twice, so a step run again
// writes the same bytes. Patient Identity Removed (0012,0062) and Burned In
// Annotation (0028,0301) are left as they are: removing the face says
// nothing of the identifiers or of text burned into the pixels. Neither
// "anonymous" nor "unrecognizable" is written: no defacing makes a head
// impossible to recognize.
//
// written, when not nil, is the record the profile's run left for the check
// after (Record.Written): it is brought to what the data set now holds, so
// the check finds the record it expects.
func RecordDefacing(ds *dataset.Dataset, method string, written *Written) error {
	if ds == nil {
		return errors.New("engine: no data set to record defacing in")
	}
	if method == "" || len(method) > maxMethodLength || !isASCII(method) || strings.Contains(method, `\`) ||
		valuerep.ValidateValue("LO", method) != nil {
		return errors.New("engine: a defacing method is one value of De-identification Method")
	}
	codes := readCodes(ds)
	defaced := anonymize.MethodCleanRecognizableVisualFeatures.Code()
	if !slices.ContainsFunc(codes, func(c anonymize.MethodCode) bool { return c.Value == defaced.Value }) {
		codes = append(codes, defaced)
	}
	scratch := dataset.NewDataset()
	if err := anonymize.RecordDeidentificationMethod(scratch, codes, anonymize.MethodRecord{}); err != nil {
		return fmt.Errorf("engine: recording defacing: %w", err)
	}
	seq, ok := scratch.Get(tag.Tag(tagDeidMethodCodes))
	if !ok {
		return errors.New("engine: the DICOM library wrote no de-identification method code sequence")
	}
	ds.Remove(tag.Tag(tagDeidMethodCodes))
	if err := ds.Add(seq); err != nil {
		return fmt.Errorf("engine: recording defacing: %w", err)
	}
	var values []string
	if v, ok := elementText(ds, tag.Tag(tagDeidMethod)); ok {
		if v = strings.TrimRight(v, "\x00 "); v != "" {
			values = strings.Split(v, `\`)
		}
	}
	if !slices.Contains(values, method) {
		values = append(values, method)
	}
	value := strings.Join(values, `\`)
	ds.Remove(tag.Tag(tagDeidMethod))
	if err := ds.Add(dataelem.NewDataElement(tag.Tag(tagDeidMethod), dataelem.LO, value)); err != nil {
		return fmt.Errorf("engine: recording defacing: %w", err)
	}
	if written != nil {
		written.Method = value
		written.MethodCodes = writtenCodes(seq)
	}
	return nil
}

// Defaced reports whether ds's record of how it was de-identified says its
// face and ears were removed: De-identification Method Code Sequence
// (0012,0064) holds the code of the Clean Recognizable Visual Features
// Option (113102, PS3.15 E.3.2), as RecordDefacing writes it.
func Defaced(ds *dataset.Dataset) bool {
	if ds == nil {
		return false
	}
	defaced := anonymize.MethodCleanRecognizableVisualFeatures.Code()
	return slices.ContainsFunc(readCodes(ds), func(c anonymize.MethodCode) bool { return c.Value == defaced.Value })
}

// readCodes returns the codes ds's De-identification Method Code Sequence
// holds, in order, as writtenCodes reads them; none when it holds none.
func readCodes(ds *dataset.Dataset) []anonymize.MethodCode {
	seq, ok := ds.Get(tag.Tag(tagDeidMethodCodes))
	if !ok {
		return nil
	}
	return slices.DeleteFunc(writtenCodes(seq), func(c anonymize.MethodCode) bool { return c.Value == "" })
}
