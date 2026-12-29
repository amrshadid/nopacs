// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/api/codes"
	"github.com/amrshadid/nopacs/internal/master"
)

// wadoStandIn is the server's pattern routes of the URI service, as far as
// the handler sees them (internal/server, servePattern): "GET
// /tenants/{tenant}/wado" and "GET /study-links/{tenant}/{token}/wado", the
// tenant's value set only when it is a tenant's name, the requirement and
// facts from api.WADOURINeed checked by the real access.Check with the
// credential of the Authorization header, or of the link's token in a
// header or in the path, the Decision handed on, and an error before the
// answer began written with the status of its code. As the server does, it
// reads no credential from the query.
func (s *dataServer) wadoStandIn(h api.Handlers, w http.ResponseWriter, r *http.Request) {
	id := fmt.Sprintf("uri-%06d", s.seq.Add(1))
	w.Header().Set(api.RequestIDHeader, id)
	defer s.abortLikeServer(id)
	segs := strings.Split(r.URL.EscapedPath(), "/")
	linked := len(segs) == 5 && segs[1] == "study-links"
	plain := len(segs) == 4 && segs[1] == "tenants"
	if (r.Method != http.MethodGet && r.Method != http.MethodHead) || !linked && !plain {
		http.NotFound(w, r)
		return
	}
	if master.ValidateTenantName(segs[2]) == nil {
		r.SetPathValue("tenant", segs[2])
	}
	pattern := api.WADOURIPattern
	bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	cred, err := access.APIKey(bearer), error(nil)
	switch {
	case linked:
		pattern = api.StudyLinkWADOURIPattern
		r.SetPathValue("token", segs[3])
		cred, _, err = h.StudyLinkWADOURIToken(r.Context(), r)
	case api.StudyLinkShaped(bearer):
		cred, err = h.WADOURIBearer(r.Context(), r, bearer)
	}
	if err != nil {
		// A token that could not be looked up is refused as a forged one.
		cred = access.UnreadLink()
	}
	need, facts := api.WADOURINeed(r)
	facts.Method, facts.RequestID, facts.RemoteAddress = pattern, id, "127.0.0.1:1"
	d, err := s.e.access.Check(r.Context(), cred, need, facts)
	if err == nil {
		err = h.WADOURI(api.WithDecision(r.Context(), d), w, r)
	}
	var ce *connect.Error
	if err != nil && !errors.As(err, &ce) {
		err = codes.ToConnect(err)
	}
	if err != nil {
		w.WriteHeader(httpStatusOf(err))
	}
}

// uriPath is the path of a URI request of lab1 for the instance of u, with
// more parameters.
func uriPath(u uids, more string) string {
	return "/tenants/lab1/wado?" + uriQuery(u, more)
}

// uriQuery is the query of a URI request for the instance of u.
func uriQuery(u uids, more string) string {
	q := "requestType=WADO&studyUID=" + url.QueryEscape(u.studyUID) + "&seriesUID=" + url.QueryEscape(u.seriesUID) + "&objectUID=" + url.QueryEscape(u.sop)
	if more != "" {
		q += "&" + more
	}
	return q
}

// pydicomPixels is the outside check of a converted instance: pydicom
// reads it and the file as received, and prints the answer's SOP Instance
// UID and transfer syntax and whether the two hold the same pixels.
const pydicomPixels = `
import json, sys
import numpy as np
import pydicom
got, sent = pydicom.dcmread(sys.argv[1]), pydicom.dcmread(sys.argv[2])
print(json.dumps({"sop": str(got.SOPInstanceUID), "syntax": str(got.file_meta.TransferSyntaxUID),
                  "same": bool(np.array_equal(got.pixel_array, sent.pixel_array))}))
`

// TestWADOURIRetrievesTheInstance guards Retrieve DICOM Instance (PS3.18
// 9.4) through the URI service: an instance held in Explicit VR Little
// Endian is answered byte for byte as archived, its SHA-256 the catalog's,
// as application/dicom with no transfer-syntax parameter (PS3.18 9.1.3);
// one held in RLE Lossless is answered converted into Explicit VR Little
// Endian, the default, and into the syntax transferSyntax names, pydicom
// reading the same SOP Instance UID and the same pixels as the file sent;
// a lossy syntax named is never written (406), as WADO-RS refuses it.
func TestWADOURIRetrievesTheInstance(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	ct, rle := corpusFile(t, "CT_small.dcm"), corpusFile(t, "MR_small_RLE.dcm")
	a := receiveArchive(t, f, [][]byte{ct, rle})
	web := serveWeb(t, f.env)
	uc, ur := uidsOfFile(t, ct), uidsOfFile(t, rle)

	got := web.get(t, http.MethodGet, uriPath(uc, "contentType=application/dicom"), f.lab1Reader)
	_, held := a.heldBySOP(t, uc.sop)
	if got.status != http.StatusOK || got.header.Get("Content-Type") != "application/dicom" {
		t.Fatalf("the CT: %d %q %q", got.status, got.header.Get("Content-Type"), clipBody(got.body))
	}
	if sha256.Sum256(got.body) != held.ArchivedSHA256 || int64(len(got.body)) != held.Length {
		t.Errorf("the CT's answer is %d bytes, not the %d archived", len(got.body), held.Length)
	}

	py := pythonWithPillow(t)
	work := t.TempDir()
	sent := filepath.Join(work, "sent.dcm")
	if err := os.WriteFile(sent, rle, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, more := range []string{"contentType=application/dicom", "contentType=application/dicom&transferSyntax=1.2.840.10008.1.2.1"} {
		got := web.get(t, http.MethodGet, uriPath(ur, more), f.lab1Reader)
		if got.status != http.StatusOK || got.header.Get("Content-Type") != "application/dicom" {
			t.Fatalf("%s: %d %q %q", more, got.status, got.header.Get("Content-Type"), clipBody(got.body))
		}
		answer := filepath.Join(work, "answer.dcm")
		if err := os.WriteFile(answer, got.body, 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := exec.Command(py, "-I", "-c", pydicomPixels, answer, sent).CombinedOutput() // #nosec G204 -- the test's own script and files.
		if err != nil {
			t.Fatalf("pydicom: %v %s", err, out)
		}
		want := fmt.Sprintf(`{"sop": %q, "syntax": "1.2.840.10008.1.2.1", "same": true}`, ur.sop)
		if strings.TrimSpace(string(out)) != want {
			t.Errorf("%s: pydicom reads %s, want %s", more, out, want)
		}
	}
	if got := web.get(t, http.MethodGet, uriPath(ur, "contentType=application/dicom&transferSyntax=1.2.840.10008.1.2.4.50"), f.lab1Reader); got.status != http.StatusNotAcceptable {
		t.Errorf("a lossy syntax named: %d %q, want 406", got.status, clipBody(got.body))
	}
}

// TestWADOURIRendersJPEGAndPNG guards Retrieve Rendered Instance (PS3.18
// 9.5) through the URI service, each answer decoded by Go's image
// packages: with no contentType, a JPEG of the frame's own 128x128 (PS3.18
// Table 8.7.4-1); image/png fitted to rows and columns; a region drawn at
// its own size, and fitted to rows and columns; the window given draws
// another picture than the default; frameNumber names a frame, and one
// past the last is 404.
func TestWADOURIRendersJPEGAndPNG(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	ct := corpusFile(t, "CT_small.dcm")
	receiveArchive(t, f, [][]byte{ct})
	web := serveWeb(t, f.env)
	u := uidsOfFile(t, ct)
	for _, c := range []struct {
		more, media string
		w, h        int
	}{
		{"", "image/jpeg", 128, 128},
		{"contentType=image/jpeg&frameNumber=1", "image/jpeg", 128, 128},
		{"contentType=image/png&rows=64&columns=64", "image/png", 64, 64},
		{"contentType=image/png&rows=40&columns=100", "image/png", 40, 40},
		{"contentType=image/png&region=0,0,0.5,0.25", "image/png", 64, 32},
		{"contentType=image/jpeg&region=0.5,0.5,1,1&rows=32&columns=32&imageQuality=80", "image/jpeg", 32, 32},
	} {
		got := web.get(t, http.MethodGet, uriPath(u, c.more), f.lab1Reader)
		img := decodedImage(t, got, c.media)
		if b := img.Bounds(); b.Dx() != c.w || b.Dy() != c.h {
			t.Errorf("%q: the picture is %dx%d, want %dx%d", c.more, b.Dx(), b.Dy(), c.w, c.h)
		}
	}
	plain := web.get(t, http.MethodGet, uriPath(u, "contentType=image/png"), f.lab1Reader)
	windowed := web.get(t, http.MethodGet, uriPath(u, "contentType=image/png&windowCenter=40&windowWidth=400"), f.lab1Reader)
	decodedImage(t, windowed, "image/png")
	if string(plain.body) == string(windowed.body) {
		t.Error("the window given drew the default picture")
	}
	if got := web.get(t, http.MethodGet, uriPath(u, "frameNumber=2"), f.lab1Reader); got.status != http.StatusNotFound {
		t.Errorf("a frame past the last: %d %q, want 404", got.status, clipBody(got.body))
	}
}

// TestWADOURIRefusesWhatItDoesNotServe guards the refusals of the URI
// service, each with a body that says why: a request missing a required
// parameter or holding an invalid one is 400 (PS3.18 9.1.2.1, 9.4.2), as are
// anonymize=yes (nopacs de-identifies at reception), a presentation state,
// one of rows and columns alone (9.5.1.2.4) and one of the window's two; a
// media type nopacs does not write is 406 naming those it does; an
// instance the tenant does not hold is 404. A value or a parameter's name
// refused is written into no answer and no audit entry.
func TestWADOURIRefusesWhatItDoesNotServe(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	ct := corpusFile(t, "CT_small.dcm")
	receiveArchive(t, f, [][]byte{ct})
	web := serveWeb(t, f.env)
	u := uidsOfFile(t, ct)
	for _, c := range []struct {
		name, query string
		status      int
		says        string
	}{
		{"no requestType", strings.TrimPrefix(uriQuery(u, ""), "requestType=WADO&"), http.StatusBadRequest, "requestType"},
		{"another requestType", strings.Replace(uriQuery(u, ""), "WADO", "WADO-RS", 1), http.StatusBadRequest, "requestType"},
		{"no studyUID", "requestType=WADO&seriesUID=" + u.seriesUID + "&objectUID=" + u.sop, http.StatusBadRequest, "studyUID"},
		{"no objectUID", "requestType=WADO&studyUID=" + u.studyUID + "&seriesUID=" + u.seriesUID, http.StatusBadRequest, "objectUID"},
		{"a seriesUID not a UID", "requestType=WADO&studyUID=" + u.studyUID + "&seriesUID=x.99887766&objectUID=" + u.sop, http.StatusBadRequest, "seriesUID"},
		{"anonymize", uriQuery(u, "contentType=application/dicom&anonymize=yes"), http.StatusBadRequest, "no second de-identification is made at a read"},
		{"a presentation state", uriQuery(u, "presentationSeriesUID=1.2.3&presentationUID=1.2.4"), http.StatusBadRequest, "presentation state"},
		{"rows alone", uriQuery(u, "rows=64"), http.StatusBadRequest, "rows and columns"},
		{"windowCenter alone", uriQuery(u, "windowCenter=40"), http.StatusBadRequest, "windowWidth"},
		{"image/gif", uriQuery(u, "contentType=image/gif"), http.StatusNotAcceptable, "application/dicom, image/jpeg and image/png"},
		{"a report's type", uriQuery(u, "contentType=text/html"), http.StatusNotAcceptable, "application/dicom, image/jpeg and image/png"},
		{"a document's type", uriQuery(u, "contentType=application/pdf"), http.StatusNotAcceptable, "application/dicom, image/jpeg and image/png"},
		{"a parameter's name given twice", uriQuery(u, "2.25.777=a&2.25.777=b"), http.StatusBadRequest, "a parameter is given more than once"},
		{"studyUID given twice", uriQuery(u, "studyUID="+u.studyUID), http.StatusBadRequest, "studyUID is given more than once"},
		{"an instance not held", uriQuery(uids{u.studyUID, u.seriesUID, "2.25.99"}, ""), http.StatusNotFound, ""},
		{"a study not held", uriQuery(uids{"2.25.98", u.seriesUID, u.sop}, "contentType=application/dicom"), http.StatusNotFound, ""},
	} {
		got := web.get(t, http.MethodGet, "/tenants/lab1/wado?"+c.query, f.lab1Reader)
		if got.status != c.status || !strings.Contains(string(got.body), c.says) {
			t.Errorf("%s: %d %q, want %d saying %q", c.name, got.status, clipBody(got.body), c.status, c.says)
		}
	}
	// A value or a parameter's name refused is quoted neither in the answer
	// nor in the audit log: given where a UID goes, it may be an original one.
	for _, query := range []string{"requestType=WADO&studyUID=" + u.studyUID + "&seriesUID=x.99887766&objectUID=" + u.sop, uriQuery(u, "2.25.777=a&2.25.777=b")} {
		if got := web.get(t, http.MethodGet, "/tenants/lab1/wado?"+query, f.lab1Reader); strings.Contains(string(got.body), "99887766") || strings.Contains(string(got.body), "777") {
			t.Errorf("the refusal quotes the request: %q", clipBody(got.body))
		}
	}
	for _, e := range append(f.tenantLog("lab1"), f.masterLog()...) {
		if strings.Contains(e.Reason+e.Object, "99887766") || strings.Contains(e.Reason+e.Object, "2.25.777") {
			t.Errorf("an entry holds the value refused: %+v", e)
		}
	}
	// The Accept header chooses when no contentType is given.
	if got := web.get(t, http.MethodGet, uriPath(u, ""), f.lab1Reader, "Accept", "image/png"); got.header.Get("Content-Type") != "image/png" {
		t.Errorf("Accept image/png: %d %q", got.status, got.header.Get("Content-Type"))
	}
	if got := web.get(t, http.MethodGet, uriPath(u, ""), f.lab1Reader, "Accept", "image/gif"); got.status != http.StatusNotAcceptable {
		t.Errorf("Accept image/gif: %d %q, want 406", got.status, clipBody(got.body))
	}
}

// TestWADOURIAnswersReadByDcmtk is the outside check of the URI service: a
// JPEG and an application/dicom answer of the test's server, the JPEG
// decoded by Go's image package and the instance read by dcmtk's dcmdump,
// whose SOP Instance UID is the file's. It is skipped without dcmtk.
func TestWADOURIAnswersReadByDcmtk(t *testing.T) {
	t.Parallel()
	dcmdump, err := exec.LookPath("dcmdump")
	if err != nil {
		t.Skip("no dcmdump on the PATH: install dcmtk for the outside check of the URI service")
	}
	f := newPlaceFixture(t)
	ct := corpusFile(t, "CT_small.dcm")
	receiveArchive(t, f, [][]byte{ct})
	web := serveWeb(t, f.env)
	u := uidsOfFile(t, ct)
	decodedImage(t, web.get(t, http.MethodGet, uriPath(u, "contentType=image/jpeg"), f.lab1Reader), "image/jpeg")
	got := web.get(t, http.MethodGet, uriPath(u, "contentType=application/dicom"), f.lab1Reader)
	if got.status != http.StatusOK {
		t.Fatalf("application/dicom: %d %q", got.status, clipBody(got.body))
	}
	file := filepath.Join(t.TempDir(), "answer.dcm")
	if err := os.WriteFile(file, got.body, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(dcmdump, "+P", "0008,0018", file).CombinedOutput() // #nosec G204 -- dcmtk on the test's own file.
	if err != nil {
		t.Fatalf("dcmdump: %v %s", err, out)
	}
	t.Logf("dcmdump: %s", strings.TrimSpace(string(out)))
	if !strings.Contains(string(out), "["+u.sop+"]") {
		t.Errorf("dcmdump reads %q, want the SOP Instance UID %s", out, u.sop)
	}
}
