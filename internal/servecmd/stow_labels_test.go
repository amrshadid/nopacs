// SPDX-License-Identifier: Apache-2.0

package servecmd_test

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// ctSmallStudyUID is the Study Instance UID of CT_small.dcm, an original one.
const ctSmallStudyUID = "1.3.6.1.4.1.5962.1.2.1.20040119072730.12322"

// newLabelSite is newUploadSite with its receiver taking the labels an upload
// gives when accept is set.
func newLabelSite(t *testing.T, accept bool) *stowSite {
	t.Helper()
	s := newUploadSite(t)
	if accept {
		s.acceptLabels()
	}
	return s
}

// acceptLabels has the site's receiver take given labels.
func (s *stowSite) acceptLabels() {
	s.t.Helper()
	post(s.t, s.hc, "/nopacs.v1.ReceiverService/UpdateReceiver",
		`{"tenant":"`+s.tenant+`","receiver":{"name":"web","acceptGivenLabels":true},"updateMask":"acceptGivenLabels"}`)
}

// studiesOf returns the "patient/study" labels of the tenant's studies, sorted.
func (s *stowSite) studiesOf() []string {
	s.t.Helper()
	var list struct {
		Studies []struct {
			Label        string `json:"label"`
			PatientLabel string `json:"patientLabel"`
		} `json:"studies"`
	}
	if err := json.Unmarshal(post(s.t, s.hc, "/nopacs.v1.CatalogService/ListStudies", `{"tenant":"`+s.tenant+`","pageSize":1000}`), &list); err != nil {
		s.t.Fatal(err)
	}
	out := []string{}
	for _, st := range list.Studies {
		out = append(out, st.PatientLabel+"/"+st.Label)
	}
	slices.Sort(out)
	return out
}

// curlStore stores one corpus file into the study with curl, a client that is
// not nopacs', with the headers given, and returns the status line and headers
// of the answer and its body.
func (s *stowSite) curlStore(studyUID, file string, headers ...string) (head, body string) {
	s.t.Helper()
	curl, err := exec.LookPath("curl")
	if err != nil {
		s.t.Fatal("curl is not installed; it is the client this test sends the label headers with")
	}
	const boundary = "nopacs-part"
	req := filepath.Join(s.t.TempDir(), "request.bin")
	b := append([]byte("--"+boundary+"\r\nContent-Type: application/dicom\r\n\r\n"), testdata(s.t, file)...)
	writeTestFile(s.t, req, append(b, "\r\n--"+boundary+"--\r\n"...))
	args := []string{"-sS", "-i", "--max-time", "60", "-H", "Authorization: Bearer " + s.key, "-H", "Accept: application/dicom+json", "-H", "Expect:",
		"-H", `Content-Type: multipart/related; type="application/dicom"; boundary=` + boundary}
	for _, h := range headers {
		args = append(args, "-H", h)
	}
	url := "http://" + s.listen + "/tenants/" + s.tenant + "/dicom-web/studies/" + studyUID
	out, err := exec.CommandContext(s.t.Context(), curl, append(args, "--data-binary", "@"+req, url)...).CombinedOutput() //nolint:gosec // G204: a test's own tool and server.
	if err != nil {
		s.t.Fatalf("curl: %v\n%s", err, out)
	}
	s.t.Logf("POST %s with %q:\n%s", url, headers, out)
	head, body, _ = strings.Cut(string(out), "\r\n\r\n")
	return head, body
}

// TestALabeledUploadFillsAStudyPreparedWithoutAUID guards, against the real
// server and with curl, a study prepared without a Study Instance UID that an
// upload of its labels gives one: the server asks the running reception
// pipeline, in the transaction that changes the study, for files of the UID it
// made, finds none, and the upload's file is archived under the labels.
func TestALabeledUploadFillsAStudyPreparedWithoutAUID(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a server process; left out under -short")
	}
	s := newLabelSite(t, true)
	post(t, s.hc, "/nopacs.v1.PreparedService/CreatePreparedStudy", `{"tenant":"`+s.tenant+`","patientLabel":"P-001","studyLabel":"V1"}`)
	head, body := s.curlStore(ctSmallStudyUID, "CT_small.dcm", "Nopacs-Patient-Label: P-001", "Nopacs-Study-Label: V1")
	if !strings.HasPrefix(head, "HTTP/1.1 200 ") || !strings.Contains(head, "\r\nNopacs-Labels: accepted") {
		t.Fatalf("the labeled request: %s\n%s", head, body)
	}
	if n := s.waitArchived(); n != 1 {
		t.Fatalf("%d files archived, want 1", n)
	}
	if got, want := s.studiesOf(), []string{"P-001/V1"}; !slices.Equal(got, want) {
		t.Errorf("the catalog holds %v, want %v", got, want)
	}
	if got := post(t, s.hc, "/nopacs.v1.PreparedService/ListPreparedStudies", `{"tenant":"`+s.tenant+`"}`); !bytes.Contains(got, []byte(`PREPARED_STATE_FILLED`)) {
		t.Errorf("the prepared study is not filled: %s", got)
	}
}

// TestUploadUnderGivenLabels guards "nopacs upload --patient-label
// --study-label" against the real server through a receiver that
// de-identifies: refused with nothing sent while the receiver takes no given
// labels and when the paths hold a second study; then archived under the
// labels, the same labels again changing nothing; and other labels for the
// archived study refused, no file kept and no study moved.
func TestUploadUnderGivenLabels(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a server process; left out under -short")
	}
	s := newLabelSite(t, false)
	work := shortDir(t)
	ct, both := filepath.Join(work, "ct"), filepath.Join(work, "both")
	for _, name := range ctStudy[:2] {
		writeTestFile(t, filepath.Join(ct, name), testdata(t, name))
		writeTestFile(t, filepath.Join(both, name), testdata(t, name))
	}
	writeTestFile(t, filepath.Join(both, "CT_small.dcm"), testdata(t, "CT_small.dcm"))
	refused := func(what, want string, args ...string) {
		t.Helper()
		code, out, errOut := s.uploadCLI(args...)
		if code == 0 || !strings.Contains(out+errOut, want) {
			t.Errorf("%s: exit %d, want a refusal with %q\n%s\n%s", what, code, want, out, errOut)
		}
		t.Logf("%s: exit %d: %s", what, code, errOut)
	}
	refused("a receiver that takes no labels", "--accept-given-labels", ct, "--patient-label", "P-001", "--study-label", "V1")
	s.acceptLabels()
	refused("two studies under one study label", "--study-label names one study", both, "--patient-label", "P-001", "--study-label", "V1")
	refused("two studies, planned only", "--study-label names one study", both, "--patient-label", "P-001", "--study-label", "V1", "--dry-run")
	if got := post(t, s.hc, "/nopacs.v1.ReceptionService/ListReceptions", `{"tenant":"`+s.tenant+`"}`); bytes.Contains(got, []byte(`"id"`)) {
		t.Fatalf("a refused upload sent files: %s", got)
	}

	want := []string{"P-001/V1"}
	for i, count := range []string{"archived", "duplicate"} {
		code, out, errOut := s.uploadCLI(ct, "--patient-label", "P-001", "--study-label", "V1", "--json")
		if code != 0 {
			t.Fatalf("upload %d: exit %d\n%s\n%s", i+1, code, out, errOut)
		}
		d := decodeUpload(t, []byte(out))
		if n := map[string]int{"archived": d.Totals.Archived, "duplicate": d.Totals.Duplicate}[count]; n != 2 {
			t.Errorf("upload %d: %+v, want 2 %s", i+1, d.Totals, count)
		}
		if got := s.studiesOf(); !slices.Equal(got, want) {
			t.Fatalf("upload %d: the catalog holds %v, want %v", i+1, got, want)
		}
	}
	refused("other labels for the archived study", "does not relabel a study", ct, "--patient-label", "P-002", "--study-label", "V1")
	if got := s.studiesOf(); !slices.Equal(got, want) || s.instanceCount() != 2 || len(s.incomingFiles()) != 0 {
		t.Errorf("after the refused labels: %v, %d instances, incoming %v; want %v as they were and no file kept", got, s.instanceCount(), s.incomingFiles(), want)
	}
}

// TestSTOWLabelsOutliveTheServer guards the label headers sent with curl to a
// real server that de-identifies: the server is killed as soon as it has
// answered, before the reception settles, and the one started next archives
// the file under the labels, which are percent-decoded. A
// label that repeats the patient's name is answered 200, as every de-identified
// file is before it is read whole, and its file goes to quarantine: no study
// of that label is archived. Neither log holds the original Study Instance
// UIDs or the label that names the patient.
func TestSTOWLabelsOutliveTheServer(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a server process twice; left out under -short")
	}
	s := newLabelSite(t, true)
	head, body := s.curlStore(ctSmallStudyUID, "CT_small.dcm", "Nopacs-Patient-Label: cohort%2D007", "Nopacs-Study-Label: baseline%2D1")
	if !strings.HasPrefix(head, "HTTP/1.1 200 ") || !strings.Contains(body, `"00081199"`) || !strings.Contains(head, "\r\nNopacs-Labels: accepted") {
		t.Fatalf("the labeled request: %s\n%s", head, body)
	}
	if err := s.child.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := <-s.child.done; err == nil {
		t.Fatal("the killed server exited cleanly")
	}
	logs := s.child.logText()
	if got := s.incomingFiles(); len(got) != 1 {
		t.Fatalf("after the crash the incoming area holds %v, want the file answered for", got)
	}
	s.start()
	if n := s.waitArchived(); n != 1 {
		t.Fatalf("%d files archived, want 1", n)
	}
	want := []string{"cohort-007/baseline-1"}
	if got := s.studiesOf(); !slices.Equal(got, want) {
		t.Fatalf("the catalog holds %v, want %v", got, want)
	}

	if head, body := s.curlStore("1.3.6.1.4.1.5962.1.2.4.20040826185059.5457", "MR_small.dcm", "Nopacs-Patient-Label: cohort-008", "Nopacs-Study-Label: compressedsamples-7"); !strings.HasPrefix(head, "HTTP/1.1 200 ") {
		t.Fatalf("the request whose label names the patient: %s\n%s", head, body)
	}
	s.waitHeld("QUARANTINE_REASON_RESIDUAL_VALUE")
	if got := s.studiesOf(); !slices.Equal(got, want) || s.instanceCount() != 1 {
		t.Errorf("a label that names the patient: the catalog holds %v and %d instances, want %v and 1", got, s.instanceCount(), want)
	}

	head, body = s.curlStore(ctSmallStudyUID, "CT_small.dcm", "Nopacs-Patient-Label: other")
	if !strings.HasPrefix(head, "HTTP/1.1 409 ") {
		t.Errorf("other labels for the archived study: %s\n%s, want 409", head, body)
	}
	logs += s.child.logText()
	for _, v := range []string{ctSmallStudyUID, "1.3.6.1.4.1.5962.1.2.4.20040826185059.5457", "compressedsamples"} {
		if strings.Contains(strings.ToLower(logs), strings.ToLower(v)) {
			t.Errorf("the log holds %q", v)
		}
	}
}
