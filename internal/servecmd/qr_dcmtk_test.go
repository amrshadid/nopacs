// SPDX-License-Identifier: Apache-2.0

package servecmd_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// The variables of the Query/Retrieve outside check, listed in
// docs/develop/testing.md: the Python with pynetdicom and pydicom that runs
// scripts/check/qr-scu.py, and pydicom's corpus directory, whose files the
// tenant is sent, the variable the other corpus checks read.
const (
	pythonQREnv = "NOPACS_CHECK_QR_PYTHON"
	corpusQREnv = "NOPACS_PYDICOM_CORPUS"
)

// qrCorpus are the public corpus files the tenant is sent: seven instances
// of distinct studies, in explicit and implicit little endian, JPEG
// baseline and JPEG 2000, of CT, MR, ultrasound, secondary capture and
// waveform classes, so a retrieve plans several SOP classes and syntaxes.
// The corpus's RT files are left out: their file meta information names
// another instance than their data set, which a retrieve refuses as a send
// does.
var qrCorpus = []string{"CT_small.dcm", "MR_small_implicit.dcm", "waveform_ecg.dcm", "examples_overlay.dcm", "693_J2KI.dcm",
	"SC_rgb_small_odd.dcm", "examples_ybr_color.dcm"}

// TestQueryRetrieveWithDcmtk guards a DIMSE receiver's Query/Retrieve
// service against tools that are not nopacs', on a real server process: a
// tenant sent public corpus files by dcmtk's storescu, archived as received
// with the block's allow_identified, then queried by findscu and pynetdicom
// in both models and compared with a reference filter over the same files
// read by pydicom; a study moved by movescu to the listed sender and got by
// pynetdicom must come back byte for byte; the refusals (a store-only
// caller, an unknown destination, a query without its study) and
// C-CANCEL are checked (scripts/check/qr-scu.py). After it, the moves and
// gets are jobs that ended, and every operation has an audit entry that
// names the key tags and no value. Then what desktop viewers send is
// replayed (scripts/check/qr-viewers.py), Horos's C-GET without role
// selection and a compressed study got decoded by callers that take only
// Explicit VR Little Endian among it, pixels compared with pydicom's. It
// runs on SQLite, and on Postgres when its address is set.
func TestQueryRetrieveWithDcmtk(t *testing.T) {
	python, asked := os.LookupEnv(pythonQREnv)
	if !asked {
		t.Skip(pythonQREnv + " is not set; `make check-qr` runs this check with dcmtk and pynetdicom")
	}
	corpus := os.Getenv(corpusQREnv)
	if python == "" || corpus == "" {
		t.Fatal(pythonQREnv + " and " + corpusQREnv + " name an interpreter with pynetdicom and the public corpus's directory")
	}
	if testing.Short() {
		t.Skip("runs a server process and dcmtk's programs; left out under -short")
	}
	scu := storescu(t)
	cases := map[string]string{"sqlite": `"databaseType":"DATABASE_TYPE_SQLITE"`}
	if a, ok := testkit.PostgresSchema(t); ok {
		raw, _ := json.Marshal(a)
		cases["postgres"] = `"databaseType":"DATABASE_TYPE_POSTGRES","databaseAddress":` + string(raw)
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) { checkQueryRetrieve(t, python, scu, corpus, body) })
	}
}

// checkQueryRetrieve runs the check on a tenant made with the given
// CreateTenant fields.
func checkQueryRetrieve(t *testing.T, python, scu, corpus, tenantFields string) {
	t.Helper()
	work := t.TempDir()
	var paths []string
	for _, name := range qrCorpus {
		b, err := os.ReadFile(filepath.Join(corpus, name)) // #nosec G304 G703 -- a file of the public corpus the operator names.
		if err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(work, name)
		if err := os.WriteFile(p, b, 0o600); err != nil { // #nosec G703 -- a name of the test's own list, in its temporary directory.
			t.Fatal(err)
		}
		paths = append(paths, p)
	}
	// Synthetic files made from public ones, of five patients with studies
	// of several series, accession numbers, study IDs and times, so every
	// required key matches some rows and not others.
	for _, f := range testkit.SearchFiles(t, filepath.Join("..", "receive", "testdata"), 2) {
		p := filepath.Join(work, "syn-"+f.SOP+".dcm")
		if err := os.WriteFile(p, f.Bytes, 0o600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, p)
	}

	dataDir := shortDir(t)
	if _, err := run(t, nil, "init", "--data-dir", dataDir); err != nil {
		t.Fatal(err)
	}
	listen := "127.0.0.1:" + strconv.Itoa(freePort(t))
	child := startChildEnv(t, []string{childRealEnv + "=1"}, "serve", "--data-dir", dataDir, "--listen", listen)
	waitServing(t, dataDir, child)
	hc := socketClient(dataDir)
	defer hc.CloseIdleConnections()
	roots := filepath.Join(filepath.Dir(dataDir), "roots")
	if err := os.MkdirAll(roots, 0o700); err != nil {
		t.Fatal(err)
	}
	const tenantName = "qr1"
	post(t, hc, "/nopacs.v1.SettingsService/SetSetting",
		`{"setting":{"name":"storage.directory-roots","scope":{"installation":{}},"value":`+quoted("fast="+roots)+`}}`)
	post(t, hc, "/nopacs.v1.SettingsService/SetSetting",
		`{"setting":{"name":"sender.destinations","scope":{"installation":{}},"value":"127.0.0.1"}}`)
	post(t, hc, "/nopacs.v1.TenantService/CreateTenant", `{"name":"`+tenantName+`",`+tenantFields+`}`)
	port, movePort, tlsPort := freePort(t), freePort(t), freePort(t)
	ports := []int{port, tlsPort}
	slices.Sort(ports)
	post(t, hc, "/nopacs.v1.SettingsService/SetSetting",
		`{"setting":{"name":"receiver.ports","scope":{"tenant":"`+tenantName+`"},"value":"`+strconv.Itoa(ports[0])+","+strconv.Itoa(ports[1])+`"}}`)
	// The check asks many C-FINDs of one host in a minute; the bound of one
	// caller has its own tests.
	post(t, hc, "/nopacs.v1.SettingsService/SetSetting",
		`{"setting":{"name":"qr.caller-finds-per-minute","scope":{"tenant":"`+tenantName+`"},"value":"10000"}}`)
	post(t, hc, "/nopacs.v1.SettingsService/SetSetting",
		`{"setting":{"name":"receiver.allow-as-received","scope":{"tenant":"`+tenantName+`"},"value":"true"}}`)
	post(t, hc, "/nopacs.v1.StorageService/CreateStorage", `{"tenant":"`+tenantName+`","storage":{"name":"main","directory":{"root":"fast","path":"main"}}}`)
	post(t, hc, "/nopacs.v1.SenderService/CreateSender", `{"tenant":"`+tenantName+`","sender":{"name":"viewer","enabled":true,"allowIdentified":true,`+
		`"dimse":{"host":"127.0.0.1","port":`+strconv.Itoa(movePort)+`,"calledAeTitle":"VIEWER","callingAeTitle":"ARCHIVE"}}}`)
	post(t, hc, "/nopacs.v1.ReceiverService/CreateReceiver", `{"tenant":"`+tenantName+`","receiver":{"name":"scanner","enabled":true,"storage":"main",`+
		`"quietPeriod":"5s","asReceived":{},"dimse":{"port":`+strconv.Itoa(port)+`,"aeTitle":"ARCHIVE","allowedCallers":{"rules":[{"callingAeTitle":"STORESCU"}]},`+
		`"queryRetrieve":{"find":true,"move":true,"get":true,"patientRoot":true,"studyRoot":true,"allowIdentified":true,"destinations":["viewer"],`+
		`"callers":[{"callingAeTitle":"FINDSCU","addressRange":"127.0.0.1/32"},{"callingAeTitle":"MOVESCU","addressRange":"127.0.0.1/32"},`+
		`{"callingAeTitle":"GETSCU","addressRange":"127.0.0.1/32"},{"callingAeTitle":"PYNETDICOM","addressRange":"127.0.0.1/32"}]}}}}`)
	waitWithin(t, "the receiver to be up", 10*time.Second, func() bool {
		return bytes.Contains(post(t, hc, "/nopacs.v1.ReceiverService/ListReceivers", `{"tenant":"`+tenantName+`"}`), []byte(`"RECEIVER_STATE_UP"`))
	})

	spec := map[string]any{"host": "127.0.0.1", "port": port, "aet": "ARCHIVE", "dcmtk": filepath.Dir(scu), "work": work, "files": paths, "corpus": corpus,
		"labels": map[string]string{}, "move": map[string]any{"aet": "VIEWER", "port": movePort},
		"callers": map[string]string{"find": "FINDSCU", "move": "MOVESCU", "get": "GETSCU", "pynetdicom": "PYNETDICOM", "storer": "STORESCU"}}
	specFile := filepath.Join(work, "spec.json")
	writeSpec := func() {
		b, err := json.Marshal(spec)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(specFile, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeSpec()
	// Each file is sent in its own transfer syntax, its data set unchanged,
	// so the archive holds the file's own bytes and a retrieve must give
	// them back.
	script := filepath.Join("..", "..", "scripts", "check", "qr-scu.py")
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	if out, err := exec.CommandContext(ctx, python, "-I", script, "store", specFile).CombinedOutput(); err != nil { //nolint:gosec // G204: the operator's interpreter.
		t.Fatalf("storing the corpus: %v\n%s", err, out)
	}
	waitArchived(t, hc, tenantName, len(paths), child)

	var studies struct {
		Studies []struct {
			PatientLabel     string `json:"patientLabel"`
			StudyInstanceUID string `json:"studyInstanceUid"`
		} `json:"studies"`
	}
	if err := json.Unmarshal(post(t, hc, "/nopacs.v1.CatalogService/ListStudies", `{"tenant":"`+tenantName+`","pageSize":1000}`), &studies); err != nil {
		t.Fatal(err)
	}
	labels := map[string]string{}
	for _, s := range studies.Studies {
		labels[s.StudyInstanceUID] = s.PatientLabel
	}
	spec["labels"] = labels
	writeSpec()
	out, err := exec.CommandContext(ctx, python, "-I", script, specFile).CombinedOutput() //nolint:gosec // G204: the operator's interpreter.
	t.Logf("%s", out)
	if err != nil {
		var listed struct {
			Jobs []struct {
				ID string `json:"id"`
			} `json:"jobs"`
		}
		_ = json.Unmarshal(post(t, hc, "/nopacs.v1.JobService/ListJobs", `{"tenant":"`+tenantName+`","pageSize":100}`), &listed)
		for _, j := range listed.Jobs {
			t.Logf("job %s failures: %s", j.ID, post(t, hc, "/nopacs.v1.JobService/ListJobFailures", `{"tenant":"`+tenantName+`","id":"`+j.ID+`"}`))
		}
		t.Fatalf("the check with dcmtk and pynetdicom failed: %v", err)
	}
	if !strings.Contains(string(out), "; 0 differ") {
		t.Fatal("the check did not report that nothing differs")
	}
	checkQRRecords(t, hc, tenantName, labels)
	// What desktop viewers send, replayed: each check must agree; what the
	// archive does not do yet is a LIMIT line, logged, never a pass. Its
	// last part stores a study compressed in several syntaxes and gets it
	// decoded by callers that take only Explicit VR Little Endian.
	viewers := filepath.Join("..", "..", "scripts", "check", "qr-viewers.py")
	vout, err := exec.CommandContext(ctx, python, "-I", viewers, specFile).CombinedOutput() //nolint:gosec // G204: the operator's interpreter.
	t.Logf("%s", vout)
	if err != nil {
		t.Fatalf("the check of what desktop viewers send failed: %v", err)
	}
	if !strings.Contains(string(vout), "viewers: 0 differ, 0 limits") {
		t.Fatal("the check of what desktop viewers send did not report that nothing differs and no limit was met")
	}
	// The gets of the compressed study sent instances decoded: their audit
	// entries count them by the syntax they went out in.
	if body := post(t, hc, "/nopacs.v1.AuditService/ListAuditEntries", `{"scope":{"tenant":"`+tenantName+`"},"pageSize":1000}`); !bytes.Contains(body, []byte(`"transcoded":"1.2.840.10008.1.2.1=`)) {
		t.Error("no retrieve's audit entry counts the instances it sent decoded")
	}
	// The server's log names no caller's AE title and no UID of what was
	// asked for or sent: those are the job's and the audit's.
	log := child.logText()
	for _, s := range []string{"FINDSCU", "MOVESCU", "GETSCU", "PYNETDICOM", "VIEWER"} {
		if strings.Contains(log, s) {
			t.Errorf("the server's log names the AE title %s", s)
		}
	}
	for studyUID := range labels {
		if strings.Contains(log, studyUID) {
			t.Errorf("the server's log names a Study Instance UID")
		}
	}
	checkQRLongHeader(t, hc, tenantName, scu, filepath.Join(filepath.Dir(scu), "findscu"), port, corpus, work, child)
	checkQRChanges(t, hc, tenantName, filepath.Join(filepath.Dir(scu), "findscu"), port)
	checkQRTLS(t, hc, dataDir, tenantName, filepath.Join(filepath.Dir(scu), "findscu"), tlsPort)
}

// checkQRLongHeader guards an image-level C-FIND over an instance whose data
// set is longer than a series' metadata file keeps: dcmtk's storescu sends
// one (a public ultrasound file given a per-frame functional groups sequence
// of 6,000 items), and findscu asks its image's SOP Class UID and Instance
// Number, which only the instance's own file holds. The answer must carry
// the values pydicom reads from the file the long one was made of.
func checkQRLongHeader(t *testing.T, hc *http.Client, tenantName, storescu, findscu string, port int, corpus, work string, c *child) {
	t.Helper()
	const name = "examples_palette.dcm"
	b, err := os.ReadFile(filepath.Join(corpus, name)) // #nosec G304 G703 -- a file of the public corpus the operator names.
	if err != nil {
		t.Fatal(err)
	}
	h, err := header.Read(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	long := testkit.LongHeader(t, b, 6000)
	file := filepath.Join(work, "long-"+name)
	if err := os.WriteFile(file, long, 0o600); err != nil { // #nosec G703 -- the test's own directory.
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	before := archivedFiles(t, hc, tenantName)
	if out, err := exec.CommandContext(ctx, storescu, "-aet", "STORESCU", "-aec", "ARCHIVE", "127.0.0.1", strconv.Itoa(port), file).CombinedOutput(); err != nil { //nolint:gosec // G204: a test's own tool and file.
		t.Fatalf("storescu of the long header: %v\n%s", err, out)
	}
	waitArchived(t, hc, tenantName, before+1, c)
	study, _ := h.Lookup(naming.Tag(0x0020000D))
	series, _ := h.Lookup(naming.Tag(0x0020000E))
	out, err := exec.CommandContext(ctx, findscu, "-S", "-aet", "FINDSCU", "-aec", "ARCHIVE", "-v", "-k", "QueryRetrieveLevel=IMAGE", //nolint:gosec // G204: a test's own tool.
		"-k", "StudyInstanceUID="+strings.TrimSpace(study), "-k", "SeriesInstanceUID="+strings.TrimSpace(series),
		"-k", "SOPClassUID", "-k", "InstanceNumber", "127.0.0.1", strconv.Itoa(port)).CombinedOutput()
	if err != nil {
		t.Fatalf("findscu of the long header's image: %v\n%s", err, out)
	}
	// The values pydicom reads from the file, as dcmtk prints them: Ultrasound Image Storage and
	// Instance Number 24.
	for _, want := range []string{"=UltrasoundImageStorage", "[24]"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("findscu's answer for the long header's image lacks %q:\n%s", want, out)
		}
	}
}

// archivedFiles returns how many files the tenant's receptions have
// archived so far.
func archivedFiles(t *testing.T, hc *http.Client, tenantName string) int {
	t.Helper()
	var list struct {
		Receptions []struct {
			Counts struct {
				FilesArchived string `json:"filesArchived"`
			} `json:"counts"`
		} `json:"receptions"`
	}
	if err := json.Unmarshal(post(t, hc, "/nopacs.v1.ReceptionService/ListReceptions", `{"tenant":"`+tenantName+`"}`), &list); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, r := range list.Receptions {
		k, _ := strconv.Atoi(r.Counts.FilesArchived)
		n += k
	}
	return n
}

// checkQRChanges guards that a change of the running receiver's block
// takes effect at once: a caller taken off the block is refused while one
// still listed is answered, and with the block removed nobody is.
func checkQRChanges(t *testing.T, hc *http.Client, tenantName, findscu string, port int) {
	t.Helper()
	var last []byte
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("the last findscu said:\n%s", last)
		}
	})
	find := func(calling string) error {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		out, err := exec.CommandContext(ctx, findscu, "-S", "-aet", calling, "-aec", "ARCHIVE", "-k", "QueryRetrieveLevel=STUDY", "-k", "StudyInstanceUID", //nolint:gosec // G204: a test's own tool.
			"127.0.0.1", strconv.Itoa(port)).CombinedOutput()
		last = out
		return err
	}
	set := func(block string) {
		post(t, hc, "/nopacs.v1.ReceiverService/UpdateReceiver", `{"tenant":"`+tenantName+`","receiver":{"name":"scanner","dimse":{`+block+`}},`+
			`"updateMask":"dimse.queryRetrieve"}`)
	}
	set(`"queryRetrieve":{"find":true,"studyRoot":true,"allowIdentified":true,"callers":[{"callingAeTitle":"MOVESCU","addressRange":"127.0.0.1/32"}]}`)
	waitWithin(t, "the caller taken off to be refused", 20*time.Second, func() bool { return find("FINDSCU") != nil && find("MOVESCU") == nil })
	set("")
	waitWithin(t, "every query to be refused without the block", 20*time.Second, func() bool { return find("MOVESCU") != nil })
}

// waitArchived waits until the tenant's receptions are done and hold n
// files archived.
func waitArchived(t *testing.T, hc *http.Client, tenantName string, n int, c *child) {
	t.Helper()
	var list struct {
		Receptions []struct {
			Step   string `json:"step"`
			Counts struct {
				FilesArchived string `json:"filesArchived"`
			} `json:"counts"`
		} `json:"receptions"`
	}
	waitBody(t, "the receptions to be done", func() bool {
		if err := json.Unmarshal(post(t, hc, "/nopacs.v1.ReceptionService/ListReceptions", `{"tenant":"`+tenantName+`"}`), &list); err != nil {
			t.Fatal(err)
		}
		archived := 0
		for _, r := range list.Receptions {
			if r.Step == "RECEPTION_STEP_FAILED" {
				t.Fatalf("a reception failed:\n%s", c.logText())
			}
			if r.Step != "RECEPTION_STEP_DONE" {
				return false
			}
			k, _ := strconv.Atoi(r.Counts.FilesArchived)
			archived += k
		}
		return archived == n
	})
}

// checkQRRecords guards what the check left in the tenant: its moves and
// gets are jobs of their kinds, ended, with what they sent; and its audit
// holds an entry of each operation, with the caller's AE title and the key
// tags, and no Patient ID the check asked by in any of those entries.
func checkQRRecords(t *testing.T, hc *http.Client, tenantName string, labels map[string]string) {
	t.Helper()
	var jobs struct {
		Jobs []struct {
			State  string          `json:"state"`
			QrMove json.RawMessage `json:"qrMove"`
			QrGet  json.RawMessage `json:"qrGet"`
			Counts struct {
				InstancesSent string `json:"instancesSent"`
			} `json:"counts"`
		} `json:"jobs"`
	}
	if err := json.Unmarshal(post(t, hc, "/nopacs.v1.JobService/ListJobs", `{"tenant":"`+tenantName+`","pageSize":100}`), &jobs); err != nil {
		t.Fatal(err)
	}
	moves, gets := 0, 0
	for _, j := range jobs.Jobs {
		switch {
		case j.QrMove != nil:
			moves++
			if !bytes.Contains(j.QrMove, []byte(`"MOVESCU"`)) || !bytes.Contains(j.QrMove, []byte(`"viewer"`)) {
				t.Errorf("a move's job names its caller and destination: %s", j.QrMove)
			}
		case j.QrGet != nil:
			gets++
		default:
			continue
		}
		if j.State == "JOB_STATE_RUNNING" || j.State == "JOB_STATE_QUEUED" {
			t.Errorf("a retrieve's job is still %s", j.State)
		}
	}
	if moves == 0 || gets == 0 {
		t.Errorf("jobs: %d moves, %d gets; want at least one of each", moves, gets)
	}
	body := post(t, hc, "/nopacs.v1.AuditService/ListAuditEntries", `{"scope":{"tenant":"`+tenantName+`"},"pageSize":1000}`)
	for _, m := range []string{`"dimse.CFind"`, `"dimse.CMove"`, `"dimse.CGet"`, `"FINDSCU"`, `00100020`} {
		if !bytes.Contains(body, []byte(m)) {
			t.Errorf("the audit holds no %s", m)
		}
	}
	// A query's entry names its keys, never their values. Other entries
	// (a reception's end) name the study by the archive's own label as their
	// object, which is what such an entry is for; and a retrieve's entry
	// names the studies it sent by those labels in its studies detail, the
	// participants of its DICOM audit message (PS3.15 A.5.3.7), and nowhere
	// else.
	var audit struct {
		Entries []json.RawMessage `json:"entries"`
	}
	if err := json.Unmarshal(body, &audit); err != nil {
		t.Fatalf("the audit's answer: %v", err)
	}
	queries := 0
	for _, e := range audit.Entries {
		var head struct {
			Method string `json:"method"`
		}
		if err := json.Unmarshal(e, &head); err != nil {
			t.Fatalf("an audit entry: %v", err)
		}
		if !strings.HasPrefix(head.Method, "dimse.C") {
			continue
		}
		queries++
		if head.Method == "dimse.CGet" || head.Method == "dimse.CMove" {
			var entry map[string]any
			if err := json.Unmarshal(e, &entry); err != nil {
				t.Fatalf("an audit entry: %v", err)
			}
			if d, ok := entry["details"].(map[string]any); ok {
				delete(d, "studies")
			}
			out, err := json.Marshal(entry)
			if err != nil {
				t.Fatalf("an audit entry: %v", err)
			}
			e = out
		}
		for _, label := range labels {
			if bytes.Contains(e, []byte(label)) {
				t.Errorf("the audit entry of %s holds a value a query asked by: %s", head.Method, label)
			}
		}
	}
	if queries == 0 {
		t.Error("the audit holds no entry of a query or retrieve")
	}
}
