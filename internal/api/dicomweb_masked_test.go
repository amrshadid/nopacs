// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"bytes"
	"context"
	"net/http"
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/receive/header"
)

// TestMaskedKeyQIDOAnswersHoldNoOriginalValue guards every DICOMweb search
// (studies, series and instances, over the tenant, a study and a series) of
// an archive that keeps the files as received: a masked key is answered no
// UID of the files, whether or not the search names a value, and the plain
// reader is answered the search.
func TestMaskedKeyQIDOAnswersHoldNoOriginalValue(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	files := [][]byte{corpusFile(t, "ct5n-2062.dcm"), corpusFile(t, "ct5n-2392.dcm")}
	a := receiveArchive(t, f, files)
	a.settle(t)
	var originals []string
	for _, file := range files {
		h, err := header.Read(bytes.NewReader(file), int64(len(file)))
		if err != nil {
			t.Fatal(err)
		}
		for _, k := range []header.Attribute{header.StudyUID, header.SeriesUID, header.SOPInstanceUID} {
			u, _ := h.UID(k)
			if u == "" {
				t.Fatalf("the file holds no UID %v", k)
			}
			originals = append(originals, u)
		}
	}
	path := a.seriesList(t)[0]
	for _, in := range a.held(t, path) {
		if !in.Profile.IsZero() {
			t.Fatal("an instance was de-identified; the test needs them archived as received")
		}
	}
	sess, err := a.p.CatalogStudy(context.Background(), path.Patient, path.Study)
	if err != nil {
		t.Fatal(err)
	}
	sc, err := a.p.CatalogSeries(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	web := serveWeb(t, f.env)
	studyUID := "studies/" + sess.StudyUID
	seriesUID := studyUID + "/series/" + sc.SeriesUID
	for _, q := range []string{
		"studies", "studies?includefield=all", "series", "series?includefield=all", "instances", "instances?includefield=all",
		studyUID + "/series", studyUID + "/series?includefield=all", studyUID + "/instances", seriesUID + "/instances", seriesUID + "/instances?includefield=all",
		"studies?PatientID=" + path.Patient, "series?Modality=CT", "series?SeriesNumber=1",
	} {
		plain := web.get(t, http.MethodGet, webPath(q), f.lab1Reader, "Accept", "application/dicom+json")
		if plain.status != http.StatusOK {
			t.Errorf("%s, plain reader: %d %q", q, plain.status, clipBody(plain.body))
		}
		got := web.get(t, http.MethodGet, webPath(q), masked, "Accept", "application/dicom+json")
		for _, u := range originals {
			if bytes.Contains(got.body, []byte(u)) {
				t.Errorf("%s, masked: %d, the answer holds the original value %s: %q", q, got.status, u, clipBody(got.body))
			}
		}
	}
}

// TestMaskedKeyQIDOLeavesOutAScanWithAnInstanceAsReceived guards a search of
// studies, series and instances over a series that holds one instance
// archived de-identified and one archived as received, beside a series
// de-identified whole: a masked key is answered 200 with the whole series
// only (or []), no value of the other series, its study
// or its instances, whatever the search names (the catalog's study and series
// values may be the sender's), never a refusal of the whole search; the plain
// reader is answered both.
func TestMaskedKeyQIDOLeavesOutAScanWithAnInstanceAsReceived(t *testing.T) {
	t.Parallel()
	f, a, path, cleanPath := mixedSeries(t)
	sess, err := a.p.CatalogStudy(ctx, path.Patient, path.Study)
	if err != nil {
		t.Fatal(err)
	}
	sc, err := a.p.CatalogSeries(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	cleanSess, err := a.p.CatalogStudy(ctx, cleanPath.Patient, cleanPath.Study)
	if err != nil {
		t.Fatal(err)
	}
	cleanSeries, err := a.p.CatalogSeries(ctx, cleanPath)
	if err != nil {
		t.Fatal(err)
	}
	cleanHeld := a.held(t, cleanPath)[0]
	if !sc.AsReceived || !sess.AsReceived || cleanSeries.AsReceived || cleanSess.AsReceived {
		t.Fatalf("flags: mixed series %v study %v, whole series %v study %v", sc.AsReceived, sess.AsReceived, cleanSeries.AsReceived, cleanSess.AsReceived)
	}
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	web := serveWeb(t, f.env)
	studyUID := "studies/" + sess.StudyUID
	seriesUID := studyUID + "/series/" + sc.SeriesUID
	mixed := []string{sess.StudyUID, sc.SeriesUID}
	for _, h := range a.held(t, path) {
		mixed = append(mixed, h.SOPInstanceUID)
	}
	for _, q := range []struct {
		path string
		// want is what the masked answer must hold: the whole series' UID.
		want string
	}{
		{"studies", cleanSess.StudyUID}, {"studies?includefield=all", cleanSess.StudyUID},
		{"series", cleanSeries.SeriesUID}, {"series?includefield=all", cleanSeries.SeriesUID},
		{"studies?limit=1", cleanSess.StudyUID}, {"series?limit=1", cleanSeries.SeriesUID},
		{"studies?StudyDate=" + sess.StudyDate, ""}, {"series?Modality=" + sc.Values.Modality, ""},
		{studyUID + "/series", ""}, {"studies?PatientID=" + path.Patient, ""},
		{"instances", cleanHeld.SOPInstanceUID}, {"instances?includefield=all", cleanHeld.SOPInstanceUID},
		{"instances?limit=1", cleanHeld.SOPInstanceUID}, {"instances?SOPInstanceUID=" + cleanHeld.SOPInstanceUID, cleanHeld.SOPInstanceUID},
		{studyUID + "/instances", ""}, {seriesUID + "/instances", ""}, {seriesUID + "/instances?includefield=all", ""},
		{seriesUID + "/instances?SOPInstanceUID=" + mixed[2], ""},
	} {
		got := web.get(t, http.MethodGet, webPath(q.path), masked, "Accept", "application/dicom+json")
		if got.status != http.StatusOK {
			t.Errorf("%s, masked: %d %q, want 200", q.path, got.status, clipBody(got.body))
		}
		for _, u := range mixed {
			if bytes.Contains(got.body, []byte(u)) {
				t.Errorf("%s, masked: the answer holds %s of the series archived as received", q.path, u)
			}
		}
		if q.want != "" && !bytes.Contains(got.body, []byte(q.want)) {
			t.Errorf("%s, masked: the answer lacks the series archived de-identified (%s): %d %q", q.path, q.want, got.status, clipBody(got.body))
		}
	}
	for _, q := range []string{"studies", "series", studyUID + "/series", "instances", seriesUID + "/instances"} {
		plain := web.get(t, http.MethodGet, webPath(q), f.lab1Reader, "Accept", "application/dicom+json")
		if plain.status != http.StatusOK || !bytes.Contains(plain.body, []byte(sc.SeriesUID)) && q != "studies" {
			t.Errorf("%s, plain reader: %d %q", q, plain.status, clipBody(plain.body))
		}
	}
}

// mixedSeries returns lab1 with one series of two instances, one archived
// de-identified by a receiver's profile and one received as it was sent by a
// receiver that archives as received (a copy of the first with a SOP
// Instance UID of its own): a series, and a study, the catalog flags as
// received because one of its instances is. Beside it lab1 holds a series of
// another study de-identified whole. It returns the fixture, the archive,
// the mixed series' path and the whole series' path. Its CT and MR images
// name no body part, which a masked key is refused the pixels of as heads
// that may show a face; the tenant allows masked keys such images
// (deface.masked-pictures), so what its tests judge is what was archived as
// received alone.
func mixedSeries(t *testing.T) (*placeFixture, *archive, label.Path, label.Path) {
	t.Helper()
	f := newPlaceFixture(t)
	f.setSetting(tenantScope("lab1"), settings.DefaceMaskedPictures, "true")
	// The profile moves the dates instead of emptying them: the searches by
	// date need a study date, as the files received as they were sent have.
	deid := f.deidReceiver(t, "deid1", 11121, &v1.ProfileDocument{Bases: []string{profile.AnnexE("basic"), profile.AnnexE("retain-longitudinal-modified-dates")}})
	ct, mr := corpusFile(t, "ct5n-2062.dcm"), corpusFile(t, "MR_small.dcm")
	a := receiveArchiveAt(t, f, deid, [][]byte{ct, mr})
	a.settle(t)
	path, first := a.heldBySOP(t, f.archivedUIDs(t, ct).sop)
	clean, _ := a.heldBySOP(t, f.archivedUIDs(t, mr).sop)
	a.send(t, "scanner1", otherUID(t, a.bytesOf(t, first), header.SOPInstanceUID))
	a.settle(t)
	if got, whole := len(a.held(t, path)), len(a.held(t, clean)); got != 2 || whole != 1 {
		t.Fatalf("the archive holds series of %d and %d instances, want 2 and 1", got, whole)
	}
	return f, a, path, clean
}

// TestMaskedReadFilesIsRefusedBeforeItsFirstMessage guards a masked key's
// read of a patient, a study or a series that holds an instance archived as
// received after one archived de-identified: the refusal comes before any
// message, not after the de-identified instance's announcement and bytes; a
// plain reader reads both.
func TestMaskedReadFilesIsRefusedBeforeItsFirstMessage(t *testing.T) {
	t.Parallel()
	f, _, path, _ := mixedSeries(t)
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	s := serveData(t, f.env)
	for name, req := range map[string]*v1.ReadFilesRequest{
		"patient": {Tenant: "lab1", PatientLabel: path.Patient},
		"study":   {Tenant: "lab1", PatientLabel: path.Patient, StudyLabel: path.Study},
		"series":  {Tenant: "lab1", PatientLabel: path.Patient, StudyLabel: path.Study, SeriesLabel: path.Series},
	} {
		got := s.readFiles(masked, req)
		if connect.CodeOf(got.err) != connect.CodePermissionDenied || len(got.msgs) != 0 {
			t.Errorf("%s, masked: ended with %v after %d messages, want a refusal before the first", name, got.err, len(got.msgs))
		}
		if plain := s.readFiles(f.lab1Reader, req); plain.err != nil || len(plain.msgs) == 0 {
			t.Errorf("%s, plain reader: %v, %d messages", name, plain.err, len(plain.msgs))
		}
	}
}

// TestMaskedKeyQIDOAnswersAHiddenSeriesAsAnAbsentOne guards a masked key's
// search of instances that names a series or study archived as received:
// it is answered as one of a UID the tenant does not hold (200 and []), never as a
// search too broad (413), even when the rows it would pass over are past
// the bound, so the answer does not tell the key the original UID exists.
// The bound still holds for rows a key turns down: the plain reader is
// refused a search over the same series that keeps none of its rows.
func TestMaskedKeyQIDOAnswersAHiddenSeriesAsAnAbsentOne(t *testing.T) {
	t.Parallel()
	f, a, path, _ := mixedSeries(t)
	sess, err := a.p.CatalogStudy(ctx, path.Patient, path.Study)
	if err != nil {
		t.Fatal(err)
	}
	sc, err := a.p.CatalogSeries(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	web := serveWeb(t, f.env)
	// The series holds two instances: one passed over is within the bound,
	// two are past it.
	api.SetWebMaxPassed(web.h, 1)
	const unknown = "1.2.826.0.1.3680043.2.1125.999999999"
	for _, q := range [][2]string{
		{"instances?SeriesInstanceUID=" + sc.SeriesUID, "instances?SeriesInstanceUID=" + unknown},
		{"studies/" + sess.StudyUID + "/instances", "studies/" + unknown + "/instances"},
		{"studies/" + sess.StudyUID + "/series/" + sc.SeriesUID + "/instances", "studies/" + sess.StudyUID + "/series/" + unknown + "/instances"},
	} {
		hidden := web.get(t, http.MethodGet, webPath(q[0]), masked, "Accept", "application/dicom+json")
		absent := web.get(t, http.MethodGet, webPath(q[1]), masked, "Accept", "application/dicom+json")
		if hidden.status != absent.status || hidden.status != http.StatusOK || string(hidden.body) != "[]" || string(absent.body) != "[]" {
			t.Errorf("%s, masked: %d %q; a UID not held: %d %q; want both 200 and []", q[0], hidden.status, clipBody(hidden.body), absent.status, clipBody(absent.body))
		}
	}
	broad := web.get(t, http.MethodGet, webPath("instances?SeriesInstanceUID="+sc.SeriesUID+"&InstanceNumber=99999"), f.lab1Reader, "Accept", "application/dicom+json")
	if broad.status != http.StatusRequestEntityTooLarge {
		t.Errorf("a search passing over both rows, plain reader: %d %q, want 413", broad.status, clipBody(broad.body))
	}
}
