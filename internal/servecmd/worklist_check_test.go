// SPDX-License-Identifier: Apache-2.0

package servecmd_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/testkit"
)

// The variable of the worklist and MPPS outside check, listed in
// docs/develop/testing.md: the Python with pynetdicom and pydicom that runs
// scripts/check/worklist-scu.py. The corpus is NOPACS_PYDICOM_CORPUS's;
// dcmtk's findscu and wlmscpfs are NOPACS_DCMTK's.
const pythonWorklistEnv = "NOPACS_CHECK_WORKLIST_PYTHON"

// wlStepSpec is one synthetic scheduled procedure step of the check: an
// invented patient, an order and its SPS item.
type wlStepSpec struct {
	name, id, accession, station, modality, date, time, sps, studyUID string
}

// wlSteps are the check's worklist: ten invented steps on four stations
// and one with no station, a name outside ASCII among them. The study of
// step 0 is CT_small.dcm's, of step 4 MR_small.dcm's (filled by the check),
// so the images the check sends are those steps' studies.
var wlSteps = []wlStepSpec{
	{"DOE^JOHN", "P001", "A001", "CT1", "CT", "20261201", "093000", "SPS000", ""},
	{"DOE^JANE", "P002", "A002", "CT1", "CT", "20261201", "173000", "SPS001", "2.25.1110000000000000000000000002"},
	{"SMITH^ANNA", "P003", "A003", "CT1", "CT", "20261202", "093000", "SPS002", "2.25.1110000000000000000000000003"},
	{"MÜLLER^JÖRG", "P004", "A004", "CT1", "CT", "20261202", "140000", "SPS003", "2.25.1110000000000000000000000004"},
	{"BROWN^BOB", "P005", "A005", "MR1", "MR", "20261201", "110000", "SPS004", ""},
	{"GREEN^EVE", "P006", "A006", "MR1", "MR", "20261202", "120000", "SPS005", "2.25.1110000000000000000000000006"},
	{"WHITE^AL", "P007", "A007", "MR2", "MR", "20261203", "080000", "SPS006", "2.25.1110000000000000000000000007"},
	{"BLACK^CY", "P008", "A008", "MR2", "MR", "20261203", "160000", "SPS007", "2.25.1110000000000000000000000008"},
	{"GRAY^DI", "P009", "A009", "CT2", "CT", "20261201", "100000", "SPS008", "2.25.1110000000000000000000000009"},
	{"KING^ED", "P010", "A010", "", "CT", "20261204", "090000", "SPS009", "2.25.1110000000000000000000000010"},
}

// dicomJSON returns a step as DICOM JSON (PS3.18 F.2).
func (s wlStepSpec) dicomJSON() map[string]any {
	str := func(vr, v string) map[string]any {
		if v == "" {
			return map[string]any{"vr": vr}
		}
		return map[string]any{"vr": vr, "Value": []string{v}}
	}
	item := map[string]any{"00080060": str("CS", s.modality), "00400002": str("DA", s.date), "00400003": str("TM", s.time),
		"00400009": str("SH", s.sps), "00400007": str("LO", "invented procedure"), "00400001": str("AE", s.station),
		"00400006": map[string]any{"vr": "PN", "Value": []map[string]string{{"Alphabetic": "TECH^ONE"}}}}
	return map[string]any{
		"00080005": str("CS", "ISO_IR 192"),
		"00100010": map[string]any{"vr": "PN", "Value": []map[string]string{{"Alphabetic": s.name}}},
		"00100020": str("LO", s.id), "00080050": str("SH", s.accession), "00401001": str("SH", "R"+s.id),
		"00100030": str("DA", "19700101"), "00100040": str("CS", "O"), "0020000D": str("UI", s.studyUID),
		// dcmtk's wlmscpfs answers only a step that holds the type 1 return
		// keys, a Requested Procedure Description among them.
		"00321060": str("LO", "invented requested procedure"),
		"00400100": map[string]any{"vr": "SQ", "Value": []map[string]any{item}},
	}
}

// wlFind is what scripts/check/worklist-scu.py prints of one query.
type wlFind struct {
	Refused      *string                     `json:"refused"`
	Status       *int                        `json:"status"`
	Pending      []int                       `json:"pending"`
	Answers      []map[string]map[string]any `json:"answers"`
	ErrorComment *string                     `json:"error_comment"`
}

// ids returns the Patient IDs the answers hold, sorted.
func (f wlFind) ids() []string {
	var out []string
	for _, a := range f.Answers {
		if v, ok := a["00100020"]["Value"].([]any); ok && len(v) > 0 {
			out = append(out, fmt.Sprint(v[0]))
		}
	}
	slices.Sort(out)
	return out
}

// wlMPPS is what the script prints of one MPPS scenario.
type wlMPPS struct {
	Refused *string `json:"refused"`
	Ops     []struct {
		Status       *int    `json:"status"`
		ErrorID      *int    `json:"error_id"`
		ErrorComment *string `json:"error_comment"`
		Missing      []int   `json:"missing"`
		Offending    []int   `json:"offending"`
		UID          *string `json:"uid"`
	} `json:"ops"`
}

// wlUIDs are a corpus file's placing UIDs, as the script reads them.
type wlUIDs struct {
	Study, Series, SOP, Class string
}

// TestWorklistWithPynetdicom guards a DIMSE receiver's Modality Worklist
// and MPPS services (PS3.4 Annexes K and F) against tools that are not
// NoPACs', on a real server process: a synthetic worklist made through
// WorklistService is queried by pynetdicom (the station filter, single
// value keys, combined start date and time, names without regard to case
// and a space as "^", the empty SPS item answered whole, a step with no
// station, Latin-1 answers, C-CANCEL, A700 past worklist.max-matches, a
// caller not listed and one admitted only to store) and by dcmtk's findscu
// with dcmtk's own example queries and IHE RAD-5's, compared with dcmtk's
// wlmscpfs serving the same steps as .wl files; MPPS by pynetdicom (an
// N-CREATE with and without a UID, an intermediate and a final N-SET, every
// refusal status with its detail, a discontinued one with reason 110514);
// the steps follow their MPPS; study_completed comes once the images an
// MPPS names arrive after its final N-SET, through a receiver that archives
// as received and one that de-identifies, whose originals are then in no
// file of the data directory (the SQLite database among them) or the
// storage and not in the server's log. Every N-CREATE and N-SET has its
// durable audit entry and no entry holds a value. It runs on SQLite, and
// on Postgres when its address is set.
func TestWorklistWithPynetdicom(t *testing.T) {
	python, asked := os.LookupEnv(pythonWorklistEnv)
	if !asked {
		t.Skip(pythonWorklistEnv + " is not set; `make check-worklist` runs this check with pynetdicom and dcmtk")
	}
	corpus := os.Getenv(corpusQREnv)
	if python == "" || corpus == "" {
		t.Fatal(pythonWorklistEnv + " and " + corpusQREnv + " name an interpreter with pynetdicom and the public corpus's directory")
	}
	if testing.Short() {
		t.Skip("runs a server process, pynetdicom and dcmtk; left out under -short")
	}
	cases := map[string]string{"sqlite": `"databaseType":"DATABASE_TYPE_SQLITE"`}
	if a, ok := testkit.PostgresSchema(t); ok {
		raw, _ := json.Marshal(a)
		cases["postgres"] = `"databaseType":"DATABASE_TYPE_POSTGRES","databaseAddress":` + string(raw)
	}
	for name, fields := range cases {
		t.Run(name, func(t *testing.T) {
			w := newWorklistSite(t, python, corpus, fields)
			w.queries(t)
			w.compareWithDcmtk(t)
			w.mppsFlows(t)
			w.originalsNowhere(t)
			w.audit(t)
			w.cancel(t)
		})
	}
}

// worklistSite is the check's server, tenant and files.
type worklistSite struct {
	python, script, work string
	dataDir, roots       string
	child                *child
	hc                   *http.Client
	plainPort, deidPort  int
	ct, mr               string
	uids                 map[string]wlUIDs
	spec                 map[string]any
}

// worklistTenant is the check's tenant.
const worklistTenant = "wl1"

// newWorklistSite starts a server with a tenant of two receivers, each with
// a worklist block, its database made with the CreateTenant fields given,
// and makes the worklist through the API.
func newWorklistSite(t *testing.T, python, corpus, tenantFields string) *worklistSite {
	t.Helper()
	w := &worklistSite{python: python, script: filepath.Join("..", "..", "scripts", "check", "worklist-scu.py"), work: t.TempDir()}
	for _, name := range []string{"CT_small.dcm", "MR_small.dcm"} {
		b, err := os.ReadFile(filepath.Join(corpus, name)) // #nosec G304 G703 -- a file of the public corpus the operator names.
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(w.work, name), b, 0o600); err != nil { // #nosec G703 -- the test's own temporary directory.
			t.Fatal(err)
		}
	}
	w.ct, w.mr = filepath.Join(w.work, "CT_small.dcm"), filepath.Join(w.work, "MR_small.dcm")
	var raw map[string]struct {
		Study  string `json:"study"`
		Series string `json:"series"`
		SOP    string `json:"sop"`
		Class  string `json:"class"`
	}
	out, err := exec.Command(python, "-I", w.script, "uids", w.ct, w.mr).Output() //nolint:gosec // G204: the operator's interpreter.
	if err != nil || json.Unmarshal(out, &raw) != nil {
		t.Fatalf("reading the corpus's UIDs: %v %s", err, out)
	}
	w.uids = map[string]wlUIDs{}
	for k, v := range raw {
		w.uids[k] = wlUIDs{Study: v.Study, Series: v.Series, SOP: v.SOP, Class: v.Class}
	}
	steps := slices.Clone(wlSteps)
	steps[0].studyUID, steps[4].studyUID = w.uids["CT_small.dcm"].Study, w.uids["MR_small.dcm"].Study

	w.dataDir = shortDir(t)
	if _, err := run(t, nil, "init", "--data-dir", w.dataDir); err != nil {
		t.Fatal(err)
	}
	listen := "127.0.0.1:" + strconv.Itoa(freePort(t))
	w.child = startChildEnv(t, []string{childRealEnv + "=1"}, "serve", "--data-dir", w.dataDir, "--listen", listen)
	waitServing(t, w.dataDir, w.child)
	w.hc = socketClient(w.dataDir)
	t.Cleanup(w.hc.CloseIdleConnections)
	w.roots = filepath.Join(filepath.Dir(w.dataDir), "roots")
	if err := os.MkdirAll(w.roots, 0o700); err != nil {
		t.Fatal(err)
	}
	hc := w.hc
	post(t, hc, "/nopacs.v1.SettingsService/SetSetting",
		`{"setting":{"name":"storage.directory-roots","scope":{"installation":{}},"value":`+quoted("fast="+w.roots)+`}}`)
	post(t, hc, "/nopacs.v1.TenantService/CreateTenant", `{"name":"`+worklistTenant+`",`+tenantFields+`}`)
	w.plainPort, w.deidPort = freePort(t), freePort(t)
	ports := []int{w.plainPort, w.deidPort}
	slices.Sort(ports)
	w.setting(t, "receiver.ports", strconv.Itoa(ports[0])+","+strconv.Itoa(ports[1]))
	w.setting(t, "receiver.allow-as-received", "true")
	w.setting(t, "worklist.max-matches", "8")
	post(t, hc, "/nopacs.v1.StorageService/CreateStorage", `{"tenant":"`+worklistTenant+`","storage":{"name":"main","directory":{"root":"fast","path":"main"}}}`)
	post(t, hc, "/nopacs.v1.ProfileService/CreateProfileVersion", `{"tenant":"`+worklistTenant+`","name":"research","document":{"bases":["annex-e/basic:2026d"]}}`)
	post(t, hc, "/nopacs.v1.ReceiverService/CreateReceiver", `{"tenant":"`+worklistTenant+`","receiver":{"name":"plain","enabled":true,"storage":"main",`+
		`"quietPeriod":"5s","asReceived":{},"dimse":{"port":`+strconv.Itoa(w.plainPort)+`,"aeTitle":"ARCHIVE","allowedCallers":{"rules":[{"callingAeTitle":"STORESCU"}]},`+
		`"worklist":{"find":true,"mpps":true,"callers":[{"rule":{"callingAeTitle":"CT1","addressRange":"127.0.0.1/32"}},`+
		`{"rule":{"callingAeTitle":"ALLSEE","addressRange":"127.0.0.1/32"},"stations":["*"]},`+
		`{"rule":{"callingAeTitle":"FINDSCU","addressRange":"127.0.0.1/32"},"stations":["*"]}]}}}}`)
	post(t, hc, "/nopacs.v1.ReceiverService/CreateReceiver", `{"tenant":"`+worklistTenant+`","receiver":{"name":"deid","enabled":true,"storage":"main",`+
		`"quietPeriod":"5s","profile":{"name":"research","version":1},"dimse":{"port":`+strconv.Itoa(w.deidPort)+`,"aeTitle":"ARCHIVE",`+
		`"allowedCallers":{"rules":[{"callingAeTitle":"STORESCU"}]},`+
		`"worklist":{"mpps":true,"callers":[{"rule":{"callingAeTitle":"SCANNER2","addressRange":"127.0.0.1/32"},"stations":["*"]}]}}}}`)
	waitWithin(t, "the receivers to be up", 10*time.Second, func() bool {
		return bytes.Count(post(t, hc, "/nopacs.v1.ReceiverService/ListReceivers", `{"tenant":"`+worklistTenant+`"}`), []byte(`"RECEIVER_STATE_UP"`)) == 2
	})
	var stepJSON []map[string]any
	for _, s := range steps {
		j := s.dicomJSON()
		stepJSON = append(stepJSON, j)
		b, _ := json.Marshal(j)
		post(t, hc, "/nopacs.v1.WorklistService/CreateStep", `{"tenant":"`+worklistTenant+`","attributes":`+quoted(string(b))+`}`)
	}
	w.spec = map[string]any{"host": "127.0.0.1", "port": w.plainPort, "aet": "ARCHIVE", "storer": "STORESCU", "steps": stepJSON}
	return w
}

// setting sets a setting on the tenant.
func (w *worklistSite) setting(t *testing.T, name, value string) {
	t.Helper()
	post(t, w.hc, "/nopacs.v1.SettingsService/SetSetting",
		`{"setting":{"name":"`+name+`","scope":{"tenant":"`+worklistTenant+`"},"value":`+quoted(value)+`}}`)
}

// writeSpec writes the spec with port and the extra fields, and returns its
// path.
func (w *worklistSite) writeSpec(t *testing.T, name string, port int, extra map[string]any) string {
	t.Helper()
	spec := map[string]any{}
	for k, v := range w.spec {
		spec[k] = v
	}
	spec["port"] = port
	for k, v := range extra {
		spec[k] = v
	}
	b, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(w.work, name+".json")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// runScript runs the script and decodes its line into out.
func (w *worklistSite) runScript(t *testing.T, out any, args ...string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	b, err := exec.CommandContext(ctx, w.python, append([]string{"-I", w.script}, args...)...).Output() //nolint:gosec // G204: the operator's interpreter.
	t.Logf("%s: %s", strings.Join(args, " "), b)
	if err != nil {
		t.Fatalf("%s: %v", strings.Join(args, " "), err)
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			t.Fatalf("%s: %v", strings.Join(args, " "), err)
		}
	}
}

// originalsNowhere guards the join through de-identification: no UID of
// MR_small.dcm as sent (its study, series and instance, which the MPPS at
// the receiver that de-identifies named) is in any file of the data
// directory or the storage, nor in the server's log; the UIDs of
// CT_small.dcm, archived as received, are, so the search reads what it
// must.
func (w *worklistSite) originalsNowhere(t *testing.T) {
	t.Helper()
	mr, ct := w.uids["MR_small.dcm"], w.uids["CT_small.dcm"]
	originals := []string{mr.Study, mr.Series, mr.SOP}
	log := w.child.stderr.String()
	for _, u := range originals {
		if strings.Contains(log, u) {
			t.Errorf("the server's log names a UID MR_small.dcm was sent with")
		}
	}
	found := false
	for _, dir := range []string{w.dataDir, w.roots} {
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
					t.Errorf("%s holds a UID MR_small.dcm was sent with", p)
				}
			}
			found = found || bytes.Contains(b, []byte(ct.SOP))
			return nil
		})
	}
	if !found {
		t.Error("no file searched holds a UID archived as received: the search read nothing it should")
	}
}

// audit guards the audit entries the check left: each N-CREATE and N-SET
// is a durable entry with the MPPS's record id and its statuses before and
// after, each worklist query a read with its keys' tags and counts, each
// refused caller a refusal; no entry holds a value of a step or a UID.
func (w *worklistSite) audit(t *testing.T) {
	t.Helper()
	var entries struct {
		Entries []struct {
			Method  string            `json:"method"`
			Outcome string            `json:"outcome"`
			Details map[string]string `json:"details"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(post(t, w.hc, "/nopacs.v1.AuditService/ListAuditEntries", `{"scope":{"tenant":"`+worklistTenant+`"},"pageSize":1000}`), &entries); err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, e := range entries.Entries {
		if !strings.HasPrefix(e.Method, "dimse.") {
			continue
		}
		counts[e.Method+" "+e.Outcome]++
		for k, v := range e.Details {
			if strings.Count(v, ".") > 4 || strings.Contains(v, "DOE") || strings.Contains(v, "P00") || strings.Contains(v, "A00") {
				t.Errorf("the entry of %s holds %s=%q, which reads as a value", e.Method, k, v)
			}
		}
		if e.Method == "dimse.NSet" && e.Outcome == "AUDIT_OUTCOME_DONE" && (e.Details["mpps"] == "" || e.Details["new_status"] == "") {
			t.Errorf("an N-SET's entry names no MPPS or status: %v", e.Details)
		}
		if (e.Method == "dimse.NSet" || e.Method == "dimse.NCreate") && e.Outcome == "AUDIT_OUTCOME_REFUSED" && e.Details["status"] == "" {
			t.Errorf("a refused %s's entry names no status: %v", e.Method, e.Details)
		}
		if e.Method == "dimse.CFind" && e.Details["station_refused"] == "true" {
			counts["station_refused"]++
		}
	}
	// The query naming a station the caller may not see (station_other)
	// says so; the N-CREATE of a UID kept (0111) and the N-SETs after the
	// final one (0110) and of a UID not kept (0112) are refusals.
	if counts["dimse.NCreate AUDIT_OUTCOME_DONE"] < 3 || counts["dimse.NSet AUDIT_OUTCOME_DONE"] < 4 || counts["dimse.CFind AUDIT_OUTCOME_DONE"] < 10 ||
		counts["dimse.Associate AUDIT_OUTCOME_REFUSED"] < 1 || counts["station_refused"] < 1 ||
		counts["dimse.NCreate AUDIT_OUTCOME_REFUSED"] < 1 || counts["dimse.NSet AUDIT_OUTCOME_REFUSED"] < 2 {
		t.Errorf("audit entries: %v", counts)
	}
}
