// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The study of the corpus file the tests of given labels send, and that file.
const (
	labeledStudy = "1.3.6.1.4.1.5962.1.1.0.0.0.1194734704.16302.0.1"
	labeledFile  = "ct5n-2062.dcm"
	// anotherStudy is the study of anotherFile.
	anotherStudy = "1.3.6.1.4.1.5962.1.2.4.20040826185059.5457"
	anotherFile  = "MR_small.dcm"
)

// labelsGiven are the headers of a request that gives the labels, each left
// out when empty.
func labelsGiven(patient, study string) http.Header {
	h := http.Header{}
	if patient != "" {
		h.Set(api.PatientLabelHeader, patient)
	}
	if study != "" {
		h.Set(api.StudyLabelHeader, study)
	}
	return h
}

// labelFixture is preparedFixture with a running stow receiver that takes
// given labels from a writer, an uploader and a masked writer.
type labelFixture struct {
	*preparedFixture
	stow             *stowServer
	sender, uploader caller
	maskedSender     caller
	senderID         string
	uploaderID       string
}

func newLabelFixture(t *testing.T) *labelFixture {
	t.Helper()
	f := &labelFixture{preparedFixture: newPreparedFixture(t)}
	var maskedID string
	f.sender, f.senderID = f.key(f.onTenant("lab1", master.RoleWriter))
	f.uploader, f.uploaderID = f.key(f.onTenant("lab1", master.RoleUploader))
	f.maskedSender, maskedID = f.maskedKey(f.onTenant("lab1", master.RoleWriter))
	web := &v1.Receiver{Name: "web", Storage: "main", Enabled: true, AcceptGivenLabels: true,
		Type: &v1.Receiver_Stow{Stow: &v1.StowReceiver{KeyIds: []string{f.senderID, f.uploaderID}}}}
	mustCall[*v1.CreateReceiverResponse](t, "add web", createReceiver("lab1", web)(f.as(local)))
	// The running endpoint's row says it takes none: the stored one decides.
	f.stow = serveSTOWAs(t, f.env, func(r *tenant.Receiver) {
		r.MaxFileBytes = 32 << 10
		r.Profile = tenant.ProfileRef{Name: "study", Version: 1}
	}, f.senderID, f.uploaderID, maskedID)
	return f
}

// kept returns how many files reached the pipeline.
func (s *stowServer) kept() int {
	s.sink.mu.Lock()
	defer s.sink.mu.Unlock()
	return len(s.sink.got)
}

// waiting returns the tenant's prepared studies.
func (f *preparedFixture) waiting(t *testing.T) []*v1.PreparedStudy {
	t.Helper()
	return mustCall[*v1.ListPreparedStudiesResponse](t, "list", call(f.as(f.writer).prepared.ListPreparedStudies, &v1.ListPreparedStudiesRequest{Tenant: "lab1"})).GetStudies()
}

// TestSTOWPreparesTheLabelsGiven guards the way of labels given with files:
// from the headers, percent-encoded or plain, into a prepared study that waits
// for the path's study, made by an upload, before the answer; the same request
// again is answered the same and makes nothing; the request's entry and the
// record's hold neither the labels nor the study's UID; and a key that can only
// upload gives labels too.
func TestSTOWPreparesTheLabelsGiven(t *testing.T) {
	t.Parallel()
	f := newLabelFixture(t)
	path := "studies/" + labeledStudy
	for _, h := range []http.Header{labelsGiven("%50at-01", "stu%2D01"), labelsGiven("Pat-01", "stu-01"), labelsGiven("Pat-01", "")} {
		if status, body := f.stow.postWith(t, f.sender, path, h, labeledFile); status != http.StatusOK {
			t.Fatalf("with %v: %d %s", h, status, body)
		}
	}
	if status, body := f.stow.postWith(t, f.uploader, path, labelsGiven("Pat-01", "stu-01"), labeledFile); status != http.StatusOK {
		t.Errorf("an uploader giving the same labels: %d %s", status, body)
	}
	got := f.waiting(t)
	if len(got) != 1 || got[0].GetPatientLabel() != "Pat-01" || got[0].GetStudyLabel() != "stu-01" || !got[0].GetUidGiven() ||
		got[0].GetSource() != v1.PreparedSource_PREPARED_SOURCE_UPLOAD {
		t.Fatalf("the uploads prepared %v", got)
	}
	made, asked := 0, 0
	for _, e := range f.tenantLog("lab1") {
		if e.Method != api.STOWPattern {
			continue
		}
		if e.Object == got[0].GetId() && e.Details[tenant.DetailPreparedSource] == "upload" && e.KeyID == f.senderID {
			made++
		}
		if e.Details["stored"] == "1" {
			asked++
		}
	}
	if made != 1 || asked != 4 {
		t.Errorf("the log has %d entries of the record and %d of requests, want 1 and 4", made, asked)
	}
	for _, s := range []string{fmt.Sprintf("%+v", f.tenantLog("lab1")), fmt.Sprintf("%+v", f.masterLog()), f.log.String()} {
		for _, secret := range []string{"Pat-01", "stu-01", labeledStudy} {
			if strings.Contains(s, secret) {
				t.Errorf("%s is in a log: %.300s", secret, s)
			}
		}
	}
	other := "1.2.826.0.1.3680043.8.498.77"
	if status, body := f.stow.postWith(t, f.uploader, "studies/"+other, labelsGiven("pat-02", "stu-01"), labeledFile); status != http.StatusConflict || !strings.Contains(body, "A900") && !strings.Contains(body, "43264") {
		t.Errorf("a file of another study than the path's: %d %s, want it refused as such", status, body)
	}
	if n, w := f.stow.kept(), f.waiting(t); n != 4 || len(w) != 1 {
		t.Errorf("the pipeline got %d files and %d studies wait, want 4 and the first study alone", n, len(w))
	}
}

// TestSTOWAsksThePipelineForFilesOfAMintedUID guards labels that would give a
// study prepared without a Study Instance UID the one of an upload: while the
// pipeline holds a file of the UID made for the study, or cannot say, the upload is
// refused with no file kept and the study is left as it was, and once it holds
// none the upload is taken.
func TestSTOWAsksThePipelineForFilesOfAMintedUID(t *testing.T) {
	t.Parallel()
	f := newLabelFixture(t)
	made := mustCall[*v1.CreatePreparedStudyResponse](t, "prepare", call(f.as(f.writer).prepared.CreatePreparedStudy,
		&v1.CreatePreparedStudyRequest{Tenant: "lab1", PatientLabel: "Pat-01", StudyLabel: "stu-01"}))
	for _, c := range []struct {
		name   string
		at     tenant.MintedFiles
		err    error
		status int
		given  bool
	}{
		{"a file arriving", tenant.MintedArriving, nil, http.StatusConflict, false},
		{"a file of no known study", tenant.MintedUndecided, nil, http.StatusConflict, false},
		{"no pipeline", tenant.MintedNone, fault.New(fault.Unavailable, "not running"), http.StatusServiceUnavailable, false},
		{"none", tenant.MintedNone, nil, http.StatusOK, true},
	} {
		asked := ""
		answer := func(tenantName string, uid tenant.PreparedUID) (tenant.MintedFiles, error) {
			if _, asReceived := uid.ArchivedForms(); asReceived == made.GetStudyInstanceUid() {
				asked = tenantName
			}
			return c.at, c.err
		}
		f.parts.minted.Store(&answer)
		status, body := f.stow.postWith(t, f.sender, "studies/"+labeledStudy, labelsGiven("Pat-01", "stu-01"), labeledFile)
		if status != c.status || asked != "lab1" {
			t.Errorf("%s: %d %s, asked of tenant %q, want %d and lab1 asked for the made UID", c.name, status, body, asked, c.status)
		}
		if w := f.waiting(t); len(w) != 1 || w[0].GetUidGiven() != c.given || (f.stow.kept() == 1) != c.given {
			t.Errorf("%s: %v wait and %d files were kept, want the UID given and a file kept: %v", c.name, w, f.stow.kept(), c.given)
		}
	}
}

// TestSTOWLeavesNothingOfARefusedBody guards the prepared studies against
// labeled requests that keep no file: one whose path names another study than
// its file, one with no part, one that is not multipart and one too large leave
// none waiting and do not say the labels were taken; so the same labels are
// then taken for the right study, which the answer says and never repeats.
func TestSTOWLeavesNothingOfARefusedBody(t *testing.T) {
	t.Parallel()
	f := newLabelFixture(t)
	const wrong = "studies/1.2.826.0.1.3680043.8.498.77"
	path := "studies/" + labeledStudy
	h := labelsGiven("Pat-01", "stu-01")
	send := func(path, body string) *http.Response {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, f.stow.url+"/tenants/lab1/dicom-web/"+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header = h.Clone()
		req.Header.Set("Authorization", "Bearer "+f.uploader.key)
		req.Header.Set("Content-Type", `multipart/related; type="application/dicom"; boundary=b`)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		return res
	}
	file, err := os.ReadFile(filepath.Join("..", "receive", "testdata", labeledFile))
	if err != nil {
		t.Fatal(err)
	}
	part := func(b string) string { return "--b\r\nContent-Type: application/dicom\r\n\r\n" + b + "\r\n--b--\r\n" }
	for _, c := range []struct {
		what, path, body string
		status           int
	}{
		{"a file of another study", wrong, part(string(file)), http.StatusConflict},
		{"no part", path, "--b--\r\n", http.StatusBadRequest},
		{"not multipart", path, "nothing of the kind", http.StatusBadRequest},
		{"a file too large", path, part(string(file) + strings.Repeat("\x00", 32<<10)), http.StatusConflict},
		{"a request too large", path, part(strings.Repeat("\x00", 1<<24)), http.StatusRequestEntityTooLarge},
	} {
		res := send(c.path, c.body)
		if res.StatusCode != c.status || res.Header.Get(api.LabelsHeader) != "" {
			t.Errorf("%s: %d with %s %q, want %d without it", c.what, res.StatusCode, api.LabelsHeader, res.Header.Get(api.LabelsHeader), c.status)
		}
		if w := f.waiting(t); len(w) != 0 {
			t.Fatalf("%s: %d studies wait, want none", c.what, len(w))
		}
	}
	res := send(path, part(string(file)))
	if got := res.Header.Values(api.LabelsHeader); res.StatusCode != http.StatusOK || len(got) != 1 || got[0] != "accepted" {
		t.Errorf("the corrected request: %d with %q, want 200 saying accepted", res.StatusCode, got)
	}
	if w := f.waiting(t); len(w) != 1 || w[0].GetPatientLabel() != "Pat-01" {
		t.Errorf("after it %v wait, want its study", w)
	}
}

// TestSTOWBoundsWhatAnUploaderPrepares guards the tenant's room for prepared
// studies against a key that can only upload: past tenant.MaxStudiesOfUploader
// studies waiting that it made, or a key it was rotated from, its labels are
// refused in the one text it is told, with no file kept, while a writer's are
// taken.
func TestSTOWBoundsWhatAnUploaderPrepares(t *testing.T) {
	t.Parallel()
	f := newLabelFixture(t)
	st := f.pipelineOf("lab1")
	now := f.now().UTC()
	for i := range tenant.MaxStudiesOfUploader {
		// Under two patients, each of which has a bound of its own.
		n := tenant.NewPreparedStudy{ID: tenant.NewStudyID(), NewPatientID: tenant.NewPatientID(), PatientLabel: fmt.Sprintf("old-%d", i%2),
			UID:      tenant.NewPreparedUID(fmt.Sprintf("%064x", 2*i), fmt.Sprintf("%064x", 2*i+1), fmt.Sprintf("2.25.1%d", i), fmt.Sprintf("2.25.2%d", i)),
			UIDGiven: true, Source: tenant.PreparedByUpload, KeyID: f.uploaderID, Expires: now.Add(time.Hour), Now: now}
		if _, err := st.CreatePreparedStudy(t.Context(), n, master.AuditEntry{ID: f.newID(), Time: now, TenantName: "lab1", Outcome: master.OutcomeDone,
			Method: "test.Prepare", LocalUser: "test"}, nil); err != nil {
			t.Fatal(err)
		}
	}
	path := "studies/" + labeledStudy
	if status, body := f.stow.postWith(t, f.uploader, path, labelsGiven("pat-01", "stu-01"), labeledFile); status != http.StatusConflict ||
		!strings.Contains(body, "ask a person of the archive") || f.stow.kept() != 0 {
		t.Errorf("an uploader past its bound: %d %q with %d files kept", status, body, f.stow.kept())
	}
	if status, body := f.stow.postWith(t, f.sender, path, labelsGiven("pat-01", "stu-01"), labeledFile); status != http.StatusOK {
		t.Errorf("a writer: %d %s", status, body)
	}
}

// TestSTOWRefusesLabelsItCannotRead guards the headers of given labels: one
// that is no label, badly encoded, not US-ASCII, empty, given twice, given for
// no study or without its patient's is 400, naming the header and never its
// value, with no file kept, nothing prepared, and the value in no log.
func TestSTOWRefusesLabelsItCannotRead(t *testing.T) {
	t.Parallel()
	f := newLabelFixture(t)
	const p, s = api.PatientLabelHeader, api.StudyLabelHeader
	one := "studies/" + labeledStudy
	for _, c := range []struct {
		what, path, names, says string
		headers                 http.Header
	}{
		{"a space", one, p, "1 to 128 of", http.Header{p: {"Doe%20Zed"}}},
		{"a caret in the study's", one, s, "1 to 128 of", http.Header{p: {"pat-01"}, s: {"Zed^Doe"}}},
		{"a bad escape", one, p, "not percent-encoded UTF-8", http.Header{p: {"Zed%4"}}},
		{"bytes that are no UTF-8", one, p, "not percent-encoded UTF-8", http.Header{p: {"Zed%FF"}}},
		{"raw UTF-8", one, p, "not US-ASCII", http.Header{p: {"Zed\u00e9"}}},
		{"encoded UTF-8 no label has", one, p, "1 to 128 of", http.Header{p: {"Zed%C3%A9"}}},
		{"an empty value", one, p, "1 to 128 of", http.Header{p: {""}}},
		{"an empty study's", one, s, "1 to 128 of", http.Header{p: {"pat-01"}, s: {""}}},
		{"a stable id", one, p, "stable id", http.Header{p: {preparedPatientID}}},
		{"two values", one, p, "more than once", http.Header{p: {"Zed1", "Zed2"}}},
		{"the study's alone", one, s, "without " + p, http.Header{s: {"Zed1"}}},
		{"no study in the path", "studies", p, "only by a request into one study", http.Header{p: {"Zed1"}, s: {"stu-01"}}},
	} {
		status, body := f.stow.postWith(t, f.sender, c.path, c.headers, labeledFile)
		if status != http.StatusBadRequest || !strings.HasPrefix(body, "invalid_argument: "+c.names) || !strings.Contains(body, c.says) {
			t.Errorf("%s: %d %q, want 400 naming %s and saying %q", c.what, status, body, c.names, c.says)
		}
		if strings.Contains(body, "Zed") {
			t.Errorf("%s: the refusal repeats the value: %q", c.what, body)
		}
	}
	if n, w := f.stow.kept(), f.waiting(t); n != 0 || len(w) != 0 {
		t.Errorf("the refused requests kept %d files and prepared %v", n, w)
	}
	if all := fmt.Sprintf("%+v %+v %s", f.tenantLog("lab1"), f.masterLog(), f.log.String()); strings.Contains(all, "Zed") {
		t.Error("a refused header's value is in a log")
	}
}

// TestSTOWRefusesLabelsNotTaken guards who and what may be given labels: a
// receiver not set to take them, a masked key, a study that waits under other
// labels, and labels another study has are refused with no file kept and
// nothing changed; and a key that can only upload is told one text whichever
// labels are in the way, while the tenant's log keeps the reason.
func TestSTOWRefusesLabelsNotTaken(t *testing.T) {
	t.Parallel()
	f := newLabelFixture(t)
	f.study(t, f.writer, "pat-01", "stu-01", withUID(labeledStudy))
	f.study(t, f.writer, "pat-01", "stu-02", withUID(givenUID))
	path := "studies/" + labeledStudy
	refused := func(what string, s *stowServer, as caller, path string, h http.Header, status int, says string) string {
		t.Helper()
		file := labeledFile
		if path == "studies/"+anotherStudy {
			file = anotherFile
		}
		got, body := s.postWith(t, as, path, h, file)
		if got != status || !strings.Contains(body, says) || strings.Contains(body, "pat-") || strings.Contains(body, "stu-") {
			t.Errorf("%s: %d %q, want %d with %q and no label", what, got, body, status, says)
		}
		return body
	}
	refused("a masked key", f.stow, f.maskedSender, path, labelsGiven("pat-01", "stu-01"), http.StatusForbidden, "a masked key does not give labels")
	refused("other labels for a study that waits", f.stow, f.sender, path, labelsGiven("pat-01", "stu-09"), http.StatusConflict, "with other labels than those given")
	refused("another patient for it", f.stow, f.sender, path, labelsGiven("pat-09", ""), http.StatusConflict, "with other labels than those given")
	refused("another study's labels", f.stow, f.sender, "studies/"+anotherStudy, labelsGiven("pat-01", "stu-02"), http.StatusConflict, "already has a prepared study with this label")
	a := refused("an uploader, other labels", f.stow, f.uploader, path, labelsGiven("pat-09", "stu-09"), http.StatusConflict, "ask a person of the archive")
	b := refused("an uploader, another study's", f.stow, f.uploader, "studies/"+anotherStudy, labelsGiven("pat-01", "stu-02"), http.StatusConflict, "ask a person of the archive")
	if a != b {
		t.Errorf("an uploader is told %q and %q: the difference says what the tenant holds", a, b)
	}
	reasons := 0
	for _, e := range f.tenantLog("lab1") {
		if e.Method == api.STOWPattern && strings.Contains(e.Reason, "with other labels than those given") {
			reasons++
		}
	}
	if reasons != 3 {
		t.Errorf("the tenant's log keeps the reason of %d requests, want 3", reasons)
	}
	if n, w := f.stow.kept(), f.waiting(t); n != 0 || len(w) != 2 {
		t.Errorf("the refused requests kept %d files, and %d studies wait, want 2", n, len(w))
	}

	// Turned off, the setting holds from the next request.
	mustCall[*v1.UpdateReceiverResponse](t, "take no labels", call(f.as(local).receivers.UpdateReceiver, &v1.UpdateReceiverRequest{Tenant: "lab1",
		Receiver: &v1.Receiver{Name: "web"}, UpdateMask: mask("accept_given_labels")}))
	for _, as := range []caller{f.sender, f.uploader} {
		refused("a receiver that takes no labels", f.stow, as, path, labelsGiven("pat-01", "stu-01"), http.StatusConflict, "accept_given_labels")
	}
	if f.stow.kept() != 0 {
		t.Error("a request with labels the receiver does not take kept its file")
	}
	if status, body := f.stow.post(t, f.sender, path, labeledFile); status != http.StatusOK {
		t.Errorf("the same request without labels: %d %s", status, body)
	}
}

// TestSTOWLabelsPastABound guards the answer to labels the tenant has no room
// for: 409 with the setting's name, not the 400 a precondition is elsewhere,
// so a client reads it as the refusal of its instances.
func TestSTOWLabelsPastABound(t *testing.T) {
	t.Parallel()
	f := newLabelFixture(t)
	f.study(t, f.writer, "pat-01", "stu-01")
	mustCall[*v1.SetSettingResponse](t, "bound", call(f.as(local).settings.SetSetting, &v1.SetSettingRequest{Setting: &v1.Setting{Name: "prepared.max-waiting",
		Value: "1", Scope: installation()}}))
	status, body := f.stow.postWith(t, f.sender, "studies/"+labeledStudy, labelsGiven("pat-01", "stu-02"), labeledFile)
	if status != http.StatusConflict || !strings.Contains(body, "prepared.max-waiting") || f.stow.kept() != 0 {
		t.Errorf("past the bound: %d %q with %d files kept, want 409", status, body, f.stow.kept())
	}
}
