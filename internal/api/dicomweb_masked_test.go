package api_test

import (
	"bytes"
	"context"
	"database/sql"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestMaskedKeyQIDOAnswersHoldNoOriginalValue guards every DICOMweb search
// (studies, series and instances, over the tenant, a study and a series) of
// an archive that keeps the files as received: a masked key is answered no
// UID of the files, whether or not the search names a value, and the plain
// reader is answered the search.
func TestMaskedKeyQIDOAnswersHoldNoOriginalValue(t *testing.T) {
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
	path := a.scans(t)[0]
	for _, in := range a.held(t, path) {
		if !in.Profile.IsZero() {
			t.Fatal("an instance was de-identified; the test needs them archived as received")
		}
	}
	sess, err := a.p.CatalogSession(context.Background(), path.Subject, path.Session)
	if err != nil {
		t.Fatal(err)
	}
	sc, err := a.p.CatalogScan(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	web := serveWeb(t, f.env)
	study := "studies/" + sess.StudyUID
	series := study + "/series/" + sc.SeriesUID
	for _, q := range []string{
		"studies", "studies?includefield=all", "series", "series?includefield=all", "instances", "instances?includefield=all",
		study + "/series", study + "/series?includefield=all", study + "/instances", series + "/instances", series + "/instances?includefield=all",
		"studies?PatientID=" + path.Subject, "series?Modality=CT", "series?SeriesNumber=1",
	} {
		plain := web.get(t, http.MethodGet, webPath(q), f.lab1Reader, "Accept", "application/dicom+json")
		if plain.status != http.StatusOK && plain.status != http.StatusNoContent {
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
// studies and series over a scan that holds one instance archived
// de-identified, the first in the order of UIDs, and one archived as received,
// beside a scan de-identified whole: a masked key is answered 200 or 204 with
// the whole scan only, no value of the other scan or its study, whatever the
// search names (the catalog's study and series values may be the sender's);
// the instances of the mixed scan are refused; the plain reader is answered
// both.
func TestMaskedKeyQIDOLeavesOutAScanWithAnInstanceAsReceived(t *testing.T) {
	f, a, path, cleanPath := mixedScan(t)
	sess, err := a.p.CatalogSession(ctx, path.Subject, path.Session)
	if err != nil {
		t.Fatal(err)
	}
	sc, err := a.p.CatalogScan(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	cleanSess, err := a.p.CatalogSession(ctx, cleanPath.Subject, cleanPath.Session)
	if err != nil {
		t.Fatal(err)
	}
	cleanScan, err := a.p.CatalogScan(ctx, cleanPath)
	if err != nil {
		t.Fatal(err)
	}
	if !sc.AsReceived || !sess.AsReceived || cleanScan.AsReceived || cleanSess.AsReceived {
		t.Fatalf("flags: mixed scan %v session %v, whole scan %v session %v", sc.AsReceived, sess.AsReceived, cleanScan.AsReceived, cleanSess.AsReceived)
	}
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	web := serveWeb(t, f.env)
	study := "studies/" + sess.StudyUID
	series := study + "/series/" + sc.SeriesUID
	mixed := []string{sess.StudyUID, sc.SeriesUID}
	for _, h := range a.held(t, path) {
		mixed = append(mixed, h.SOPInstanceUID)
	}
	for _, q := range []struct {
		path string
		// want is what the masked answer must hold: the whole scan's UID.
		want string
	}{
		{"studies", cleanSess.StudyUID}, {"studies?includefield=all", cleanSess.StudyUID},
		{"series", cleanScan.SeriesUID}, {"series?includefield=all", cleanScan.SeriesUID},
		{"studies?limit=1", cleanSess.StudyUID}, {"series?limit=1", cleanScan.SeriesUID},
		{"studies?StudyDate=" + sess.StudyDate, ""}, {"series?Modality=" + sc.Values.Modality, ""},
		{study + "/series", ""}, {"studies?PatientID=" + path.Subject, ""},
	} {
		got := web.get(t, http.MethodGet, webPath(q.path), masked, "Accept", "application/dicom+json")
		if got.status != http.StatusOK && got.status != http.StatusNoContent {
			t.Errorf("%s, masked: %d %q, want 200 or 204", q.path, got.status, clipBody(got.body))
		}
		for _, u := range mixed {
			if bytes.Contains(got.body, []byte(u)) {
				t.Errorf("%s, masked: the answer holds %s of the scan archived as received", q.path, u)
			}
		}
		if q.want != "" && !bytes.Contains(got.body, []byte(q.want)) {
			t.Errorf("%s, masked: the answer lacks the scan archived de-identified (%s): %d %q", q.path, q.want, got.status, clipBody(got.body))
		}
	}
	for _, q := range []string{study + "/instances", series + "/instances"} {
		if got := web.get(t, http.MethodGet, webPath(q), masked, "Accept", "application/dicom+json"); got.status != http.StatusForbidden || len(got.body) != 0 {
			t.Errorf("%s, masked: %d %q, want a refusal with no byte", q, got.status, clipBody(got.body))
		}
	}
	for _, q := range []string{"studies", "series", study + "/series"} {
		plain := web.get(t, http.MethodGet, webPath(q), f.lab1Reader, "Accept", "application/dicom+json")
		if plain.status != http.StatusOK || !bytes.Contains(plain.body, []byte(sc.SeriesUID)) && q != "studies" {
			t.Errorf("%s, plain reader: %d %q", q, plain.status, clipBody(plain.body))
		}
	}
}

// mixedScan returns lab1 with one scan of two instances received as they
// were sent, the first in the order of UIDs then marked as de-identified by a
// profile version: a scan the catalog flags as received because one of its
// instances is.
func mixedScan(t *testing.T) (*placeFixture, *archive, label.Path, label.Path) {
	t.Helper()
	f := newPlaceFixture(t)
	a := receiveArchive(t, f, [][]byte{corpusFile(t, "ct5n-2062.dcm"), corpusFile(t, "ct5n-2392.dcm"), corpusFile(t, "MR_small.dcm")})
	a.settle(t)
	var path, clean label.Path
	var held, cleanHeld []tenant.ScanInstance
	for _, p := range a.scans(t) {
		if h := a.held(t, p); len(h) == 2 {
			path, held = p, h
		} else {
			clean, cleanHeld = p, h
		}
	}
	if len(held) != 2 || len(cleanHeld) != 1 {
		t.Fatalf("the archive holds scans of %d and %d instances, want 2 and 1", len(held), len(cleanHeld))
	}
	db, err := sql.Open("sqlite", filepath.Join(f.data, "tenants", "lab1.db")+"?_pragma=busy_timeout(10000)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.ExecContext(ctx, `INSERT INTO profile_versions (id, name, version, checksum, note, created_by_key, created, source, expanded)
		VALUES (1, 'plain', 1, ?, 'n', 'k', 0, x'01', x'01')`, strings.Repeat("0", 64)); err != nil {
		t.Fatal(err)
	}
	// held is in order of UID: the first is the one de-identified.
	if _, err := db.ExecContext(ctx, `UPDATE instances SET profile_version_id = 1 WHERE sop_instance_uid = ?`, held[0].SOPInstanceUID); err != nil {
		t.Fatal(err)
	}
	// The other scan is de-identified whole: its instance, its scan and its
	// session are not flagged as received.
	for _, q := range []string{
		`UPDATE instances SET profile_version_id = 1 WHERE sop_instance_uid = ?`,
		`UPDATE scans SET as_received = 0 WHERE id = (SELECT scan_id FROM instances WHERE sop_instance_uid = ?)`,
		`UPDATE sessions SET as_received = 0 WHERE id = (SELECT session_id FROM scans WHERE id = (SELECT scan_id FROM instances WHERE sop_instance_uid = ?))`,
	} {
		if _, err := db.ExecContext(ctx, q, cleanHeld[0].SOPInstanceUID); err != nil {
			t.Fatal(err)
		}
	}
	return f, a, path, clean
}

// TestMaskedReadFilesIsRefusedBeforeItsFirstMessage guards a masked key's
// read of a subject, a session or a scan that holds an instance archived as
// received after one archived de-identified: the refusal comes before any
// message, not after the de-identified instance's announcement and bytes; a
// plain reader reads both.
func TestMaskedReadFilesIsRefusedBeforeItsFirstMessage(t *testing.T) {
	f, _, path, _ := mixedScan(t)
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	s := serveData(t, f.env)
	for name, req := range map[string]*v1.ReadFilesRequest{
		"subject": {Tenant: "lab1", SubjectLabel: path.Subject},
		"session": {Tenant: "lab1", SubjectLabel: path.Subject, SessionLabel: path.Session},
		"scan":    {Tenant: "lab1", SubjectLabel: path.Subject, SessionLabel: path.Session, ScanLabel: path.Scan},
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
