// SPDX-License-Identifier: Apache-2.0

package servecmd_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/cli"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// newUploadSite starts serve on a new installation listening on loopback,
// with tenant up1, a directory storage, a key with writer on the tenant,
// a profile "research" on the Basic Application Level Confidentiality
// Profile (PS3.15 Annex E), and a STOW-RS receiver "web" that lists the
// key, de-identifies with research@1 and has a quiet period of 5 seconds.
func newUploadSite(t *testing.T) *stowSite {
	t.Helper()
	s := &stowSite{t: t, dataDir: shortDir(t), tenant: "up1"}
	if _, err := run(t, nil, "init", "--data-dir", s.dataDir); err != nil {
		t.Fatal(err)
	}
	s.listen = "127.0.0.1:" + strconv.Itoa(freePort(t))
	s.start()
	roots := filepath.Join(filepath.Dir(s.dataDir), "roots")
	if err := os.MkdirAll(roots, 0o700); err != nil {
		t.Fatal(err)
	}
	s.storage = filepath.Join(roots, s.tenant, "main")
	post(t, s.hc, "/nopacs.v1.SettingsService/SetSetting",
		`{"setting":{"name":"storage.directory-roots","scope":{"installation":{}},"value":`+quoted("fast="+roots)+`}}`)
	// The built-in reserve is measured on the host disk; a nearly full one
	// would hold the receiver down for a reason that is not the code's.
	post(t, s.hc, "/nopacs.v1.SettingsService/SetSetting",
		`{"setting":{"name":"storage.reserve","scope":{"installation":{}},"value":`+quoted(testkit.Headroom)+`}}`)
	post(t, s.hc, "/nopacs.v1.TenantService/CreateTenant", `{"name":"`+s.tenant+`","databaseType":"DATABASE_TYPE_SQLITE"}`)
	post(t, s.hc, "/nopacs.v1.StorageService/CreateStorage", `{"tenant":"`+s.tenant+`","storage":{"name":"main","directory":{"root":"fast","path":"main"}}}`)
	post(t, s.hc, "/nopacs.v1.ProfileService/CreateProfileVersion", `{"tenant":"`+s.tenant+`","name":"research","document":{"bases":["annex-e/basic:2026d"]}}`)
	s.key, s.keyID = s.makeKey()
	post(t, s.hc, "/nopacs.v1.ReceiverService/CreateReceiver", `{"tenant":"`+s.tenant+`","receiver":{"name":"web","enabled":true,"storage":"main",`+
		`"quietPeriod":"5s","profile":{"name":"research","version":1},"stow":{"keyIds":["`+s.keyID+`"]}}}`)
	waitWithin(t, "the stow receiver to be up", 10*time.Second, func() bool {
		return bytes.Contains(post(t, s.hc, "/nopacs.v1.ReceiverService/ListReceivers", `{"tenant":"`+s.tenant+`"}`), []byte(`"RECEIVER_STATE_UP"`))
	})
	return s
}

// uploadCLI runs "nopacs upload" against the site over the network with
// its key, as a person on another computer does, and returns its exit code
// and what it wrote.
func (s *stowSite) uploadCLI(args ...string) (code int, stdout, stderr string) {
	return s.uploadCLIAs(s.key, args...)
}

// uploadCLIAs is uploadCLI with another key.
func (s *stowSite) uploadCLIAs(key string, args ...string) (code int, stdout, stderr string) {
	var out, errb bytes.Buffer
	ctx, cancel := context.WithTimeout(s.t.Context(), 3*time.Minute)
	defer cancel()
	code = cli.Run(ctx, append([]string{"upload", s.tenant}, args...), cli.Env{
		Stdout: &out, Stderr: &errb,
		Getenv: func(k string) string {
			switch k {
			case client.EnvServer:
				return "http://" + s.listen
			case client.EnvKey:
				return key
			}
			return ""
		},
	})
	return code, out.String(), errb.String()
}

// uploadDoc is the part of the upload's JSON document the test reads.
type uploadDoc struct {
	SchemaVersion int `json:"schemaVersion"`
	Receiver      struct {
		Name       string `json:"name"`
		AsReceived bool   `json:"asReceived"`
	} `json:"receiver"`
	Totals struct {
		Files, Skipped, Stored, Refused, Unconfirmed, NotSent int
		Archived, Duplicate, Quarantined                      int
		Failed                                                int `json:"failedReceptions"`
		Pending                                               int `json:"pendingReceptions"`
	} `json:"totals"`
	Skipped []struct {
		Path   string `json:"path"`
		Reason string `json:"reason"`
	} `json:"skipped"`
	Receptions []struct {
		ID           string `json:"id"`
		Step         string `json:"step"`
		Archived     int    `json:"archived"`
		Duplicate    int    `json:"duplicate"`
		Quarantined  int    `json:"quarantined"`
		PatientLabel string `json:"patientLabel"`
		StudyLabel   string `json:"studyLabel"`
		Held         []struct {
			ID     string `json:"id"`
			Reason string `json:"reason"`
			Show   string `json:"show"`
			Next   string `json:"next"`
		} `json:"held"`
	} `json:"receptions"`
	Followed bool `json:"followed"`
	TimedOut bool `json:"timedOut"`
}

// decode reads an upload's JSON document.
func decodeUpload(t *testing.T, b []byte) uploadDoc {
	t.Helper()
	var d uploadDoc
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatalf("the upload's document: %v\n%s", err, b)
	}
	return d
}

// TestUploadReportsWhatBecameOfEachFile guards "nopacs upload" against the
// real server over the network with a key, through a STOW-RS receiver that
// de-identifies: a folder of corpus files with a file the archive already
// holds, a text file, a second copy of a file, and an image whose pixels
// may carry burned-in text (which the base profile holds) is planned, sent
// and followed until the receptions settle, and the report, in text and in
// the JSON document --report writes, names each outcome: the text file and
// the copy left out with their reasons, the duplicate counted, the held
// file with the command that shows it and its next step, and where each
// study was filed; exit 1, since a file is held. Run again, only
// duplicates come back (and the held file is held again) and the catalog
// is unchanged. The archived files read back through the API are checked
// with pydicom when NOPACS_PYTHON names an interpreter that has it.
func TestUploadReportsWhatBecameOfEachFile(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a server process; left out under -short")
	}
	s := newUploadSite(t)
	work := shortDir(t)
	first := filepath.Join(work, "first")
	scans := filepath.Join(work, "scans")
	for name, dst := range map[string]string{
		"ct2n-6924.dcm": filepath.Join(first, "ct2n-6924.dcm"),
	} {
		writeTestFile(t, dst, testdata(t, name))
	}
	for _, name := range []string{"ct2n-6293.dcm", "ct2n-6924.dcm", "ct5n-2062.dcm", "MR_small.dcm", "SC_rgb_rle_2frame.dcm"} {
		writeTestFile(t, filepath.Join(scans, name), testdata(t, name))
	}
	writeTestFile(t, filepath.Join(scans, "copies", "MR_small.dcm"), testdata(t, "MR_small.dcm"))
	writeTestFile(t, filepath.Join(scans, "notes.txt"), bytes.Repeat([]byte("not a DICOM file at all. "), 20))

	// One file of the CT study is archived first, so the folder's copy of
	// it is a duplicate.
	code, out, errOut := s.uploadCLI(first, "--json")
	if code != 0 {
		t.Fatalf("the first upload: exit %d\n%s\n%s", code, out, errOut)
	}
	if d := decodeUpload(t, []byte(out)); d.Totals.Archived != 1 || d.Totals.Stored != 1 || !d.Followed {
		t.Fatalf("the first upload: %+v", d.Totals)
	}

	// A dry run sends nothing and shows the plan.
	code, out, errOut = s.uploadCLI(scans, "--dry-run")
	if code != 0 || !strings.Contains(out, "Plan (dry run: nothing is sent): 5 files in 3 studies") ||
		!strings.Contains(out, "receiver web (STOW-RS, de-identifies") ||
		!strings.Contains(out, "Left out (not sent): 1 not a DICOM file; 1 a copy of another file here (sent once)") {
		t.Fatalf("the dry run: exit %d\n%s\n%s", code, out, errOut)
	}

	report := filepath.Join(work, "report.json")
	code, out, errOut = s.uploadCLI(scans, "--report", report)
	if code != 1 {
		t.Fatalf("the upload: exit %d, want 1 (a file is held)\n%s\n%s", code, out, errOut)
	}
	t.Logf("the report:\n%s", out)
	for _, want := range []string{
		"Uploaded to tenant up1 through receiver web (STOW-RS, de-identifies", "5 files stored of 5 files sent in 3 studies, 2 left out",
		"What the archive did", "Held in quarantine", "burned in risk", "show: nopacs quarantine show up1 ",
		"notes.txt: not a DICOM file", "MR_small.dcm: a copy of another file here (sent once)",
		"Result: 5 stored, 3 archived, 1 duplicate, 1 quarantined, 0 refused, 0 not confirmed, 2 left out.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the report lacks %q:\n%s", want, out)
		}
	}
	if !strings.Contains(errOut, "1 file quarantined; the report says what to do") {
		t.Errorf("the error line: %q", errOut)
	}
	b, err := os.ReadFile(report)
	if err != nil {
		t.Fatal(err)
	}
	// Windows keeps no permission bits: every file reports 0666 whatever
	// mode it was made with, so the mode is only checked elsewhere.
	if info, err := os.Stat(report); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
		t.Errorf("the report file's mode: %v %v", info.Mode(), err)
	}
	d := decodeUpload(t, b)
	if d.SchemaVersion != 2 || d.Receiver.Name != "web" || d.Receiver.AsReceived || d.TimedOut {
		t.Errorf("the document's head: %+v", d)
	}
	if tt := d.Totals; tt.Files != 5 || tt.Skipped != 2 || tt.Stored != 5 || tt.Refused != 0 || tt.Archived != 3 || tt.Duplicate != 1 || tt.Quarantined != 1 || tt.Pending != 0 {
		t.Errorf("totals %+v", tt)
	}
	reasons := map[string]string{}
	for _, k := range d.Skipped {
		reasons[filepath.Base(filepath.Dir(k.Path))+"/"+filepath.Base(k.Path)] = k.Reason
	}
	if reasons["scans/notes.txt"] != "not_dicom" || reasons["copies/MR_small.dcm"] != "repeated" {
		t.Errorf("skipped %v", reasons)
	}
	var held, filed int
	for _, r := range d.Receptions {
		if r.Step == "done" && r.PatientLabel != "" && r.StudyLabel != "" {
			filed++
		}
		for _, h := range r.Held {
			held++
			if h.Reason != "QUARANTINE_REASON_BURNED_IN_RISK" || h.Show != "nopacs quarantine show up1 "+h.ID || !strings.Contains(h.Next, "pixel") {
				t.Errorf("held file %+v", h)
			}
		}
	}
	if len(d.Receptions) != 3 || held != 1 || filed < 2 {
		t.Errorf("receptions %+v", d.Receptions)
	}
	instances := s.instanceCount()

	// Again: only duplicates, and the held file is held again.
	code, out, errOut = s.uploadCLI(scans, "--json")
	if code != 1 {
		t.Fatalf("the upload again: exit %d\n%s\n%s", code, out, errOut)
	}
	again := decodeUpload(t, []byte(out))
	if tt := again.Totals; tt.Stored != 5 || tt.Archived != 0 || tt.Duplicate != 4 || tt.Quarantined != 1 {
		t.Errorf("totals of the upload again: %+v", tt)
	}
	if n := s.instanceCount(); n != instances || n != 4 {
		t.Errorf("the catalog holds %d instances after the upload again, %d before, want 4", n, instances)
	}
	s.checkArchivedWithPydicom(4)
}

// TestUploadFollowsOnlyItsOwnReceptions guards the follow at a receiver
// that de-identifies, where the remapped UIDs cannot tell receptions
// apart: a second file of a study sent within the quiet period joins the
// reception an earlier run opened, and the follow finds that reception
// and ends with it rather than waiting out its timeout; a study another
// key sent to the same receiver a moment before is not counted as this
// upload's. A report file that cannot be written leaves the report on
// standard output and says so.
func TestUploadFollowsOnlyItsOwnReceptions(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a server process; left out under -short")
	}
	s := newUploadSite(t)
	other, otherID := s.makeKey()
	post(t, s.hc, "/nopacs.v1.ReceiverService/UpdateReceiver", `{"tenant":"`+s.tenant+`","receiver":{"name":"web","stow":{"keyIds":["`+
		s.keyID+`","`+otherID+`"]}},"updateMask":"stow.keyIds"}`)
	work := shortDir(t)
	dirs := map[string]string{"a": "ct2n-6293.dcm", "b": "ct2n-6924.dcm", "theirs": "MR_small.dcm", "mine": "ct5n-2062.dcm"}
	for dir, name := range dirs {
		writeTestFile(t, filepath.Join(work, dir, name), testdata(t, name))
	}

	code, out, errOut := s.uploadCLI(filepath.Join(work, "a"), "--no-wait", "--json")
	if code != 0 {
		t.Fatalf("the first file: exit %d\n%s\n%s", code, out, errOut)
	}
	// Within the receiver's quiet period of 5 seconds, so the second file
	// joins the reception the first opened. A second later is enough for it
	// to be an earlier run's, and leaves a loaded machine the rest of the
	// period to start the program and send the file.
	time.Sleep(1100 * time.Millisecond)
	began := time.Now()
	code, out, errOut = s.uploadCLI(filepath.Join(work, "b"), "--json")
	if code != 0 {
		t.Fatalf("the second file: exit %d\n%s\n%s", code, out, errOut)
	}
	d := decodeUpload(t, []byte(out))
	if took := time.Since(began); d.TimedOut || len(d.Receptions) != 1 || d.Receptions[0].Step != "done" || d.Receptions[0].Archived != 2 || took > time.Minute {
		t.Fatalf("the second file, after %s: %+v", took, d)
	}

	code, out, errOut = s.uploadCLIAs(other, filepath.Join(work, "theirs"), "--no-wait", "--json")
	if code != 0 {
		t.Fatalf("the other key's upload: exit %d\n%s\n%s", code, out, errOut)
	}
	code, out, errOut = s.uploadCLI(filepath.Join(work, "mine"), "--json")
	if code != 0 {
		t.Fatalf("this key's upload: exit %d\n%s\n%s", code, out, errOut)
	}
	d = decodeUpload(t, []byte(out))
	if d.TimedOut || len(d.Receptions) != 1 || d.Totals.Archived != 1 || d.Totals.Stored != 1 {
		t.Fatalf("this key's upload counted another's: %+v", d)
	}

	// Both keys send the same file into one open reception, and each
	// follows it to its end: the copy the second key sent records that key
	// on the reception although no file was added.
	writeTestFile(t, filepath.Join(work, "same", "CT_small.dcm"), testdata(t, "CT_small.dcm"))
	type run struct {
		code     int
		out, err string
	}
	first := make(chan run, 1)
	go func() {
		c, o, e := s.uploadCLI(filepath.Join(work, "same"), "--json")
		first <- run{c, o, e}
	}()
	time.Sleep(time.Second)
	code, out, errOut = s.uploadCLIAs(other, filepath.Join(work, "same"), "--json")
	a := <-first
	for who, r := range map[string]run{"this key": a, "the other key": {code, out, errOut}} {
		if r.code != 0 {
			t.Fatalf("%s, the same file: exit %d\n%s\n%s", who, r.code, r.out, r.err)
		}
		if d := decodeUpload(t, []byte(r.out)); d.TimedOut || len(d.Receptions) != 1 || d.Receptions[0].Step != "done" {
			t.Fatalf("%s, the same file: %+v", who, d)
		}
	}

	code, out, errOut = s.uploadCLI(filepath.Join(work, "mine"), "--report", filepath.Join(work, "missing", "report.json"))
	if code == 0 || !strings.Contains(out, "Result: 1 stored") || !strings.Contains(errOut, "the report is on standard output above") {
		t.Fatalf("a report file that cannot be written: exit %d\n%s\n%s", code, out, errOut)
	}
}

// writeTestFile writes b at path, making its folders.
func writeTestFile(t *testing.T, path string, b []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// instanceCount is how many instances the tenant's catalog holds, summed
// over its series as the catalog lists them.
func (s *stowSite) instanceCount() int {
	s.t.Helper()
	var list struct {
		Series []struct {
			InstanceCount string `json:"instanceCount"`
		} `json:"series"`
	}
	if err := json.Unmarshal(post(s.t, s.hc, "/nopacs.v1.CatalogService/ListSeries", `{"tenant":"`+s.tenant+`","pageSize":1000}`), &list); err != nil {
		s.t.Fatal(err)
	}
	n := 0
	for _, sr := range list.Series {
		c, _ := strconv.Atoi(sr.InstanceCount)
		n += c
	}
	return n
}

// checkArchivedWithPydicom downloads every archived file through the API
// ("nopacs dataset download") and reads each with pydicom: want files, each
// a DICOM file with its SOP Instance UID and no patient name left from the
// corpus files. It is left out when NOPACS_PYTHON is unset.
func (s *stowSite) checkArchivedWithPydicom(want int) {
	s.t.Helper()
	py := os.Getenv(headerPython)
	if py == "" {
		testkit.PartLeftOut(s.t, "NOPACS_PYTHON is unset: the archived files are not checked with pydicom")
		return
	}
	dest := filepath.Join(shortDir(s.t), "back")
	var list struct {
		Patients []struct {
			Label string `json:"label"`
		} `json:"patients"`
	}
	if err := json.Unmarshal(post(s.t, s.hc, "/nopacs.v1.CatalogService/ListPatients", `{"tenant":"`+s.tenant+`"}`), &list); err != nil {
		s.t.Fatal(err)
	}
	args := []string{"dataset", "download", s.tenant}
	for _, p := range list.Patients {
		args = append(args, p.Label)
	}
	if code, out, errOut := nopacs(s.t.Context(), s.dataDir, append(args, "--out", dest, "--quiet")...); code != 0 {
		s.t.Fatalf("download: exit %d\n%s\n%s", code, out, errOut)
	}
	script := `
import pathlib, sys, pydicom
n = 0
for p in sorted(pathlib.Path(sys.argv[1]).rglob("*.dcm")):
    ds = pydicom.dcmread(p)
    assert ds.SOPInstanceUID, p
    name = str(ds.get("PatientName", ""))
    assert "Doe" not in name and "CompressedSamples" not in name, (p, name)
    n += 1
print(n)
`
	out, err := exec.Command(py, "-c", script, dest).CombinedOutput() //nolint:gosec // G204: a test's own interpreter.
	if err != nil {
		s.t.Fatalf("pydicom: %v\n%s", err, out)
	}
	if got := strings.TrimSpace(string(out)); got != strconv.Itoa(want) {
		s.t.Errorf("pydicom read %s archived files, want %d", got, want)
	}
}
