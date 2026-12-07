// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"bytes"
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/master"
)

// TestMaskedKeyAnswersAHeldOriginalUIDAsOneNotHeld guards every DICOMweb
// route that takes a Study, Series or SOP Instance UID from the caller: for
// a masked key, the UIDs of a study archived as received (the sender's
// values, which a masked key must not learn) are answered with the same
// status and the same body as UIDs the tenant never held, so no guessed
// original UID can be confirmed. The plain reader is still answered the
// study.
func TestMaskedKeyAnswersAHeldOriginalUIDAsOneNotHeld(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	a := receiveArchive(t, f, [][]byte{corpusFile(t, "ct5n-2062.dcm")})
	a.settle(t)
	path := a.seriesList(t)[0]
	sess, err := a.p.CatalogStudy(context.Background(), path.Patient, path.Study)
	if err != nil {
		t.Fatal(err)
	}
	sc, err := a.p.CatalogSeries(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	held := a.held(t, path)
	if len(held) == 0 || !held[0].Profile.IsZero() || !sess.AsReceived {
		t.Fatal("the test needs a study archived as received")
	}
	sop := held[0].SOPInstanceUID
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	web := serveWeb(t, f.env)
	const (
		noStudy  = "1.2.826.0.1.3680043.2.1125.999999991"
		noSeries = "1.2.826.0.1.3680043.2.1125.999999992"
		noSOP    = "1.2.826.0.1.3680043.2.1125.999999993"
	)
	// Each route is written with {study}, {series} and {sop}.
	routes := []struct {
		route string
		// plain is the status the plain reader is answered; 0 for any but 404.
		plain int
		// accept is the Accept header the route needs; empty for DICOM JSON.
		accept string
	}{
		{"studies?StudyInstanceUID={study}", http.StatusOK, ""},
		{"series?StudyInstanceUID={study}", http.StatusOK, ""},
		{"instances?StudyInstanceUID={study}", http.StatusOK, ""},
		{"series?SeriesInstanceUID={series}", http.StatusOK, ""},
		{"instances?SeriesInstanceUID={series}", http.StatusOK, ""},
		{"instances?SOPInstanceUID={sop}", http.StatusOK, ""},
		{"studies/{study}/series", http.StatusOK, ""},
		{"studies/{study}/series?includefield=all", http.StatusOK, ""},
		{"studies/{study}/series?Modality=CT", http.StatusOK, ""},
		{"studies/{study}/series?SeriesInstanceUID={series}", http.StatusOK, ""},
		{"studies/{study}/instances", http.StatusOK, ""},
		{"studies/{study}/series/{series}/instances", http.StatusOK, ""},
		{"studies/{study}/series/{series}/instances?SOPInstanceUID={sop}", http.StatusOK, ""},
		{"studies/{study}", http.StatusOK, "multipart/related; type=\"application/dicom\""},
		{"studies/{study}/series/{series}", http.StatusOK, "multipart/related; type=\"application/dicom\""},
		{"studies/{study}/series/{series}/instances/{sop}", http.StatusOK, "multipart/related; type=\"application/dicom\""},
		{"studies/{study}/metadata", http.StatusOK, ""},
		{"studies/{study}/series/{series}/metadata", http.StatusOK, ""},
		{"studies/{study}/series/{series}/instances/{sop}/metadata", http.StatusOK, ""},
		{"studies/{study}/rendered", 0, "image/jpeg"},
		{"studies/{study}/thumbnail", 0, "image/jpeg"},
		{"studies/{study}/series/{series}/rendered", 0, "image/jpeg"},
		{"studies/{study}/series/{series}/thumbnail", 0, "image/jpeg"},
		{"studies/{study}/series/{series}/instances/{sop}/rendered", 0, "image/jpeg"},
		{"studies/{study}/series/{series}/instances/{sop}/thumbnail", 0, "image/jpeg"},
		{"studies/{study}/series/{series}/instances/{sop}/frames/1", 0, "multipart/related; type=\"application/octet-stream\""},
		{"studies/{study}/series/{series}/instances/{sop}/frames/1/rendered", 0, "image/jpeg"},
		{"studies/{study}/series/{series}/instances/{sop}/bulkdata", 0, "multipart/related; type=\"application/octet-stream\""},
	}
	fill := func(route, study, series, sop string) string {
		return strings.NewReplacer("{study}", study, "{series}", series, "{sop}", sop).Replace(route)
	}
	// The real UIDs are put back to a placeholder in a body, so a body that
	// names the UID asked is compared with one that names the other.
	normal := func(b []byte) string {
		return strings.NewReplacer(sess.StudyUID, "UID", sc.SeriesUID, "UID", sop, "UID", noStudy, "UID", noSeries, "UID", noSOP, "UID").Replace(string(b))
	}
	for _, r := range routes {
		accept := r.accept
		if accept == "" {
			accept = "application/dicom+json"
		}
		held := web.get(t, http.MethodGet, webPath(fill(r.route, sess.StudyUID, sc.SeriesUID, sop)), masked, "Accept", accept)
		absent := web.get(t, http.MethodGet, webPath(fill(r.route, noStudy, noSeries, noSOP)), masked, "Accept", accept)
		if held.status != absent.status || normal(held.body) != normal(absent.body) {
			t.Errorf("%s, masked: a held original UID is answered %d %q, a UID not held %d %q", r.route, held.status, clipBody(held.body), absent.status, clipBody(absent.body))
		}
		if held.status == http.StatusOK {
			for _, u := range []string{sess.StudyUID, sc.SeriesUID, sop} {
				if bytes.Contains(held.body, []byte(u)) {
					t.Errorf("%s, masked: the answer holds the original UID %s", r.route, u)
				}
			}
		}
		plain := web.get(t, http.MethodGet, webPath(fill(r.route, sess.StudyUID, sc.SeriesUID, sop)), f.lab1Reader, "Accept", accept)
		if r.plain != 0 && plain.status != r.plain || r.plain == 0 && plain.status == http.StatusNotFound {
			t.Errorf("%s, plain reader: %d %q, want %d", r.route, plain.status, clipBody(plain.body), r.plain)
		}
	}
}
