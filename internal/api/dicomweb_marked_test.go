// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"bytes"
	"context"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// markDamaged marks the instance in of the series p as found damaged by a
// scrub, as the scrub's finding does, without changing its object.
func (a *archive) markDamaged(t *testing.T, p label.Path, in tenant.SeriesInstance) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	j, err := a.p.CreateJob(ctx, tenant.NewJob{ID: "scrub0000001", Kind: tenant.JobScrub, Storage: "main", Created: now}, master.AuditEntry{ID: "markaudit001", Time: now, KeyID: "K1234567890a", RemoteAddress: "192.0.2.10:50000", Method: "Test", TenantName: "lab1", Outcome: master.OutcomeDone, RequestID: "r1"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	w, err := a.p.ClaimWork(ctx, tenant.ScrubWorkKind, "test", now.Add(time.Second), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.p.StartJobUnit(ctx, w.Fence(), now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	size, found := in.Size, in.Size-1
	fd := tenant.ScrubFinding{ID: tenant.ScrubFindingID(j.ID, "main", in.Key, tenant.FindingDamaged), Kind: tenant.FindingDamaged,
		Storage: "main", Key: in.Key, Path: p, SOPInstanceUID: in.SOPInstanceUID, Revision: 1, ExpectedSize: &size, FoundSize: &found,
		ExpectedSHA256: in.ArchivedSHA256, FoundSHA256: tenant.SHA256{1}}
	if _, _, err := a.p.RecordScrubFinding(ctx, tenant.ScrubFindingRecord{Fence: w.Fence(), Finding: fd, Now: now.Add(time.Second)}); err != nil {
		t.Fatal(err)
	}
}

// TestStudyRetrieveRefusesAMarkedInstanceBeforeItsFirstByte guards a DICOMweb
// retrieve of a study or a series that holds an instance a scrub marked
// damaged, which comes after instances large enough to be on their way: the
// answer is data loss with no byte of any instance, not a multipart body cut
// at the marked one (PS3.18 10.4: an answer is whole or an error).
func TestStudyRetrieveRefusesAMarkedInstanceBeforeItsFirstByte(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	extra, _, _ := privateBulk()
	base := insertBeforePixelData(t, corpusFile(t, "MR_small.dcm"), extra)
	files := [][]byte{base, reUID(t, base, '1'), reUID(t, base, '2')}
	a := receiveArchive(t, f, files)
	a.settle(t)
	seriesList := a.seriesList(t)
	if len(seriesList) != 1 {
		t.Fatalf("the archive holds %d series, want 1", len(seriesList))
	}
	p := seriesList[0]
	held := a.held(t, p)
	if len(held) != 3 {
		t.Fatalf("the series holds %d instances, want 3", len(held))
	}
	sc, err := a.p.CatalogSeries(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	se, err := a.p.CatalogStudy(context.Background(), p.Patient, p.Study)
	if err != nil {
		t.Fatal(err)
	}
	web := serveWeb(t, f.env)
	studyUID := "studies/" + se.StudyUID
	seriesUID := studyUID + "/series/" + sc.SeriesUID
	accept := `multipart/related; type="application/dicom"`
	whole := web.get(t, http.MethodGet, webPath(seriesUID), f.lab1Reader, "Accept", accept)
	parts := partsOf(t, whole, "application/dicom")
	if len(parts) != 3 {
		t.Fatalf("the unmarked series answers %d parts, want 3", len(parts))
	}
	// The instance the answer sends last is the one marked: every byte sent
	// before it is already on its way when it is met.
	var last tenant.SeriesInstance
	for _, h := range held {
		if bytes.Equal(a.object(t, h.Key), parts[2].body) {
			last = h
		}
	}
	if last.Key == "" {
		t.Fatal("no instance holds the bytes of the last part")
	}
	a.markDamaged(t, p, last)
	for _, path := range []string{studyUID, seriesUID} {
		got := web.get(t, http.MethodGet, webPath(path), f.lab1Reader, "Accept", accept)
		if got.status != http.StatusInternalServerError || len(got.body) != 0 {
			t.Errorf("a retrieve of %s with a marked instance: %d, %d bytes; want data loss before the first byte", path, got.status, len(got.body))
		}
	}
}

// renumbered returns the file as another instance of its series: its SOP
// Instance UID, in the file meta information and in the data set alike, ends
// in the two digits of n (10 to 99), and, when series is not empty, the
// series' UID is changed to end in series' last digit, another series.
func renumbered(t testing.TB, file []byte, n int, seriesUID string) []byte {
	t.Helper()
	h, err := header.Read(bytes.NewReader(file), int64(len(file)))
	if err != nil {
		t.Fatal(err)
	}
	old, _ := h.UID(header.SOPInstanceUID)
	if len(old) < 4 || n < 10 || n > 99 {
		t.Fatalf("a UID %q or number %d that cannot be renumbered", old, n)
	}
	out := bytes.ReplaceAll(file, []byte(old), []byte(old[:len(old)-2]+strconv.Itoa(n)))
	if seriesUID != "" {
		const mrSeries = "1.3.6.1.4.1.5962.1.3.4.1.20040826185059.5457"
		out = bytes.ReplaceAll(out, []byte(mrSeries), []byte(mrSeries[:len(mrSeries)-1]+seriesUID))
	}
	return out
}

// TestStudyMetadataRefusesAMarkedInstanceBeforeItsFirstByte guards a
// DICOMweb metadata answer of a study with two series, the second holding an
// instance a scrub marked damaged, the first's metadata already past what an
// answer holds back: data loss with no byte of any instance's metadata, not
// a JSON array cut at the marked instance.
func TestStudyMetadataRefusesAMarkedInstanceBeforeItsFirstByte(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	extra, _, _ := privateBulk()
	base := insertBeforePixelData(t, corpusFile(t, "MR_small.dcm"), extra)
	var files [][]byte
	for n := 10; n < 40; n++ {
		files = append(files, renumbered(t, base, n, ""))
	}
	for n := 50; n < 80; n++ {
		files = append(files, renumbered(t, base, n, "8"))
	}
	a := receiveArchive(t, f, files)
	a.settle(t)
	seriesList := a.seriesList(t)
	if len(seriesList) != 2 {
		t.Fatalf("the archive holds %d series, want 2", len(seriesList))
	}
	se, err := a.p.CatalogStudy(context.Background(), seriesList[0].Patient, seriesList[0].Study)
	if err != nil {
		t.Fatal(err)
	}
	web := serveWeb(t, f.env)
	path := webPath("studies/" + se.StudyUID + "/metadata")
	whole := web.get(t, http.MethodGet, path, f.lab1Reader, "Accept", "application/dicom+json")
	if whole.status != http.StatusOK || len(whole.body) < 128<<10 {
		t.Fatalf("the unmarked study's metadata: %d, %d bytes; want 200 and more than the answer holds back", whole.status, len(whole.body))
	}
	// The instance named last in the answer is marked.
	var (
		lastIn   tenant.SeriesInstance
		lastPath label.Path
		lastAt   = -1
	)
	for _, p := range seriesList {
		for _, h := range a.held(t, p) {
			if at := bytes.LastIndex(whole.body, []byte(h.SOPInstanceUID)); at > lastAt {
				lastIn, lastPath, lastAt = h, p, at
			}
		}
	}
	a.markDamaged(t, lastPath, lastIn)
	got := web.get(t, http.MethodGet, path, f.lab1Reader, "Accept", "application/dicom+json")
	if got.status != http.StatusInternalServerError || len(got.body) != 0 {
		t.Errorf("the metadata of a study with a marked instance: %d, %d bytes; want data loss before the first byte", got.status, len(got.body))
	}
}
