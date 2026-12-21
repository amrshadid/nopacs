// SPDX-License-Identifier: Apache-2.0

package naming_test

import (
	"slices"
	"testing"

	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/deid/profile"
)

// identifies is the server's judge of an attribute: PS3.15 Table E.1-1 as
// the DICOM library holds it.
func identifies(t naming.Tag) bool { return profile.Identifies(uint32(t)) }

// TestIdentifyingListsWhatTheBasicProfileRemoves guards the list a receiver
// that archives as received is warned of: a plain placeholder of an
// attribute the Basic Profile removes, empties or replaces (Patient ID,
// Patient's Name, Accession Number, a birth date cut to its year, a part of
// Patient Comments, a private attribute) is listed, each once; a hashed one,
// an attribute the table does not name (Series Number, Modality), a counter
// and a part an import's path gives are not.
func TestIdentifyingListsWhatTheBasicProfileRemoves(t *testing.T) {
	for _, c := range []struct {
		name  string
		spec  naming.Spec
		given []string
		want  []string
	}{
		{"plain identifiers", naming.Spec{Patient: "sub-{PatientID}_{PatientName:clean}", Study: "{AccessionNumber}", Series: "{PatientID}-{SeriesNumber}"},
			nil, []string{"PatientID", "PatientName", "AccessionNumber"}},
		{"hashed and harmless", naming.Spec{Patient: "sub-{#PatientID}", Study: "{Modality}_{@visit}", Series: "{SeriesNumber}"}, nil, nil},
		{"a filtered date", naming.Spec{Patient: "{#PatientID}_{PatientBirthDate:yyyy}", Study: "{#StudyInstanceUID}", Series: "{#SeriesInstanceUID}"},
			nil, []string{"PatientBirthDate"}},
		{"an extractor's part", naming.Spec{Patient: "{subject:clean}", Study: "{#StudyInstanceUID}", Series: "{#SeriesInstanceUID}",
			Extractors: []naming.Extractor{{Attribute: "PatientComments", Pattern: `(?P<subject>[^^]+)\^.*`}}}, nil, []string{"subject of PatientComments"}},
		{"a private attribute", naming.Spec{Patient: "{#PatientID}", Study: "{(0009,1001)}", Series: "{#SeriesInstanceUID}"}, nil, []string{"(0009,1001)"}},
		{"a path's part", naming.Spec{Patient: "{project}", Study: "{#StudyInstanceUID}", Series: "{Modality}"}, []string{"project"}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, err := naming.ParseWithParts(c.spec, c.given)
			if err != nil {
				t.Fatal(err)
			}
			if got := r.Identifying(identifies); !slices.Equal(got, c.want) {
				t.Errorf("listed %q, want %q", got, c.want)
			}
		})
	}
}
