// SPDX-License-Identifier: Apache-2.0

package servecmd_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The variables of the transcoding outside check, listed in
// docs/develop/testing.md: the Python with pynetdicom, pydicom, pylibjpeg and
// Pillow that runs scripts/check/transcode.py, and pydicom's corpus
// directory, the variable the other corpus checks read.
const pythonTranscodeEnv = "NOPACS_CHECK_TRANSCODE_PYTHON"

// transcodeCorpus are the public corpus files the tenant is sent: RLE,
// JPEG-LS lossless, JPEG 2000 lossless and a two-frame RGB RLE image, each
// of a study of its own.
var transcodeCorpus = []string{"MR_small_RLE.dcm", "MR_small_jpeg_ls_lossless.dcm", "MR_small_jp2klossless.dcm", "SC_rgb_rle_2frame.dcm"}

// TestTranscodingWithOutsideTools guards lossless transcoding on a real
// server process against tools that are not NoPACs': a tenant sent
// compressed corpus files is read by a pynetdicom peer that takes only
// Explicit VR Little Endian (every instance arrives decoded with pydicom's
// samples), by one reached by a sender that never transcodes (nothing
// arrives, every instance fails syntax_not_accepted), by a STOW-RS peer that
// takes JPEG-LS lossless (an RLE instance arrives re-encoded in it, samples
// equal), and by dcmtk's getscu with its defaults (scripts/check/transcode.py).
func TestTranscodingWithOutsideTools(t *testing.T) {
	python, asked := os.LookupEnv(pythonTranscodeEnv)
	if !asked {
		t.Skip(pythonTranscodeEnv + " is not set; `make check-transcode` runs this check with dcmtk and pynetdicom")
	}
	corpus := os.Getenv(corpusQREnv)
	if python == "" || corpus == "" {
		t.Fatal(pythonTranscodeEnv + " and " + corpusQREnv + " name an interpreter with pynetdicom and the public corpus's directory")
	}
	if testing.Short() {
		t.Skip("runs a server process and dcmtk's programs; left out under -short")
	}
	scu := storescu(t)
	work := t.TempDir()
	var paths []string
	for _, name := range transcodeCorpus {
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
	const tn = "tc1"
	set := func(name, scope, value string) {
		post(t, hc, "/nopacs.v1.SettingsService/SetSetting", `{"setting":{"name":"`+name+`","scope":`+scope+`,"value":`+quoted(value)+`}}`)
	}
	set("storage.directory-roots", `{"installation":{}}`, "fast="+roots)
	set("sender.destinations", `{"installation":{}}`, "127.0.0.1")
	set("sender.allow-plain-http", `{"installation":{}}`, "true")
	post(t, hc, "/nopacs.v1.TenantService/CreateTenant", `{"name":"`+tn+`","databaseType":"DATABASE_TYPE_SQLITE"}`)
	port, evrPort, neverPort, stowPort := freePort(t), freePort(t), freePort(t), freePort(t)
	set("receiver.ports", `{"tenant":"`+tn+`"}`, strconv.Itoa(port))
	set("receiver.allow-as-received", `{"tenant":"`+tn+`"}`, "true")
	post(t, hc, "/nopacs.v1.StorageService/CreateStorage", `{"tenant":"`+tn+`","storage":{"name":"main","directory":{"root":"fast","path":"main"}}}`)
	dimse := func(name string, peerPort int, aet, extra string) {
		post(t, hc, "/nopacs.v1.SenderService/CreateSender", `{"tenant":"`+tn+`","sender":{"name":"`+name+`","enabled":true,"allowIdentified":true,`+
			`"dimse":{"host":"127.0.0.1","port":`+strconv.Itoa(peerPort)+`,"calledAeTitle":"`+aet+`","callingAeTitle":"ARCHIVE"`+extra+`}}}`)
	}
	dimse("evr", evrPort, "EVRPEER", "")
	dimse("never", neverPort, "NEVERPEER", `,"transcode":"TRANSCODE_NEVER"`)
	post(t, hc, "/nopacs.v1.SenderService/CreateSender", `{"tenant":"`+tn+`","sender":{"name":"web","enabled":true,"allowIdentified":true,`+
		`"stow":{"url":"http://127.0.0.1:`+strconv.Itoa(stowPort)+`","authentication":"STOW_AUTHENTICATION_NONE",`+
		`"acceptedSyntaxes":["1.2.840.10008.1.2.4.80","1.2.840.10008.1.2.1"]}}}`)
	post(t, hc, "/nopacs.v1.ReceiverService/CreateReceiver", `{"tenant":"`+tn+`","receiver":{"name":"scanner","enabled":true,"storage":"main",`+
		`"quietPeriod":"5s","asReceived":{},"dimse":{"port":`+strconv.Itoa(port)+`,"aeTitle":"ARCHIVE","allowedCallers":{"rules":[{"callingAeTitle":"STORESCU"}]},`+
		`"queryRetrieve":{"get":true,"studyRoot":true,"allowIdentified":true,`+
		`"callers":[{"callingAeTitle":"GETSCU","addressRange":"127.0.0.1/32"}]}}}}`)
	waitWithin(t, "the receiver to be up", 10*time.Second, func() bool {
		return bytes.Contains(post(t, hc, "/nopacs.v1.ReceiverService/ListReceivers", `{"tenant":"`+tn+`"}`), []byte(`"RECEIVER_STATE_UP"`))
	})
	const (
		evrLE = "1.2.840.10008.1.2.1"
		jls   = "1.2.840.10008.1.2.4.80"
	)
	spec := map[string]any{"host": "127.0.0.1", "port": port, "aet": "ARCHIVE", "dcmtk": filepath.Dir(scu), "work": work, "files": paths,
		"callers": map[string]string{"get": "GETSCU", "storer": "STORESCU"},
		"peers": map[string]any{
			"evr":   map[string]any{"aet": "EVRPEER", "port": evrPort, "syntax": evrLE, "takes": []string{evrLE}},
			"never": map[string]any{"aet": "NEVERPEER", "port": neverPort, "syntax": evrLE, "takes": []string{evrLE}},
			"stow":  map[string]any{"port": stowPort, "takes": []string{jls, evrLE}},
		}}
	specFile := filepath.Join(work, "spec.json")
	b, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(specFile, b, 0o600); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join("..", "..", "scripts", "check", "transcode.py")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	step := func(args ...string) {
		t.Helper()
		out, err := exec.CommandContext(ctx, python, append([]string{"-I", script}, args...)...).CombinedOutput() //nolint:gosec // G204: the operator's interpreter.
		t.Logf("%s", out)
		if err != nil {
			t.Fatalf("transcode.py %s: %v", strings.Join(args, " "), err)
		}
		if !strings.Contains(string(out), ": 0 differ") {
			t.Fatalf("transcode.py %s did not report that nothing differs", strings.Join(args, " "))
		}
	}
	step("prepare", specFile)
	step("store", specFile)
	waitArchived(t, hc, tn, len(paths), child)
	t.Cleanup(func() {
		if t.Failed() {
			var all struct {
				Jobs []struct {
					ID string `json:"id"`
				} `json:"jobs"`
			}
			t.Logf("server log: %s", child.logText())
			listing := post(t, hc, "/nopacs.v1.JobService/ListJobs", `{"tenant":"`+tn+`","pageSize":100}`)
			t.Logf("jobs: %s", listing)
			_ = json.Unmarshal(listing, &all)
			for _, j := range all.Jobs {
				t.Logf("job %s failures: %s", j.ID, post(t, hc, "/nopacs.v1.JobService/ListJobFailures", `{"tenant":"`+tn+`","id":"`+j.ID+`"}`))
			}
		}
	})

	peer := func(args ...string) func() {
		cmd := exec.Command(python, append([]string{"-I", script}, args...)...) //nolint:gosec // G204: the operator's interpreter.
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		ready := make(chan bool, 1)
		go func() {
			sc := bufio.NewScanner(out)
			ready <- sc.Scan() && sc.Text() == "ready"
			for sc.Scan() {
			}
		}()
		select {
		case ok := <-ready:
			if !ok {
				t.Fatal("a peer did not start")
			}
		case <-time.After(30 * time.Second):
			t.Fatal("a peer did not start in time")
		}
		return func() {
			_ = cmd.Process.Signal(syscall.SIGTERM)
			_ = cmd.Wait()
		}
	}
	var studies struct {
		Studies []struct {
			PatientLabel string `json:"patientLabel"`
			Label        string `json:"label"`
		} `json:"studies"`
	}
	if err := json.Unmarshal(post(t, hc, "/nopacs.v1.CatalogService/ListStudies", `{"tenant":"`+tn+`","pageSize":1000}`), &studies); err != nil {
		t.Fatal(err)
	}
	send := func(sender string) {
		for _, s := range studies.Studies {
			post(t, hc, "/nopacs.v1.JobService/CreateJob", `{"tenant":"`+tn+`","send":{"sender":"`+sender+`","patientLabel":"`+s.PatientLabel+`","studyLabel":"`+s.Label+`"}}`)
		}
	}
	jobsEnded := func(n int) {
		waitWithin(t, "the send jobs to end", 90*time.Second, func() bool {
			var listed struct {
				Jobs []struct {
					State string          `json:"state"`
					Send  json.RawMessage `json:"send"`
				} `json:"jobs"`
			}
			_ = json.Unmarshal(post(t, hc, "/nopacs.v1.JobService/ListJobs", `{"tenant":"`+tn+`","pageSize":100}`), &listed)
			ended := 0
			for _, j := range listed.Jobs {
				if j.Send != nil && j.State != "JOB_STATE_QUEUED" && j.State != "JOB_STATE_RUNNING" {
					ended++
				}
			}
			return ended >= n
		})
	}
	// A peer that takes only Explicit VR Little Endian is sent every study.
	stop := peer("peer", specFile, "evr")
	send("evr")
	jobsEnded(len(studies.Studies))
	stop()
	step("verify", specFile, "evr")
	// A sender that never transcodes sends none of them, and lists each
	// instance as refused for its syntax.
	stop = peer("peer", specFile, "never")
	send("never")
	jobsEnded(2 * len(studies.Studies))
	stop()
	step("refused", specFile, "never")
	failed := 0
	var listed struct {
		Jobs []struct {
			ID   string          `json:"id"`
			Send json.RawMessage `json:"send"`
		} `json:"jobs"`
	}
	_ = json.Unmarshal(post(t, hc, "/nopacs.v1.JobService/ListJobs", `{"tenant":"`+tn+`","pageSize":100}`), &listed)
	for _, j := range listed.Jobs {
		if bytes.Contains(j.Send, []byte(`"never"`)) {
			failed += strings.Count(string(post(t, hc, "/nopacs.v1.JobService/ListJobFailures", `{"tenant":"`+tn+`","id":"`+j.ID+`"}`)), "JOB_FAILURE_CODE_SYNTAX_NOT_ACCEPTED")
		}
	}
	if failed != len(paths) {
		t.Errorf("the sender that never transcodes listed %d instances as syntax_not_accepted, want %d", failed, len(paths))
	}
	// A STOW-RS peer that takes JPEG-LS lossless, then Explicit VR Little
	// Endian: an RLE instance arrives re-encoded in the first.
	stop = peer("stowpeer", specFile)
	send("web")
	jobsEnded(3 * len(studies.Studies))
	stop()
	step("verify", specFile, "stow")
	// dcmtk's getscu with its defaults.
	step("get", specFile)
}
