// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"bytes"
	"net/http"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestDICOMwebAnswersNoNameOfADeletedInstance guards a search of studies and
// of series once the series' lowest instance is deleted: its line stays in
// the metadata file until the purge, and the Patient's Name answered is the
// next instance's, never the deleted one's.
func TestDICOMwebAnswersNoNameOfADeletedInstance(t *testing.T) {
	t.Parallel()
	const kept, removed = "CompressedSamples^MR1", "RemovedPersonName^MR1"
	f := newPlaceFixture(t)
	first := bytes.ReplaceAll(corpusFile(t, "MR_small.dcm"), []byte(kept), []byte(removed))
	a := receiveArchive(t, f, [][]byte{reUID(t, first, '1'), reUID(t, corpusFile(t, "MR_small.dcm"), '5')})
	a.settle(t)
	s := serveWeb(t, f.env)
	check := func(when, want string) {
		t.Helper()
		for _, path := range []string{"studies", "series?includefield=PatientName"} {
			got := results(t, s.get(t, http.MethodGet, webPath(path), f.lab1Reader))
			if len(got) != 1 {
				t.Fatalf("%s: %s: %d results, want one", when, path, len(got))
			}
			if v := value(got[0], "00100010"); v != want {
				t.Errorf("%s: %s answers the name %q, want %q", when, path, v, want)
			}
		}
	}
	check("both held", removed)

	p := a.seriesList(t)[0]
	target := &v1.CorrectionTarget{PatientLabel: p.Patient, StudyLabel: p.Study, SeriesLabel: p.Series, InstanceId: a.held(t, p)[0].SOPInstanceUID}
	prev := mustCall[*v1.DeleteResponse](t, "preview", deleteCall(target, "consent withdrawn", "", true)(f.as(f.lab1Admin)))
	mustCall[*v1.DeleteResponse](t, "delete", deleteCall(target, "consent withdrawn", prev.GetPreview().GetConfirm(), false)(f.as(f.lab1Admin)))
	check("the first deleted", kept)
}
