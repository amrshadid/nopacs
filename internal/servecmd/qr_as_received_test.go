// SPDX-License-Identifier: Apache-2.0

package servecmd_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestQueryRetrieveLeavesOutWhatIsArchivedAsReceived guards a
// Query/Retrieve block without allow_identified on a tenant that already
// holds a study archived as received, on a real server process with
// dcmtk's programs: the block is taken, and every answer leaves the study
// out. findscu at the patient, study, series and image levels is answered
// only the de-identified study's rows; getscu and movescu of the study
// archived as received send nothing, while the de-identified study is got
// and moved whole. A viewer whose title the block names, calling from
// outside its rule's range, is refused and shown in the receiver's
// refused_lately under query_retrieve. It runs on SQLite.
func TestQueryRetrieveLeavesOutWhatIsArchivedAsReceived(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a server process and dcmtk's programs; left out under -short")
	}
	scu := storescu(t)
	dcmtk := filepath.Dir(scu)
	for _, tool := range []string{"findscu", "getscu", "movescu", "storescp"} {
		if _, err := os.Stat(filepath.Join(dcmtk, tool)); err != nil {
			t.Skip("dcmtk's " + tool + " is not beside storescu")
		}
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
	const tenantName = "qrhide"
	post(t, hc, "/nopacs.v1.SettingsService/SetSetting",
		`{"setting":{"name":"storage.directory-roots","scope":{"installation":{}},"value":`+quoted("fast="+roots)+`}}`)
	post(t, hc, "/nopacs.v1.SettingsService/SetSetting",
		`{"setting":{"name":"sender.destinations","scope":{"installation":{}},"value":"127.0.0.1"}}`)
	post(t, hc, "/nopacs.v1.TenantService/CreateTenant", `{"name":"`+tenantName+`","databaseType":"DATABASE_TYPE_SQLITE"}`)
	plainPort, deidPort, movePort := freePort(t), freePort(t), freePort(t)
	ports := []int{plainPort, deidPort}
	slices.Sort(ports)
	setting := func(name, value string) {
		post(t, hc, "/nopacs.v1.SettingsService/SetSetting",
			`{"setting":{"name":"`+name+`","scope":{"tenant":"`+tenantName+`"},"value":`+quoted(value)+`}}`)
	}
	setting("receiver.ports", strconv.Itoa(ports[0])+","+strconv.Itoa(ports[1]))
	setting("receiver.allow-as-received", "true")
	post(t, hc, "/nopacs.v1.StorageService/CreateStorage", `{"tenant":"`+tenantName+`","storage":{"name":"main","directory":{"root":"fast","path":"main"}}}`)
	post(t, hc, "/nopacs.v1.ProfileService/CreateProfileVersion", `{"tenant":"`+tenantName+`","name":"research","document":{"bases":["annex-e/basic:2026d"]}}`)
	post(t, hc, "/nopacs.v1.SenderService/CreateSender", `{"tenant":"`+tenantName+`","sender":{"name":"viewer","enabled":true,`+
		`"dimse":{"host":"127.0.0.1","port":`+strconv.Itoa(movePort)+`,"calledAeTitle":"VIEWER","callingAeTitle":"ARCHIVE"}}}`)
	post(t, hc, "/nopacs.v1.ReceiverService/CreateReceiver", `{"tenant":"`+tenantName+`","receiver":{"name":"plain","enabled":true,"storage":"main",`+
		`"quietPeriod":"5s","asReceived":{},"dimse":{"port":`+strconv.Itoa(plainPort)+`,"aeTitle":"ARCHIVE","allowedCallers":{"rules":[{"callingAeTitle":"STORESCU"}]}}}}`)
	post(t, hc, "/nopacs.v1.ReceiverService/CreateReceiver", `{"tenant":"`+tenantName+`","receiver":{"name":"deid","enabled":true,"storage":"main",`+
		`"quietPeriod":"5s","profile":{"name":"research","version":1},"dimse":{"port":`+strconv.Itoa(deidPort)+`,"aeTitle":"ARCHIVE",`+
		`"allowedCallers":{"rules":[{"callingAeTitle":"STORESCU"}]}}}}`)
	waitWithin(t, "the receivers to be up", 10*time.Second, func() bool {
		return bytes.Count(post(t, hc, "/nopacs.v1.ReceiverService/ListReceivers", `{"tenant":"`+tenantName+`"}`), []byte(`"RECEIVER_STATE_UP"`)) == 2
	})

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	store := func(port int, files ...string) {
		args := []string{"-aet", "STORESCU", "-aec", "ARCHIVE", "127.0.0.1", strconv.Itoa(port)}
		for _, f := range files {
			args = append(args, filepath.Join("..", "receive", "testdata", f))
		}
		if out, err := exec.CommandContext(ctx, scu, args...).CombinedOutput(); err != nil { //nolint:gosec // G204: a test's own tool and files.
			t.Fatalf("storescu: %v\n%s", err, out)
		}
	}
	store(deidPort, ctStudy...)
	store(plainPort, "MR_small.dcm")
	waitArchived(t, hc, tenantName, len(ctStudy)+1, child)

	var studies struct {
		Studies []struct {
			PatientLabel     string `json:"patientLabel"`
			StudyInstanceUID string `json:"studyInstanceUid"`
			Receiver         string `json:"receiver"`
		} `json:"studies"`
	}
	if err := json.Unmarshal(post(t, hc, "/nopacs.v1.CatalogService/ListStudies", `{"tenant":"`+tenantName+`","pageSize":100}`), &studies); err != nil {
		t.Fatal(err)
	}
	var deidStudy, deidPatient, plainStudy, plainPatient string
	for _, s := range studies.Studies {
		switch s.Receiver {
		case "deid":
			deidStudy, deidPatient = s.StudyInstanceUID, s.PatientLabel
		case "plain":
			plainStudy, plainPatient = s.StudyInstanceUID, s.PatientLabel
		}
	}
	if deidStudy == "" || plainStudy == "" || deidPatient == plainPatient {
		t.Fatalf("the tenant holds %+v, want one study of each receiver, of two patients", studies.Studies)
	}
	var series struct {
		Series []struct {
			SeriesInstanceUID string `json:"seriesInstanceUid"`
			Receiver          string `json:"receiver"`
		} `json:"series"`
	}
	if err := json.Unmarshal(post(t, hc, "/nopacs.v1.CatalogService/ListSeries", `{"tenant":"`+tenantName+`","pageSize":100}`), &series); err != nil {
		t.Fatal(err)
	}
	plainSeries := ""
	for _, s := range series.Series {
		if s.Receiver == "plain" {
			plainSeries = s.SeriesInstanceUID
		}
	}
	if plainSeries == "" {
		t.Fatalf("no series of the receiver that archives as received: %+v", series.Series)
	}

	// The block, without allow_identified, on a tenant that holds a study
	// archived as received: taken.
	post(t, hc, "/nopacs.v1.ReceiverService/UpdateReceiver", `{"tenant":"`+tenantName+`","receiver":{"name":"deid","dimse":{"queryRetrieve":`+
		`{"find":true,"move":true,"get":true,"patientRoot":true,"studyRoot":true,"destinations":["viewer"],`+
		`"callers":[{"callingAeTitle":"FINDSCU","addressRange":"127.0.0.1/32"},{"callingAeTitle":"GETSCU","addressRange":"127.0.0.1/32"},`+
		`{"callingAeTitle":"MOVESCU","addressRange":"127.0.0.1/32"},{"callingAeTitle":"REMOTE","addressRange":"10.9.0.0/16"}]}}},"updateMask":"dimse.queryRetrieve"}`)

	work := t.TempDir()
	n := 0
	// find runs findscu with the model's flag and keys, and returns each
	// response's data set as extracted to a file.
	find := func(model string, keys ...string) [][]byte {
		t.Helper()
		n++
		dir := filepath.Join(work, "find"+strconv.Itoa(n))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		args := []string{model, "-aet", "FINDSCU", "-aec", "ARCHIVE", "-X", "-od", dir}
		for _, k := range keys {
			args = append(args, "-k", k)
		}
		args = append(args, "127.0.0.1", strconv.Itoa(deidPort))
		var out []byte
		waitWithin(t, "findscu to be answered", 20*time.Second, func() bool {
			var err error
			out, err = exec.CommandContext(ctx, filepath.Join(dcmtk, "findscu"), args...).CombinedOutput() //nolint:gosec // G204: a test's own tool.
			return err == nil
		})
		var answers [][]byte
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			b, err := os.ReadFile(filepath.Join(dir, e.Name())) // #nosec G304 -- the test's own directory.
			if err != nil {
				t.Fatal(err)
			}
			answers = append(answers, b)
		}
		t.Logf("findscu %v: %d answers\n%s", keys, len(answers), out)
		return answers
	}
	holds := func(answers [][]byte, v string) bool {
		for _, a := range answers {
			if bytes.Contains(a, []byte(v)) {
				return true
			}
		}
		return false
	}
	studyAnswers := find("-S", "QueryRetrieveLevel=STUDY", "StudyInstanceUID", "PatientID")
	if !holds(studyAnswers, deidStudy) || holds(studyAnswers, plainStudy) || holds(studyAnswers, plainPatient) {
		t.Errorf("a C-FIND of studies: %d answers; want the de-identified study and nothing of the one archived as received", len(studyAnswers))
	}
	patientAnswers := find("-P", "QueryRetrieveLevel=PATIENT", "PatientID")
	if !holds(patientAnswers, deidPatient) || holds(patientAnswers, plainPatient) {
		t.Errorf("a C-FIND of patients: %d answers; want the de-identified study's patient alone", len(patientAnswers))
	}
	if a := find("-S", "QueryRetrieveLevel=SERIES", "StudyInstanceUID="+plainStudy, "SeriesInstanceUID"); len(a) != 0 {
		t.Errorf("a C-FIND of the series of the study archived as received: %d answers, want none", len(a))
	}
	if a := find("-S", "QueryRetrieveLevel=IMAGE", "StudyInstanceUID="+plainStudy, "SeriesInstanceUID="+plainSeries, "SOPInstanceUID"); len(a) != 0 {
		t.Errorf("a C-FIND of the instances of the series archived as received: %d answers, want none", len(a))
	}
	if a := find("-S", "QueryRetrieveLevel=SERIES", "StudyInstanceUID="+deidStudy, "SeriesInstanceUID"); len(a) != 2 {
		t.Errorf("a C-FIND of the series of the de-identified study: %d answers, want its 2", len(a))
	}

	files := func(dir string) int {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, e := range entries {
			if !e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
				count++
			}
		}
		return count
	}
	get := func(study string) int {
		t.Helper()
		n++
		dir := filepath.Join(work, "get"+strconv.Itoa(n))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		out, _ := exec.CommandContext(ctx, filepath.Join(dcmtk, "getscu"), "-S", "-aet", "GETSCU", "-aec", "ARCHIVE", "-od", dir, //nolint:gosec // G204: a test's own tool.
			"-k", "QueryRetrieveLevel=STUDY", "-k", "StudyInstanceUID="+study, "127.0.0.1", strconv.Itoa(deidPort)).CombinedOutput()
		t.Logf("getscu %s:\n%s", study, out)
		return files(dir)
	}
	if got := get(plainStudy); got != 0 {
		t.Errorf("a C-GET of the study archived as received sent %d files, want none", got)
	}
	if got := get(deidStudy); got != len(ctStudy) {
		t.Errorf("a C-GET of the de-identified study sent %d files, want %d", got, len(ctStudy))
	}

	moved := filepath.Join(work, "moved")
	if err := os.MkdirAll(moved, 0o700); err != nil {
		t.Fatal(err)
	}
	scp := exec.CommandContext(ctx, filepath.Join(dcmtk, "storescp"), "-aet", "VIEWER", "-od", moved, strconv.Itoa(movePort)) //nolint:gosec // G204: a test's own tool.
	if err := scp.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = scp.Process.Kill(); _ = scp.Wait() }()
	move := func(study string) {
		t.Helper()
		out, _ := exec.CommandContext(ctx, filepath.Join(dcmtk, "movescu"), "-S", "-aet", "MOVESCU", "-aec", "ARCHIVE", "-aem", "VIEWER", //nolint:gosec // G204: a test's own tool.
			"-k", "QueryRetrieveLevel=STUDY", "-k", "StudyInstanceUID="+study, "127.0.0.1", strconv.Itoa(deidPort)).CombinedOutput()
		t.Logf("movescu %s:\n%s", study, out)
	}
	move(plainStudy)
	if got := files(moved); got != 0 {
		t.Errorf("a C-MOVE of the study archived as received sent %d files, want none", got)
	}
	move(deidStudy)
	waitWithin(t, "the de-identified study to be moved", 20*time.Second, func() bool { return files(moved) == len(ctStudy) })

	// A viewer whose title the block names, calling from outside its rule's
	// range, is refused, and the receiver's record names it under
	// Query/Retrieve, whose callers would admit it.
	if out, err := exec.CommandContext(ctx, filepath.Join(dcmtk, "findscu"), "-S", "-aet", "REMOTE", "-aec", "ARCHIVE", //nolint:gosec // G204: a test's own tool.
		"-k", "QueryRetrieveLevel=STUDY", "-k", "StudyInstanceUID", "127.0.0.1", strconv.Itoa(deidPort)).CombinedOutput(); err == nil {
		t.Errorf("findscu from outside its rule's range was answered:\n%s", out)
	}
	var shown struct {
		Receiver struct {
			RefusedLately struct {
				CallingAETitle string `json:"callingAeTitle"`
				Address        string `json:"address"`
				Service        string `json:"service"`
			} `json:"refusedLately"`
		} `json:"receiver"`
	}
	if err := json.Unmarshal(post(t, hc, "/nopacs.v1.ReceiverService/GetReceiver", `{"tenant":"`+tenantName+`","name":"deid"}`), &shown); err != nil {
		t.Fatal(err)
	}
	if r := shown.Receiver.RefusedLately; r.CallingAETitle != "REMOTE" || r.Address != "127.0.0.1" || r.Service != "query_retrieve" {
		t.Errorf("refused lately %+v, want REMOTE from 127.0.0.1 refused query_retrieve", r)
	}
}
