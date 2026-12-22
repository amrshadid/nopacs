// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/checkedread"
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

// TestThumbnailOfAHeaderPastTheLineBound guards the thumbnail of a series
// whose only instance has a data set longer than a metadata file's line keeps
// (1 MiB): its Rows, Columns and the other attributes that size the image are
// read from the instance's file, so it is drawn at every level, where its
// size was taken for none and no instance of the series could be drawn. The
// frame it holds is the one pydicom reads from the corpus file.
func TestThumbnailOfAHeaderPastTheLineBound(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	long := hugeHeader(t, 17000, '5')
	receiveArchive(t, f, [][]byte{long})
	web := serveWeb(t, f.env)
	u := uidsOfFile(t, long)
	for _, rest := range []string{"studies/" + u.studyUID + "/thumbnail", "studies/" + u.studyUID + "/series/" + u.seriesUID + "/thumbnail", instancePath(u) + "/thumbnail"} {
		decodedImage(t, web.get(t, http.MethodGet, webPath(rest), f.lab1Reader), "image/jpeg")
	}
}

// TestDICOMwebSearchesSeriesAndStudiesByAnInstanceKeyOfAHeaderPastTheLineBound
// guards a search of series or of studies that names an attribute only an
// instance holds (its SOP Class UID, its Instance Number)
// when the instance's data set is longer than a metadata file's line keeps:
// the series and the study are found by the values of the instance's own
// header, which its row holds, and one with another value is not. Before the
// instance rows held them, such a key was refused (400) or matched against
// the first line, which holds no data set.
func TestDICOMwebSearchesSeriesAndStudiesByAnInstanceKeyOfAHeaderPastTheLineBound(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	receiveArchive(t, f, [][]byte{hugeHeader(t, 30000, '5')})
	s := serveWeb(t, f.env)
	// The values pydicom reads from the corpus file the instance is made of.
	for _, c := range []struct {
		query string
		want  int
	}{
		{"SOPClassUID=1.2.840.10008.5.1.4.1.1.4", 1},
		{"SOPClassUID=1.2.840.10008.5.1.4.1.1.2", 0},
		{"InstanceNumber=1", 1},
		{"InstanceNumber=2", 0},
		{"SOPClassUID=1.2.840.10008.5.1.4.1.1.4&InstanceNumber=2", 0},
	} {
		for _, level := range []string{"studies", "series"} {
			resp := s.get(t, http.MethodGet, webPath(level+"?"+c.query), f.lab1Reader)
			if resp.status != http.StatusOK {
				t.Errorf("%s?%s: status %d (%s), want 200", level, c.query, resp.status, resp.body)
				continue
			}
			if got := results(t, resp); len(got) != c.want {
				t.Errorf("%s?%s: %d results, want %d", level, c.query, len(got), c.want)
			}
		}
	}
}

// TestRetrieveOfAHeaderPastTheLineBoundIsJudgedByItsDecodedSize guards the
// choice of how to answer a retrieve of an instance whose data set the
// series' metadata file omitted for its length: the decoded size of its
// pixels, read from its file, is what transcode.max-bytes judges, where the
// size was taken as zero and the conversion was tried. The file's header
// says 65,535 rows of 64 columns of 16 bits, 8.4 MB decoded, more than its
// 1.2 MB file and than the 4 MiB the server converts, so an instance asked
// in a syntax it is not stored in is refused as too large (PS3.18 10.4.1.1.1,
// 413) without a place among the transcodes, which are all held here.
func TestRetrieveOfAHeaderPastTheLineBoundIsJudgedByItsDecodedSize(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	file := hugeHeader(t, 17000, '5')
	rows := []byte{0x28, 0x00, 0x10, 0x00, 'U', 'S', 0x02, 0x00, 0x40, 0x00}
	if bytes.Count(file, rows) != 1 {
		t.Fatal("MR_small holds Rows other than once")
	}
	copy(file[bytes.Index(file, rows)+8:], []byte{0xFF, 0xFF})
	receiveArchive(t, f, [][]byte{file})
	slots := &checkedread.Slots{Decodes: func() (int64, int) { return 4 << 20, 1 }}
	web := serveWebWith(t, f.env, slots)
	// Every place among the transcodes is held: an instance the server
	// would try to convert is answered 503 after the wait, where one it
	// knows to be too large is refused without any place.
	api.SetWebDecodeWait(web.h, 50*time.Millisecond)
	give, err := slots.TakeDecode(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer give()
	got := web.get(t, http.MethodGet, webPath(instancePath(uidsOfFile(t, file))), f.lab1Reader,
		"Accept", `multipart/related; type="application/dicom"; transfer-syntax=1.2.840.10008.1.2`)
	if got.status != http.StatusRequestEntityTooLarge || !bytes.Contains(got.body, []byte("larger than the server converts")) {
		t.Errorf("status %d %s, want 413 saying the instances are larger than the server converts", got.status, clipBody(got.body))
	}
}
