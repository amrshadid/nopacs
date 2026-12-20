// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/core/settings"
)

// TestDICOMwebAnswersStudyAndSeriesOfAHeaderPastTheLineBound guards the
// studies and series whose first instance's data set is longer than a
// metadata file's line keeps (1 MiB): a search answers Patient's Name, Study
// Time and Patient's Birth Date read from the instance's file, as it does for
// a series with a short header. When that file cannot answer, its header past
// receiver.header-limit or the file gone, the search still answers 200 with
// what the search tables hold, Patient's Name and Study Time among it, and
// the list is not refused for one series.
func TestDICOMwebAnswersStudyAndSeriesOfAHeaderPastTheLineBound(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	a := receiveArchive(t, f, [][]byte{hugeHeader(t, 30000, '5')})
	s := serveWeb(t, f.env)
	check := func(when string, attributes map[string]string) {
		t.Helper()
		for _, path := range []string{"studies", "series?includefield=PatientName,StudyTime,PatientSex"} {
			got := results(t, s.get(t, http.MethodGet, webPath(path), f.lab1Reader))
			if len(got) != 1 {
				t.Fatalf("%s: %s: %d results, want one", when, path, len(got))
			}
			for key, want := range attributes {
				if v := value(got[0], key); v != want {
					t.Errorf("%s: %s: %s is %q, want %q", when, path, key, v, want)
				}
			}
		}
	}
	// What pydicom reads from the corpus file.
	want := map[string]string{"00100010": "CompressedSamples^MR1", "00080030": "185059", "00100040": "F"}
	check("read from the file", want)

	f.setSetting(installation(), settings.ReceiverHeaderLimit, "1MiB")
	check("a header past the limit", want)

	f.setSetting(installation(), settings.ReceiverHeaderLimit, "256MiB")
	held := a.held(t, a.seriesList(t)[0])
	if err := os.Remove(filepath.Join(f.root, "lab1", "mri", filepath.FromSlash(held[0].Key))); err != nil {
		t.Fatal(err)
	}
	check("the file gone", want)
}

// TestExplainRouteOfAHeaderPastTheLineBound guards an explanation over an
// archived instance whose data set its series' metadata file omitted for its
// length: the rules are evaluated over the header its file holds, where the
// answer was data loss although nothing was lost.
func TestExplainRouteOfAHeaderPastTheLineBound(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	a := routedArchive(t, f)
	long := hugeHeader(t, 17000, '5')
	a.send(t, "scanner1", long)
	for _, p := range a.seriesList(t) {
		if held := a.held(t, p); held[0].SOPInstanceUID != uidOf(t, long) {
			continue
		}
		res := mustCall[*v1.ExplainRouteResponse](t, "explain", call(f.as(f.lab1Operator).routes.ExplainRoute, &v1.ExplainRouteRequest{
			Tenant: "lab1", Receiver: "scanner1", ShowValues: true, Source: &v1.ExplainRouteRequest_Instance{Instance: &v1.RouteInstance{
				PatientLabel: p.Patient, StudyLabel: p.Study, SeriesLabel: p.Series}}}))
		if got := res.GetRules()[0].GetDecidedBy().GetValues(); len(got) != 1 || got[0] != "MR" {
			t.Errorf("the first rule was decided by the Modality %q, want MR", got)
		}
		return
	}
	t.Fatal("the archive holds no series of the long header")
}
