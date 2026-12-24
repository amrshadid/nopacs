// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/amrshadid/go-dicom/anonymize"
	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/sequence"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/deid/profile"
)

// TightenDefacingRecord is the cause of a hold of a file whose record says
// its face was removed (PS3.15 E.3.2) when the defacing method its series'
// catalog record names is not known, or is not one the file records: a
// rewrite would drop that record or write another.
const TightenDefacingRecord = "rerun_defacing_record"

// The elements of the record of de-identification a re-run keeps (PS3.15
// E.1.1) and of the codes in it (PS3.3 8.8).
const (
	methodTag      = 0x00120063
	methodCodesTag = 0x00120064
	codeValueTag   = 0x00080100
	codeSchemeTag  = 0x00080102
	codeMeaningTag = 0x00080104
)

// archivedRecord is what an archived file's record of its de-identification
// says was done to it besides the header rules of the version that made it:
// work a rewrite of the header leaves in the file, and so must still
// record.
type archivedRecord struct {
	// defaced: the Clean Recognizable Visual Features Option's code
	// (113102, PS3.15 E.3.2), which defacing adds (engine.RecordDefacing).
	defaced bool
	// cleanPixels: the Clean Pixel Data Option's code (113101, PS3.15
	// E.3.1), which a fill by a pixel rule's rectangles records.
	cleanPixels bool
	// detected: the detector's note that it filled what it found
	// (anonymize.AutomaticRedactionNote).
	detected bool
	// burnedInNO: Burned In Annotation (0028,0301) is NO.
	burnedInNO bool
	// values are the values of De-identification Method (0012,0063).
	values []string
}

// archivedRecordOf reads ds's record before a rewrite changes it.
func archivedRecordOf(ds *dataset.Dataset) archivedRecord {
	codes := methodCodes(ds)
	has := func(c anonymize.MethodCode) bool {
		return slices.ContainsFunc(codes, func(x anonymize.MethodCode) bool { return x.Value == c.Value })
	}
	r := archivedRecord{values: methodValues(ds)}
	r.defaced = has(anonymize.MethodCleanRecognizableVisualFeatures.Code())
	r.cleanPixels = has(profile.CleanPixelDataCode())
	r.detected = slices.Contains(r.values, anonymize.AutomaticRedactionNote)
	r.burnedInNO = strings.EqualFold(dsUID(ds, tag.Tag(burnedInTag)), "NO")
	return r
}

// pixelsWorked reports whether ds's record says a pixel rule worked on its
// pixels when it was archived (a fill by rectangles, or by the detector), or
// cannot say: Float or Double Float Pixel Data beside the image, whose fill
// records no code (PS3.3 C.7.6.24).
func pixelsWorked(ds *dataset.Dataset) bool {
	r := archivedRecordOf(ds)
	_, f := ds.Get(tag.New(0x7FE0, 0x0008))
	_, d := ds.Get(tag.New(0x7FE0, 0x0009))
	return r.cleanPixels || r.detected || f || d
}

// keepArchivedRecord keeps in ds, a rewrite whose record of de-identification
// was just taken from the newer version's run, what was archived records
// of the work the rewrite leaves in the file, so the record still describes
// this instance (PS3.15 E.1.1):
//
//   - a face removed: the Clean Recognizable Visual Features code and the
//     defacing method's value, as engine.RecordDefacing adds them, the
//     method being the one the series' catalog record names
//     (TightenOptions.DefacingMethod), which must be one the file records;
//   - pixels filled when they are not filled again (refilled false): the
//     Clean Pixel Data code beside the newer version's codes, where a fill
//     puts it, and Burned In Annotation NO when it was NO; the detector's
//     note, after the codes' meanings, where a reception writes it
//     (PS3.15 E.3.1).
//
// Any other code is the newer version's own, so an option it no longer
// claims is not claimed. written is brought to what ds now holds, for the
// check after. It answers the cause of a hold, "" for none; an error is a
// cause that is not the file's.
func keepArchivedRecord(ctx context.Context, ds *dataset.Dataset, was archivedRecord, refilled bool, written *engine.Written, o TightenOptions,
	seriesUID string) (string, error) {
	if !refilled && (was.cleanPixels || was.detected) {
		if err := keepPixelRecord(ds, was, written); err != nil {
			return "unwritable", nil
		}
	}
	if !was.defaced {
		return "", nil
	}
	if o.DefacingMethod == nil {
		return TightenDefacingRecord, nil
	}
	method, err := o.DefacingMethod(ctx, seriesUID)
	if err != nil {
		return "", err
	}
	if method == "" || !slices.Contains(was.values, method) {
		return TightenDefacingRecord, nil
	}
	if err := engine.RecordDefacing(ds, method, written); err != nil {
		return "unwritable", nil
	}
	return "", nil
}

// keepPixelRecord writes into ds the newer version's codes with the Clean
// Pixel Data code where a fill puts it (after the Basic Profile's, or first),
// the values of De-identification Method with that code's meaning and the
// detector's note, and Burned In Annotation NO, as keepArchivedRecord says.
func keepPixelRecord(ds *dataset.Dataset, was archivedRecord, written *engine.Written) error {
	codes := methodCodes(ds)
	values := methodValues(ds)
	_, meanings, err := recordCodes(codes)
	if err != nil {
		return err
	}
	if len(values) < len(meanings) || !slices.Equal(values[:len(meanings)], meanings) {
		return errors.New("receive: the newer version's method record does not begin with its codes' meanings")
	}
	rest := slices.Clone(values[len(meanings):])
	clean := profile.CleanPixelDataCode()
	if was.cleanPixels && !slices.ContainsFunc(codes, func(c anonymize.MethodCode) bool { return c.Value == clean.Value }) {
		at := 0
		if len(codes) > 0 && codes[0].Value == anonymize.MethodBasicProfile.Code().Value {
			at = 1
		}
		codes = slices.Insert(slices.Clone(codes), at, clean)
	}
	if was.detected && !slices.Contains(rest, anonymize.AutomaticRedactionNote) {
		rest = append([]string{anonymize.AutomaticRedactionNote}, rest...)
	}
	seq, meanings, err := recordCodes(codes)
	if err != nil {
		return err
	}
	if seq != nil {
		ds.Remove(tag.Tag(methodCodesTag))
		if err := ds.Add(seq); err != nil {
			return err
		}
	}
	all := append(meanings, rest...)
	if len(all) > 0 {
		ds.Remove(tag.Tag(methodTag))
		if err := ds.Add(dataelem.NewDataElement(tag.Tag(methodTag), dataelem.LO, strings.Join(all, `\`))); err != nil {
			return err
		}
	}
	if was.cleanPixels && was.burnedInNO {
		ds.Remove(tag.Tag(burnedInTag))
		if err := ds.Add(dataelem.NewDataElement(tag.Tag(burnedInTag), dataelem.CS, "NO")); err != nil {
			return err
		}
	}
	written.Method = strings.Join(all, `\`)
	written.MethodCodes = methodCodes(ds)
	return nil
}

// recordCodes has the DICOM library write codes as De-identification
// Method Code Sequence (anonymize.RecordDeidentificationMethod, its one
// writer of it) and returns the sequence and the codes' meanings it writes
// in De-identification Method; nil and none for no codes.
func recordCodes(codes []anonymize.MethodCode) (*dataelem.DataElement, []string, error) {
	if len(codes) == 0 {
		return nil, nil, nil
	}
	scratch := dataset.NewDataset()
	if err := anonymize.RecordDeidentificationMethod(scratch, codes, anonymize.MethodRecord{IdentityRemoved: true}); err != nil {
		return nil, nil, err
	}
	seq, ok := scratch.Get(tag.Tag(methodCodesTag))
	if !ok {
		return nil, nil, errors.New("receive: the DICOM library wrote no de-identification method code sequence")
	}
	return seq, methodValues(scratch), nil
}

// methodCodes reads the codes of ds's De-identification Method Code
// Sequence, in order; none when it has none.
func methodCodes(ds *dataset.Dataset) []anonymize.MethodCode {
	e, ok := ds.Get(tag.Tag(methodCodesTag))
	if !ok {
		return nil
	}
	items, _ := e.GetValue().(*sequence.Sequence)
	if items == nil {
		return nil
	}
	var out []anonymize.MethodCode
	for i := range items.Length() {
		it, err := items.Get(i)
		if err != nil {
			continue
		}
		if item, ok := it.(*dataset.Dataset); ok {
			out = append(out, anonymize.MethodCode{Value: dsUID(item, tag.Tag(codeValueTag)), Scheme: dsUID(item, tag.Tag(codeSchemeTag)),
				Meaning: dsUID(item, tag.Tag(codeMeaningTag))})
		}
	}
	return out
}

// methodValues reads the values of ds's De-identification Method; none
// when it has none.
func methodValues(ds *dataset.Dataset) []string {
	v := strings.TrimRight(dsUID(ds, tag.Tag(methodTag)), "\x00 ")
	if v == "" {
		return nil
	}
	return strings.Split(v, `\`)
}
