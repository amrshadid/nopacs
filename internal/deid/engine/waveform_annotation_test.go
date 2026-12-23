// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"bytes"
	"testing"

	dcodes "github.com/amrshadid/go-dicom/codes"
	"github.com/amrshadid/go-dicom/waveforms"

	"github.com/amrshadid/nopacs/internal/deid/profile"
)

// annotationNote is the text of the waveform annotation of the tests.
const annotationNote = "recorded for Jane Doe on ward 7"

// ecgWithAnnotation is a 12-lead ECG waveform instance made by the DICOM
// library, whose Waveform Annotation Sequence (0040,B020) holds a note,
// de-identified over the bases given; it returns the file written.
func ecgWithAnnotation(t testing.TB, bases ...string) []byte {
	t.Helper()
	ds := build(t, el{tSOPClass, "UI", "1.2.840.10008.5.1.4.1.1.9.1.1"}, el{tSOPInstance, "UI", "1.2.3.4.5"},
		el{tPatientID, "LO", "PAT001"})
	group := &waveforms.MultiplexGroup{
		Originality: "ORIGINAL", SamplingFrequency: 500, NumberOfSamples: 4,
		Format:   waveforms.SampleFormat{BitsAllocated: 16, Interpretation: "SS"},
		Channels: []waveforms.Channel{{Number: 1, Label: "I", Source: dcodes.Code{Value: "2:1", SchemeDesignator: "MDC", Meaning: "Lead I"}, BitsStored: 16}},
		Data:     []waveforms.Samples{waveforms.Int16Samples{1, 2, 3, 4}},
	}
	if err := ds.SetWaveforms([]*waveforms.MultiplexGroup{group}); err != nil {
		t.Fatal(err)
	}
	if err := ds.SetWaveformAnnotations([]waveforms.Annotation{{Text: annotationNote,
		ConceptName: &dcodes.Code{Value: "99NOTE", SchemeDesignator: "99LOCAL", Meaning: "Note"}, ReferencedChannels: [][2]int{{1, 1}}}}); err != nil {
		t.Fatal(err)
	}
	if !ds.Contains(tagOf(0x0040B020)) {
		t.Fatal("the instance holds no Waveform Annotation Sequence")
	}
	apply(t, reportEngine(t, bases), ds)
	return writeFile(t, ds)
}

// TestTheWaveformAnnotationSequenceTakesTheBasicProfilesAction guards
// PS3.15 Table E.1-1, which gives Waveform Annotation Sequence (0040,B020)
// X/D under the basic profile: a note in it, which can name anyone, leaves
// the file (the sequence is Type 3, so X), and Table E.3.4-1, which is
// about the content items of a report, does not judge it. Under Clean
// Structured Content the table says C: the sequence stays, its note's text
// is the basic profile's dummy.
func TestTheWaveformAnnotationSequenceTakesTheBasicProfilesAction(t *testing.T) {
	basic, option := profile.AnnexE("basic"), profile.AnnexE("clean-structured-content")
	written := ecgWithAnnotation(t, basic)
	for _, v := range []string{annotationNote, "Jane Doe", "99NOTE"} {
		if bytes.Contains(written, []byte(v)) {
			t.Errorf("%q is in the file written under the basic profile", v)
		}
	}
	written = ecgWithAnnotation(t, basic, option)
	if bytes.Contains(written, []byte(annotationNote)) || bytes.Contains(written, []byte("Jane Doe")) {
		t.Error("the note's text is in the file written under the option")
	}
	if !bytes.Contains(written, []byte("DUMMY")) {
		t.Error("the note's text is not the dummy under the option")
	}
}
