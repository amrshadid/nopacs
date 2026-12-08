// SPDX-License-Identifier: Apache-2.0

package servecmd_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/testkit"
)

// The variable of the rejection notes outside check, listed in
// docs/develop/testing.md: the Python with highdicom, pynetdicom, pydicom
// and dicomweb-client that runs scripts/check/rejections.py. The corpus is
// NOPACS_PYDICOM_CORPUS's.
const pythonRejectionEnv = "NOPACS_CHECK_REJECTION_PYTHON"

// rejStudy is a synthetic study the script wrote.
type rejStudy struct {
	Study string `json:"study"`
	Files []struct {
		Path   string `json:"path"`
		Series string `json:"series"`
		Sop    string `json:"sop"`
	} `json:"files"`
}

// paths returns the files' paths, those of the given indexes when any are
// given.
func (s rejStudy) paths(at ...int) []string {
	var out []string
	for i, f := range s.Files {
		if len(at) == 0 || slices.Contains(at, i) {
			out = append(out, f.Path)
		}
	}
	return out
}

// sops returns the files' SOP Instance UIDs, those of the given indexes when
// any are given.
func (s rejStudy) sops(at ...int) []string {
	var out []string
	for i, f := range s.Files {
		if len(at) == 0 || slices.Contains(at, i) {
			out = append(out, f.Sop)
		}
	}
	return out
}

// rejNote is a rejection note the script wrote.
type rejNote struct {
	Path, Study, Series, Sop string
}

// rejRig is the server, its tenant and the script the check drives.
type rejRig struct {
	t                         *testing.T
	ctx                       context.Context
	hc                        *http.Client
	python, script, corpus    string
	work, findscu, dicomweb   string
	key                       string
	tenant                    string
	plain, deid, other, qport int
	child                     *child
	dataDir, roots            string
}

// py runs one mode of the script and decodes its JSON into out.
func (r *rejRig) py(out any, args ...string) {
	r.t.Helper()
	cmd := exec.CommandContext(r.ctx, r.python, append([]string{"-I", r.script}, args...)...) //nolint:gosec // G204: the operator's interpreter.
	cmd.Env = append(os.Environ(), "NOPACS_DICOMWEB_KEY="+r.key)
	b, err := cmd.Output()
	if err != nil {
		var stderr []byte
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			stderr = ee.Stderr
		}
		r.t.Fatalf("rejections.py %s: %v\n%s\n%s", args[0], err, b, stderr)
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			r.t.Fatalf("rejections.py %s: %v\n%s", args[0], err, b)
		}
	}
}

// study writes a study of series × per instances.
func (r *rejRig) study(name string, series, per int) rejStudy {
	var s rejStudy
	r.py(&s, "study", filepath.Join(r.corpus, "CT_small.dcm"), filepath.Join(r.work, name), strconv.Itoa(series), strconv.Itoa(per))
	return s
}

// note writes a rejection note of the code naming files.
func (r *rejRig) note(code string, files ...string) rejNote {
	var n rejNote
	r.py(&n, append([]string{"note", filepath.Join(r.work, "notes"), code}, files...)...)
	return n
}

// store sends files to a receiver's port from calling and requires each
// answered Success, as a rejection's sender is told (CONFORMANCE.md).
func (r *rejRig) store(port int, calling string, files ...string) {
	r.t.Helper()
	var got []struct {
		Status *int `json:"status"`
	}
	r.py(&got, append([]string{"store", strconv.Itoa(port), calling}, files...)...)
	if len(got) != len(files) {
		r.t.Fatalf("C-STORE answered %d files of %d", len(got), len(files))
	}
	for i, g := range got {
		if g.Status == nil || *g.Status != 0 {
			r.t.Fatalf("C-STORE of file %d answered %v, want 0000", i, g.Status)
		}
	}
}

// visible returns the study's SOP Instance UIDs a DICOMweb search answers,
// requiring a WADO-RS retrieve to bring back the same set.
func (r *rejRig) visible(study string) []string {
	r.t.Helper()
	var got struct{ Search, Retrieve []string }
	r.py(&got, "qido", r.dicomweb, study)
	if !slices.Equal(got.Search, got.Retrieve) {
		r.t.Errorf("study %s: QIDO-RS answers %v, WADO-RS brings %v", study, got.Search, got.Retrieve)
	}
	return got.Search
}

// findCount returns NumberOfStudyRelatedInstances dcmtk's findscu is
// answered for the study at the plain receiver's Q/R, -1 when no study
// matches.
func (r *rejRig) findCount(study string) int {
	r.t.Helper()
	out, err := exec.CommandContext(r.ctx, r.findscu, "-S", "-aet", "FINDSCU", "-aec", "ARCHIVE", "-k", "QueryRetrieveLevel=STUDY", //nolint:gosec // G204: a test's own tool.
		"-k", "StudyInstanceUID="+study, "-k", "NumberOfStudyRelatedInstances", "127.0.0.1", strconv.Itoa(r.qport)).CombinedOutput()
	if err != nil {
		r.t.Fatalf("findscu: %v\n%s", err, out)
	}
	m := regexp.MustCompile(`\(0020,1208\) IS \[(\d+) ?\]`).FindSubmatch(out)
	if m == nil {
		r.t.Logf("findscu answered no count for %s:\n%s", study, out)
		return -1
	}
	n, _ := strconv.Atoi(string(m[1]))
	return n
}

// rejection is a rejection as the API answers it.
type rejection struct {
	ID            string   `json:"id"`
	Title         string   `json:"title"`
	State         string   `json:"state"`
	NoteUID       string   `json:"noteInstanceUid"`
	IgnoredReason string   `json:"ignoredReason"`
	CorrectionIDs []string `json:"correctionIds"`
	Counts        []struct {
		Outcome string `json:"outcome"`
		Count   string `json:"count"`
	} `json:"counts"`
}

// count returns how many targets ended in outcome (its short name).
func (j rejection) count(outcome string) int {
	for _, c := range j.Counts {
		if c.Outcome == "REJECTION_OUTCOME_"+outcome {
			n, _ := strconv.Atoi(c.Count)
			return n
		}
	}
	return 0
}

// rejectionOf waits until the note's rejection reaches a state other than
// applying and returns it; noteUID is the note's SOP Instance UID as the
// archive holds it ("" for the newest rejection at a receiver that
// de-identifies).
func (r *rejRig) rejectionOf(noteUID string, settled func(rejection) bool) rejection {
	r.t.Helper()
	var found rejection
	waitWithin(r.t, "the rejection of "+noteUID+" to settle", 90*time.Second, func() bool {
		var list struct {
			Rejections []rejection `json:"rejections"`
		}
		if err := json.Unmarshal(post(r.t, r.hc, "/nopacs.v1.RejectionService/ListRejections", `{"tenant":"`+r.tenant+`","pageSize":1000}`), &list); err != nil {
			r.t.Fatal(err)
		}
		for _, j := range list.Rejections {
			if j.NoteUID == noteUID || noteUID == "" {
				found = j
				return settled(j)
			}
		}
		return false
	})
	return found
}

// done reports whether a rejection has ended its work.
func done(j rejection) bool {
	return j.State == "REJECTION_STATE_APPLIED" || j.State == "REJECTION_STATE_IGNORED" || j.State == "REJECTION_STATE_UNDONE"
}

// waitVisible waits until the study's visible instances are want, in any
// order.
func (r *rejRig) waitVisible(what, study string, want []string) {
	r.t.Helper()
	want = slices.Clone(want)
	slices.Sort(want)
	var got []string
	deadline := time.Now().Add(60 * time.Second)
	for {
		got = r.visible(study)
		if slices.Equal(got, want) {
			return
		}
		if time.Now().After(deadline) {
			r.t.Fatalf("%s: study %s shows %v, want %v\n%s", what, study, got, want, r.child.stderr.String())
		}
		time.Sleep(time.Second)
	}
}

// TestRejectionNotesWithHighdicom guards rejection notes (IHE IOCM RAD-66)
// against tools that are not NoPACs, on a real server process: notes built
// by highdicom and sent by pynetdicom from a listed caller hide (or, for
// 113039, delete) what they name, as DICOMweb search and retrieve and dcmtk
// findscu then answer; a note from an unlisted caller, at a receiver with no
// policy or of a title not enabled changes nothing and is audited refused;
// at a receiver that de-identifies the original UIDs hide the archived
// ones, and no original is found in any file, the log, the events or the
// audit; a note before its images hides them as they arrive and names the
// ones that never come not_found; a re-send of a rejected instance is
// quarantined was_rejected, archived again after a 113039 purge; undo by
// command and by a 131360 note shows every instance again, and undo after
// a purge is refused; a held study records held and hides nothing; a
// reference to another study or receiver is refused per target. It runs on
// SQLite, and on Postgres when its address is set.
func TestRejectionNotesWithHighdicom(t *testing.T) {
	python, asked := os.LookupEnv(pythonRejectionEnv)
	if !asked {
		t.Skip(pythonRejectionEnv + " is not set; `make check-rejections` runs this check with highdicom")
	}
	corpus := os.Getenv(corpusQREnv)
	if python == "" || corpus == "" {
		t.Fatal(pythonRejectionEnv + " and " + corpusQREnv + " name an interpreter with highdicom and the public corpus's directory")
	}
	if testing.Short() {
		t.Skip("runs a server process and highdicom; left out under -short")
	}
	scu := filepath.Join(filepath.Dir(storescu(t)), "findscu")
	cases := map[string]string{"sqlite": `"databaseType":"DATABASE_TYPE_SQLITE"`}
	if a, ok := testkit.PostgresSchema(t); ok {
		raw, _ := json.Marshal(a)
		cases["postgres"] = `"databaseType":"DATABASE_TYPE_POSTGRES","databaseAddress":` + string(raw)
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			r := startRejectionRig(t, python, corpus, scu, body)
			checkRejections(t, r, name == "sqlite")
		})
	}
}

// startRejectionRig starts the server with a tenant and three receivers:
// plain (as received, a rejection policy of every title, Q/R find), deid
// (de-identifies, a policy of quality, retention and withdrawal only) and
// other (as received, no policy).
func startRejectionRig(t *testing.T, python, corpus, findscu, tenantFields string) *rejRig {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	t.Cleanup(cancel)
	r := &rejRig{t: t, ctx: ctx, python: python, corpus: corpus, findscu: findscu, work: t.TempDir(), tenant: "rej1",
		script: filepath.Join("..", "..", "scripts", "check", "rejections.py")}
	r.dataDir = shortDir(t)
	if _, err := run(t, nil, "init", "--data-dir", r.dataDir); err != nil {
		t.Fatal(err)
	}
	listen := "127.0.0.1:" + strconv.Itoa(freePort(t))
	r.child = startChildEnv(t, []string{childRealEnv + "=1"}, "serve", "--data-dir", r.dataDir, "--listen", listen)
	waitServing(t, r.dataDir, r.child)
	r.hc = socketClient(r.dataDir)
	t.Cleanup(r.hc.CloseIdleConnections)
	r.roots = filepath.Join(filepath.Dir(r.dataDir), "roots")
	if err := os.MkdirAll(r.roots, 0o700); err != nil {
		t.Fatal(err)
	}
	r.dicomweb = "http://" + listen + "/tenants/" + r.tenant + "/dicom-web"
	post(t, r.hc, "/nopacs.v1.SettingsService/SetSetting",
		`{"setting":{"name":"storage.directory-roots","scope":{"installation":{}},"value":`+quoted("fast="+r.roots)+`}}`)
	post(t, r.hc, "/nopacs.v1.TenantService/CreateTenant", `{"name":"`+r.tenant+`",`+tenantFields+`}`)
	r.plain, r.deid, r.other = freePort(t), freePort(t), freePort(t)
	r.qport = r.plain
	ports := []int{r.plain, r.deid, r.other}
	slices.Sort(ports)
	setting := func(name, value string) {
		post(t, r.hc, "/nopacs.v1.SettingsService/SetSetting", `{"setting":{"name":"`+name+`","scope":{"tenant":"`+r.tenant+`"},"value":`+quoted(value)+`}}`)
	}
	setting("receiver.ports", strconv.Itoa(ports[0])+","+strconv.Itoa(ports[1])+","+strconv.Itoa(ports[2]))
	setting("receiver.allow-as-received", "true")
	post(t, r.hc, "/nopacs.v1.StorageService/CreateStorage", `{"tenant":"`+r.tenant+`","storage":{"name":"main","directory":{"root":"fast","path":"main"}}}`)
	post(t, r.hc, "/nopacs.v1.ProfileService/CreateProfileVersion", `{"tenant":"`+r.tenant+`","name":"research","document":{"bases":["annex-e/basic:2026d"]}}`)
	var made struct {
		Key    struct{ ID string } `json:"key"`
		Secret string              `json:"secret"`
	}
	if err := json.Unmarshal(post(t, r.hc, "/nopacs.v1.AccessService/CreateKey", `{"holder":"rejection check"}`), &made); err != nil || made.Secret == "" {
		t.Fatalf("CreateKey: %v", err)
	}
	post(t, r.hc, "/nopacs.v1.AccessService/SetGrant", `{"keyId":"`+made.Key.ID+`","scope":{"tenant":"`+r.tenant+`"},"role":"ROLE_READER"}`)
	r.key = made.Secret
	callers := `"allowedCallers":{"rules":[{"callingAeTitle":"STORESCU"},{"callingAeTitle":"STRANGER"}]}`
	all := `"REJECTION_TITLE_QUALITY","REJECTION_TITLE_PATIENT_SAFETY","REJECTION_TITLE_INCORRECT_WORKLIST_ENTRY","REJECTION_TITLE_RETENTION_EXPIRED","REJECTION_TITLE_WITHDRAWN"`
	receiver := func(name string, port int, how, extra string) {
		post(t, r.hc, "/nopacs.v1.ReceiverService/CreateReceiver", `{"tenant":"`+r.tenant+`","receiver":{"name":"`+name+`","enabled":true,"storage":"main",`+
			`"quietPeriod":"5s",`+how+`,"dimse":{"port":`+strconv.Itoa(port)+`,"aeTitle":"ARCHIVE",`+callers+extra+`}}}`)
	}
	receiver("plain", r.plain, `"asReceived":{}`,
		`,"queryRetrieve":{"find":true,"studyRoot":true,"allowIdentified":true,"callers":[{"callingAeTitle":"FINDSCU","addressRange":"127.0.0.1/32"}]}`+
			`,"rejections":{"callers":["STORESCU@127.0.0.1/32"],"titles":[`+all+`],"scope":"REJECTION_SCOPE_RECEIVER","beforeStorage":"20s"}`)
	receiver("deid", r.deid, `"profile":{"name":"research","version":1}`,
		`,"rejections":{"callers":["STORESCU@127.0.0.1/32"],"titles":["REJECTION_TITLE_QUALITY","REJECTION_TITLE_RETENTION_EXPIRED","REJECTION_TITLE_WITHDRAWN"]}`)
	receiver("other", r.other, `"asReceived":{}`, "")
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("held files: %s", post(t, r.hc, "/nopacs.v1.QuarantineService/ListQuarantinedFiles", `{"tenant":"`+r.tenant+`"}`))
			t.Logf("receptions: %s", post(t, r.hc, "/nopacs.v1.ReceptionService/ListReceptions", `{"tenant":"`+r.tenant+`","pageSize":5}`))
			t.Logf("rejections: %s", post(t, r.hc, "/nopacs.v1.RejectionService/ListRejections", `{"tenant":"`+r.tenant+`"}`))
		}
	})
	waitWithin(t, "the receivers to be up", 20*time.Second, func() bool {
		return bytes.Count(post(t, r.hc, "/nopacs.v1.ReceiverService/ListReceivers", `{"tenant":"`+r.tenant+`"}`), []byte(`"RECEIVER_STATE_UP"`)) == 3
	})
	return r
}

// archived sends files and waits until the tenant has archived n files in
// all.
func (r *rejRig) archived(port int, n int, files ...string) {
	r.t.Helper()
	r.store(port, "STORESCU", files...)
	r.waitArchived(n)
}

// waitArchived waits until every reception of the tenant has ended, done
// or quarantined (a re-sent rejected instance), and n files are archived in
// all.
func (r *rejRig) waitArchived(n int) {
	r.t.Helper()
	var list struct {
		Receptions []struct {
			Step   string `json:"step"`
			Counts struct {
				FilesArchived string `json:"filesArchived"`
			} `json:"counts"`
		} `json:"receptions"`
	}
	waitWithin(r.t, "the receptions to end", 90*time.Second, func() bool {
		if err := json.Unmarshal(post(r.t, r.hc, "/nopacs.v1.ReceptionService/ListReceptions", `{"tenant":"`+r.tenant+`","pageSize":1000}`), &list); err != nil {
			r.t.Fatal(err)
		}
		archived := 0
		for _, x := range list.Receptions {
			switch x.Step {
			case "RECEPTION_STEP_FAILED":
				r.t.Fatalf("a reception failed:\n%s", r.child.stderr.String())
			case "RECEPTION_STEP_DONE", "RECEPTION_STEP_QUARANTINED":
			default:
				return false
			}
			k, _ := strconv.Atoi(x.Counts.FilesArchived)
			archived += k
		}
		return archived == n
	})
}

// studies returns the patient label of each archived study, by its Study
// Instance UID as the archive holds it.
func (r *rejRig) studies() map[string]string {
	r.t.Helper()
	var list struct {
		Studies []struct {
			PatientLabel     string `json:"patientLabel"`
			StudyInstanceUID string `json:"studyInstanceUid"`
		} `json:"studies"`
	}
	if err := json.Unmarshal(post(r.t, r.hc, "/nopacs.v1.CatalogService/ListStudies", `{"tenant":"`+r.tenant+`","pageSize":1000}`), &list); err != nil {
		r.t.Fatal(err)
	}
	out := map[string]string{}
	for _, s := range list.Studies {
		out[s.StudyInstanceUID] = s.PatientLabel
	}
	return out
}

// quarantined returns the reasons of the tenant's held files.
func (r *rejRig) quarantined() []string {
	r.t.Helper()
	var held struct {
		Files []struct {
			Reason string `json:"reason"`
		} `json:"files"`
	}
	if err := json.Unmarshal(post(r.t, r.hc, "/nopacs.v1.QuarantineService/ListQuarantinedFiles", `{"tenant":"`+r.tenant+`"}`), &held); err != nil {
		r.t.Fatal(err)
	}
	var out []string
	for _, f := range held.Files {
		out = append(out, f.Reason)
	}
	return out
}

// concat joins lists into one.
func concat(lists ...[]string) []string {
	var out []string
	for _, l := range lists {
		out = append(out, l...)
	}
	return out
}
