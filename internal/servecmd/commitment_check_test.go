// SPDX-License-Identifier: Apache-2.0

package servecmd_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/testkit"
)

// The variable of the storage commitment outside check, listed in
// docs/develop/testing.md: the Python with pynetdicom and pydicom that runs
// scripts/check/commitment-scu.py. The corpus is NOPACS_PYDICOM_CORPUS's.
const pythonCommitEnv = "NOPACS_CHECK_COMMIT_PYTHON"

// commitPlain and commitDeid are the public corpus files each receiver is
// sent: of distinct studies and SOP Instance UIDs, so no UID the receiver
// that de-identifies is sent is held as received by the other.
var (
	commitPlain = []string{"SC_rgb_small_odd.dcm", "examples_ybr_color.dcm", "waveform_ecg.dcm"}
	commitDeid  = []string{"CT_small.dcm", "MR_small.dcm"}
)

// commitAnswer is what scripts/check/commitment-scu.py prints of one request.
type commitAnswer struct {
	Status          *int       `json:"status"`
	Refused         *string    `json:"refused"`
	References      [][]string `json:"references"`
	ResponseSeconds float64    `json:"response_seconds"`
	Report          *struct {
		Came               string  `json:"came"`
		Seconds            float64 `json:"seconds"`
		EventType          int     `json:"event_type"`
		TransactionMatches bool    `json:"transaction_matches"`
		Committed          [][]any `json:"committed"`
		Failed             [][]any `json:"failed"`
		Error              string  `json:"error"`
	} `json:"report"`
}

// TestStorageCommitmentWithPynetdicom guards a DIMSE receiver's Storage
// Commitment service (PS3.4 Annex J) against a requestor that is not
// NoPACs', on a real server process: public corpus files stored by
// pynetdicom and archived are all reported committed, by an N-EVENT-REPORT
// of event type 1 on a new association to the listed sender of the
// requestor's AE title; a held instance asked about under another SOP
// class is reported failed with 0119H; a request naming one more UID the archive never
// received is reported after commitment.timeout with that UID failed
// (0112H) and the others committed (event type 2); a receiver that
// de-identifies answers on the request's own association within its wait,
// naming each instance by the UID the requestor sent, and a request there
// its wait does not decide is acknowledged at once and reported on the
// same association when the wait ends; afterwards no
// file of the data directory, the storage or the server's log holds any of
// those UIDs; a caller not listed is refused its association, and a caller
// admitted only to store is refused the class. Every request and report
// has its audit entry. It runs on SQLite, and on Postgres when its address
// is set.
func TestStorageCommitmentWithPynetdicom(t *testing.T) {
	python, asked := os.LookupEnv(pythonCommitEnv)
	if !asked {
		t.Skip(pythonCommitEnv + " is not set; `make check-commitment` runs this check with pynetdicom")
	}
	corpus := os.Getenv(corpusQREnv)
	if python == "" || corpus == "" {
		t.Fatal(pythonCommitEnv + " and " + corpusQREnv + " name an interpreter with pynetdicom and the public corpus's directory")
	}
	if testing.Short() {
		t.Skip("runs a server process and pynetdicom; left out under -short")
	}
	cases := map[string]string{"sqlite": `"databaseType":"DATABASE_TYPE_SQLITE"`}
	if a, ok := testkit.PostgresSchema(t); ok {
		raw, _ := json.Marshal(a)
		cases["postgres"] = `"databaseType":"DATABASE_TYPE_POSTGRES","databaseAddress":` + string(raw)
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) { checkCommitment(t, python, corpus, body, name == "sqlite") })
	}
}

// checkCommitment runs the check on a tenant made with the given
// CreateTenant fields; grep says the tenant's database is in the data
// directory, where its files are searched for the UIDs as received.
func checkCommitment(t *testing.T, python, corpus, tenantFields string, grep bool) {
	t.Helper()
	work := t.TempDir()
	copyCorpus := func(names []string) []string {
		var out []string
		for _, name := range names {
			b, err := os.ReadFile(filepath.Join(corpus, name)) // #nosec G304 G703 -- a file of the public corpus the operator names.
			if err != nil {
				t.Fatal(err)
			}
			p := filepath.Join(work, name)
			if err := os.WriteFile(p, b, 0o600); err != nil { // #nosec G703 -- a name of the test's own list, in its temporary directory.
				t.Fatal(err)
			}
			out = append(out, p)
		}
		return out
	}
	plainFiles, deidFiles := copyCorpus(commitPlain), copyCorpus(commitDeid)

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
	const tenantName = "commit1"
	post(t, hc, "/nopacs.v1.SettingsService/SetSetting",
		`{"setting":{"name":"storage.directory-roots","scope":{"installation":{}},"value":`+quoted("fast="+roots)+`}}`)
	post(t, hc, "/nopacs.v1.SettingsService/SetSetting",
		`{"setting":{"name":"sender.destinations","scope":{"installation":{}},"value":"127.0.0.1"}}`)
	post(t, hc, "/nopacs.v1.TenantService/CreateTenant", `{"name":"`+tenantName+`",`+tenantFields+`}`)
	plainPort, deidPort, reportPort := freePort(t), freePort(t), freePort(t)
	ports := []int{plainPort, deidPort}
	slices.Sort(ports)
	setting := func(name, value string) {
		post(t, hc, "/nopacs.v1.SettingsService/SetSetting",
			`{"setting":{"name":"`+name+`","scope":{"tenant":"`+tenantName+`"},"value":`+quoted(value)+`}}`)
	}
	setting("receiver.ports", strconv.Itoa(ports[0])+","+strconv.Itoa(ports[1]))
	setting("receiver.allow-as-received", "true")
	setting("commitment.timeout", "1m")
	post(t, hc, "/nopacs.v1.StorageService/CreateStorage", `{"tenant":"`+tenantName+`","storage":{"name":"main","directory":{"root":"fast","path":"main"}}}`)
	post(t, hc, "/nopacs.v1.ProfileService/CreateProfileVersion", `{"tenant":"`+tenantName+`","name":"research","document":{"bases":["annex-e/basic:2026d"]}}`)
	post(t, hc, "/nopacs.v1.SenderService/CreateSender", `{"tenant":"`+tenantName+`","sender":{"name":"modality","enabled":true,`+
		`"dimse":{"host":"127.0.0.1","port":`+strconv.Itoa(reportPort)+`,"calledAeTitle":"MODALITY","callingAeTitle":"ARCHIVE"}}}`)
	post(t, hc, "/nopacs.v1.ReceiverService/CreateReceiver", `{"tenant":"`+tenantName+`","receiver":{"name":"plain","enabled":true,"storage":"main",`+
		`"quietPeriod":"5s","asReceived":{},"dimse":{"port":`+strconv.Itoa(plainPort)+`,"aeTitle":"ARCHIVE","allowedCallers":{"rules":[{"callingAeTitle":"STORESCU"}]},`+
		`"commitment":{"callers":[{"callingAeTitle":"MODALITY","addressRange":"127.0.0.1/32"}],"destinations":["modality"]}}}}`)
	post(t, hc, "/nopacs.v1.ReceiverService/CreateReceiver", `{"tenant":"`+tenantName+`","receiver":{"name":"deid","enabled":true,"storage":"main",`+
		`"quietPeriod":"5s","profile":{"name":"research","version":1},"dimse":{"port":`+strconv.Itoa(deidPort)+`,"aeTitle":"ARCHIVE",`+
		`"allowedCallers":{"rules":[{"callingAeTitle":"STORESCU"}]},`+
		`"commitment":{"callers":[{"callingAeTitle":"SCANNER2","addressRange":"127.0.0.1/32"}],"wait":"30s"}}}}`)
	waitWithin(t, "the receivers to be up", 10*time.Second, func() bool {
		return bytes.Count(post(t, hc, "/nopacs.v1.ReceiverService/ListReceivers", `{"tenant":"`+tenantName+`"}`), []byte(`"RECEIVER_STATE_UP"`)) == 2
	})

	script := filepath.Join("..", "..", "scripts", "check", "commitment-scu.py")
	specFor := func(name string, port int, files []string, requests map[string]any) string {
		b, err := json.Marshal(map[string]any{"host": "127.0.0.1", "port": port, "aet": "ARCHIVE", "storer": "STORESCU", "files": files, "requests": requests})
		if err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(work, name+".json")
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	missing := "2.25.987654321987654321987654321"
	plainSpec := specFor("plain", plainPort, plainFiles, map[string]any{
		"all":        map[string]any{"calling": "MODALITY", "on": "new", "report_port": reportPort, "references": commitPlain, "wait": 60},
		"missing":    map[string]any{"calling": "MODALITY", "on": "new", "report_port": reportPort, "references": commitPlain[:1], "missing": []string{missing}, "wait": 150},
		"otherclass": map[string]any{"calling": "MODALITY", "on": "new", "report_port": reportPort, "references": commitPlain[:1], "other_class": commitPlain[1:2], "wait": 60},
		"stranger":   map[string]any{"calling": "STRANGER", "on": "association", "references": commitPlain[:1], "wait": 5},
		"storer":     map[string]any{"calling": "STORESCU", "on": "association", "references": commitPlain[:1], "wait": 5},
	})
	deidSpec := specFor("deid", deidPort, deidFiles, map[string]any{
		"own":  map[string]any{"calling": "SCANNER2", "on": "association", "references": commitDeid, "wait": 45},
		"late": map[string]any{"calling": "SCANNER2", "on": "association", "references": commitDeid[:1], "missing": []string{missing}, "wait": 60},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	for _, spec := range []string{plainSpec, deidSpec} {
		if out, err := exec.CommandContext(ctx, python, "-I", script, "store", spec).CombinedOutput(); err != nil { //nolint:gosec // G204: the operator's interpreter.
			t.Fatalf("storing the corpus: %v\n%s", err, out)
		}
	}
	waitArchived(t, hc, tenantName, len(plainFiles)+len(deidFiles), child)

	ask := func(spec, request string) commitAnswer {
		t.Helper()
		out, err := exec.CommandContext(ctx, python, "-I", script, "ask", spec, request).Output() //nolint:gosec // G204: the operator's interpreter.
		t.Logf("%s: %s", request, out)
		if err != nil {
			t.Fatalf("the request %s: %v", request, err)
		}
		var a commitAnswer
		if err := json.Unmarshal(out, &a); err != nil {
			t.Fatalf("the request %s: %v", request, err)
		}
		return a
	}
	refs := func(rows [][]any) [][]string {
		out := [][]string{}
		for _, r := range rows {
			out = append(out, []string{r[0].(string), r[1].(string)})
		}
		return out
	}

	all := ask(plainSpec, "all")
	switch {
	case all.Status == nil || *all.Status != 0 || all.Report == nil:
		t.Fatalf("the request of every instance was not acknowledged and reported: %+v", all)
	case all.Report.Came != "new" || all.Report.EventType != 1 || !all.Report.TransactionMatches || len(all.Report.Failed) != 0:
		t.Errorf("the report of every instance came %q, event type %d, transaction matched %v, %d failed; want a new association, 1, true, none",
			all.Report.Came, all.Report.EventType, all.Report.TransactionMatches, len(all.Report.Failed))
	case !reflect.DeepEqual(refs(all.Report.Committed), all.References):
		t.Errorf("committed %v, want every reference asked %v", all.Report.Committed, all.References)
	}

	// A held instance asked about under another SOP class than the one it
	// was stored with is a Class / Instance conflict (PS3.4 J.3.3): failed
	// 0119H, reported with the class the request named, the rest committed.
	other := ask(plainSpec, "otherclass")
	switch {
	case other.Status == nil || *other.Status != 0 || other.Report == nil:
		t.Fatalf("the request naming another class was not acknowledged and reported: %+v", other)
	case other.Report.EventType != 2 || len(other.Report.Failed) != 1 || len(other.Report.Committed) != 1:
		t.Errorf("the report naming another class: event type %d, failed %v, committed %v; want 2, one failed, one committed",
			other.Report.EventType, other.Report.Failed, other.Report.Committed)
	case other.Report.Failed[0][0] != other.References[1][0] || other.Report.Failed[0][1] != other.References[1][1] || other.Report.Failed[0][2] != float64(0x0119):
		t.Errorf("failed %v, want %v failed 0119H", other.Report.Failed[0], other.References[1])
	}

	own := ask(deidSpec, "own")
	switch {
	case own.Status == nil || *own.Status != 0 || own.Report == nil:
		t.Fatalf("the request at the receiver that de-identifies was not acknowledged and reported: %+v", own)
	case own.Report.Came != "association" || own.Report.EventType != 1 || len(own.Report.Failed) != 0:
		t.Errorf("the report at the receiver that de-identifies came %q, event type %d, %d failed; want the association, 1, none",
			own.Report.Came, own.Report.EventType, len(own.Report.Failed))
	case !reflect.DeepEqual(refs(own.Report.Committed), own.References):
		t.Errorf("committed %v, want the requestor's own UIDs %v", own.Report.Committed, own.References)
	}

	// A request the block's wait does not decide at once is acknowledged at
	// once, and its report follows on the same association when the wait
	// ends, the UID never received failed: the requestor is not left
	// waiting for its N-ACTION's response.
	late := ask(deidSpec, "late")
	switch {
	case late.Status == nil || *late.Status != 0 || late.Report == nil:
		t.Fatalf("the request decided at the wait's end was not acknowledged and reported: %+v", late)
	case late.ResponseSeconds > 2:
		t.Errorf("the N-ACTION's response came after %.1f s, want at once", late.ResponseSeconds)
	case late.Report.Came != "association" || late.Report.Seconds < 25:
		t.Errorf("the report came %q after %.1f s, want the association, at the 30 s wait's end", late.Report.Came, late.Report.Seconds)
	case late.Report.EventType != 2 || len(late.Report.Failed) != 1 || late.Report.Failed[0][1] != missing || late.Report.Failed[0][2] != float64(0x0112):
		t.Errorf("the report decided at the wait's end: event type %d, failed %v; want 2 and %s failed 0112H", late.Report.EventType, late.Report.Failed, missing)
	}

	if a := ask(plainSpec, "stranger"); a.Refused == nil || *a.Refused != "association" {
		t.Errorf("a caller no rule lists: %+v, want its association refused", a)
	}
	if a := ask(plainSpec, "storer"); a.Refused == nil || *a.Refused != "context" {
		t.Errorf("a caller admitted only to store: %+v, want the class refused", a)
	}

	start := time.Now()
	miss := ask(plainSpec, "missing")
	switch {
	case miss.Status == nil || *miss.Status != 0 || miss.Report == nil:
		t.Fatalf("the request with a UID never received was not acknowledged and reported: %+v", miss)
	case time.Since(start) < 50*time.Second:
		t.Errorf("the report with a UID never received came after %v, before commitment.timeout", time.Since(start))
	case miss.Report.EventType != 2 || len(miss.Report.Failed) != 1 || miss.Report.Failed[0][1] != missing || miss.Report.Failed[0][2] != float64(0x0112):
		t.Errorf("the report with a UID never received: event type %d, failed %v; want 2 and %s failed 0112H", miss.Report.EventType, miss.Report.Failed, missing)
	case !reflect.DeepEqual(refs(miss.Report.Committed), miss.References[:1]):
		t.Errorf("committed %v, want the stored one %v", miss.Report.Committed, miss.References[:1])
	}

	checkCommitmentAudit(t, hc, tenantName)
	// No UID the receiver that de-identifies was sent is kept anywhere the
	// server writes: the request's own values are sealed until the report
	// is sent and removed then.
	var originals []string
	for _, r := range own.References {
		originals = append(originals, r[1])
	}
	log := child.stderr.String()
	for _, u := range originals {
		if strings.Contains(log, u) {
			t.Errorf("the server's log names a SOP Instance UID the requestor sent")
		}
	}
	if grep {
		// The search reads what it must: a UID archived as received by the
		// other receiver is found in the files it reads.
		found := false
		for _, dir := range []string{dataDir, roots} {
			_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() || d.Type()&fs.ModeSocket != 0 {
					return nil
				}
				b, err := os.ReadFile(p) // #nosec G304 G122 -- the test's own data directory.
				if err != nil {
					return nil
				}
				for _, u := range originals {
					if bytes.Contains(b, []byte(u)) {
						t.Errorf("%s holds a SOP Instance UID the requestor sent to the receiver that de-identifies", p)
					}
				}
				found = found || bytes.Contains(b, []byte(all.References[0][1]))
				return nil
			})
		}
		if !found {
			t.Error("no file searched holds a UID archived as received: the search read nothing it should")
		}
	}
}

// checkCommitmentAudit guards the audit entries the check left: each
// request taken and each report sent is an entry of its own, written
// durably with the commitment's id and counts, and naming no UID.
func checkCommitmentAudit(t *testing.T, hc *http.Client, tenantName string) {
	t.Helper()
	var entries struct {
		Entries []struct {
			Method  string            `json:"method"`
			Outcome string            `json:"outcome"`
			Details map[string]string `json:"details"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(post(t, hc, "/nopacs.v1.AuditService/ListAuditEntries", `{"scope":{"tenant":"`+tenantName+`"},"pageSize":1000}`), &entries); err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, e := range entries.Entries {
		if !strings.HasPrefix(e.Method, "dimse.N") {
			continue
		}
		counts[e.Method+" "+e.Outcome]++
		for k, v := range e.Details {
			if strings.Count(v, ".") > 4 {
				t.Errorf("the entry of %s holds %s=%q, which reads as a UID", e.Method, k, v)
			}
		}
	}
	if counts["dimse.NAction AUDIT_OUTCOME_DONE"] != 5 || counts["dimse.NEventReport AUDIT_OUTCOME_DONE"] != 5 {
		t.Errorf("audit entries of requests and reports: %v; want five of each done (all, otherclass, missing, own, late)", counts)
	}
}
