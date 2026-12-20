// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/disc"
)

// approveRig is the admin rig with series to download and package, a STOW-RS
// receiver that lists the key (counting what reaches it), a folder holding a
// scan and a disc, saved contexts, and an "nopacs mcp" started on all of it.
type approveRig struct {
	m      *mcpClient
	r      *rig
	folder string
	env    map[string]string
	stowed *atomic.Int64
}

func newApproveRig(t *testing.T) *approveRig {
	t.Helper()
	r := changeRig(t)
	archiveSeries(r, 1, 2)
	searchRows(r, 1)
	r.fake.StrictPackages()
	var stowed atomic.Int64
	r.fake.DICOMwebHandler = func(w http.ResponseWriter, _ *http.Request) {
		stowed.Add(1)
		http.Error(w, "not expected", http.StatusInternalServerError)
	}
	r.fake.CreateReceiver("lab1", &v1.Receiver{Name: "upload", Enabled: true, Storage: "main", QuietPeriod: durationpb.New(60 * time.Second),
		Type: &v1.Receiver_Stow{Stow: &v1.StowReceiver{KeyIds: []string{"k00000000001"}, MaxRequestBytes: 64 << 20}}})
	folder := t.TempDir()
	src := func(n string) string { return filepath.Join("..", "receive", "testdata", n) }
	b, err := os.ReadFile(src("ct2n-6293.dcm"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(folder, "scans"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "scans", "a.dcm"), b, 0o600); err != nil { // #nosec G703 -- a fixed name in the test's temporary directory.
		t.Fatal(err)
	}
	disc.Make(t, filepath.Join(folder, "cd-01"), []disc.File{
		{ID: "DICOM/P0000001/S0000001/R0000001/I0000001", Source: src("ct2n-6293.dcm")},
		{ID: "DICOM/P0000001/S0000001/R0000001/I0000002", Source: src("ct2n-6924.dcm")},
	})
	env := map[string]string{"NOPACS_CONFIG": filepath.Join(t.TempDir(), "contexts.json")}
	addContext(t, env, r, "first")
	addContext(t, env, r, "second")
	for k, v := range r.env {
		env[k] = v
	}
	m := startMCPArgs(t, env, func() time.Time { return fixedNow }, "--folder", folder)
	return &approveRig{m: m, r: r, folder: folder, env: env, stowed: &stowed}
}

// elicitedCall calls a tool as a client that declares elicitation does, with
// the answer to the question it was asked; it returns the question's message
// and the final result.
func (a *approveRig) elicitedCall(t *testing.T, tool, args, token, action string) (string, map[string]any) {
	t.Helper()
	m := a.m
	res := m.modernCall(tool, withToken(args, token), "")["result"].(map[string]any)
	inputs, _ := res["inputRequests"].(map[string]any)
	q, _ := inputs["approve"].(map[string]any)
	params, _ := q["params"].(map[string]any)
	msg, _ := params["message"].(string)
	if res["resultType"] != "input_required" || q["method"] != "elicitation/create" || msg == "" {
		t.Fatalf("%s: the call was not put to the person: %v", tool, res)
	}
	state := res["requestState"].(string)
	return msg, m.modernCall(tool, withToken(args, token), fmt.Sprintf(`,"requestState":%q,"inputResponses":{"approve":%s}`, state, action))["result"].(map[string]any)
}

// TestMCPEveryChangeAsksThePerson guards that each tool that writes a file,
// sends data or changes the archive puts its confirmed call to the person in
// the client's window: a decline, a cancel and an accept of "no" each
// change nothing, spend the token and are answered as a refusal; the question
// holds no path, label or value; and an accept makes the change.
func TestMCPEveryChangeAsksThePerson(t *testing.T) {
	a := newApproveRig(t)
	notMade := func(procedure string) func() bool {
		return func() bool { return a.r.fake.LastRequest(procedure) == nil }
	}
	cases := []struct {
		name, tool, args string
		unchanged        func() bool
	}{
		{"download", "download_data", `{"tenant":"lab1","refs":["pat-p/stu-1"],"name":"first"}`, func() bool {
			entries, _ := os.ReadDir(a.folder)
			for _, e := range entries {
				if e.Name() == "first" {
					return false
				}
			}
			return true
		}},
		{"upload files", "upload_files", `{"tenant":"lab1","path":"scans"}`, func() bool { return a.stowed.Load() == 0 }},
		{"upload selection", "upload_selection", `{"tenant":"lab1","path":"cd-01"}`, func() bool { return a.stowed.Load() == 0 }},
		{"package create", "manage_packages", `{"action":"dataset package create","args":["lab1","pat-p/stu-1/ser-1"]}`, notMade("/nopacs.v1.DownloadService/CreatePackage")},
		{"package revoke", "manage_packages", `{"action":"dataset package revoke","args":["lab1","pkg_0001"]}`, notMade("/nopacs.v1.DownloadService/RevokePackage")},
		{"contexts switch", "contexts", `{"action":"context use","args":["second"]}`, func() bool {
			return !strings.Contains(runWith(map[string]string{"NOPACS_CONFIG": a.env["NOPACS_CONFIG"]}, "context", "list", "--json").stdout, `"current": "second"`)
		}},
		{"setting", "manage_settings", `{"action":"setting set","args":["test.retention","30d"],"flags":{"tenant":"lab1"}}`, func() bool {
			return strings.Contains(fmt.Sprint(a.m.toolDoc("manage_settings", `{"action":"setting get","args":["test.retention"],"flags":{"tenant":"lab1"}}`)["answer"]), "365d")
		}},
		{"receiver", "manage_receivers", `{"action":"receiver update","args":["lab1","scanner1"],"flags":{"quiet-period":"2m"}}`, notMade("/nopacs.v1.ReceiverService/UpdateReceiver")},
		{"retention rule", "manage_retention", `{"action":"retention rule create","args":["lab1","seven-years"],"flags":{"keep-at-least":"7y","action":"review"}}`, notMade("/nopacs.v1.RetentionService/CreateRetentionRule")},
		{"quarantine release", "manage_quarantine", `{"action":"quarantine release","args":["lab1","q-0001"],"flags":{"reason":"checked by hand"}}`, notMade("/nopacs.v1.QuarantineService/ReleaseQuarantinedFile")},
		{"study link create", "manage_study_links", `{"action":"study link create","args":["lab1","pat-p/stu-1"]}`, notMade("/nopacs.v1.StudyLinkService/CreateStudyLink")},
		{"study link revoke", "manage_study_links", `{"action":"study link revoke","args":["lab1","slink0001"]}`, notMade("/nopacs.v1.StudyLinkService/RevokeStudyLink")},
	}
	for _, c := range cases {
		for _, action := range []string{`{"action":"decline"}`, `{"action":"cancel"}`, `{"action":"accept","content":{"approve":false}}`} {
			preview := a.m.toolDoc(c.tool, c.args)
			token, _ := preview["confirmToken"].(string)
			if token == "" {
				t.Fatalf("%s: no token: %v", c.name, preview)
			}
			msg, res := a.elicitedCall(t, c.tool, c.args, token, action)
			text := res["content"].([]any)[0].(map[string]any)["text"].(string)
			if res["isError"] != true || !strings.Contains(text, "nothing was changed or sent") {
				t.Errorf("%s %s: %v", c.name, action, res)
			}
			for _, secret := range []string{a.folder, "pat-p", "stu-1", "ser-1", "seven-years", "checked by hand", "q-0001", "scanner1", "30d", token} {
				if strings.Contains(msg, secret) {
					t.Errorf("%s: the question holds %q: %s", c.name, secret, msg)
				}
			}
			if !c.unchanged() {
				t.Errorf("%s %s: something changed", c.name, action)
			}
			if again, isErr := a.m.tool(c.tool, withToken(c.args, token)); !isErr || !strings.Contains(again, "already used") {
				t.Errorf("%s %s left the token good: %q", c.name, action, again)
			}
		}
	}

	// An accept makes the change.
	token := a.m.toolDoc("download_data", cases[0].args)["confirmToken"].(string)
	msg, res := a.elicitedCall(t, "download_data", cases[0].args, token, `{"action":"accept","content":{"approve":true}}`)
	if res["isError"] == true || !strings.Contains(msg, "2 files") {
		t.Errorf("an accepted download: %q, %v", msg, res)
	}
	if got := readTree(t, filepath.Join(a.folder, "first")); len(got) != 2 {
		t.Errorf("the download wrote %d files, want 2", len(got))
	}
	set := cases[6].args
	token = a.m.toolDoc("manage_settings", set)["confirmToken"].(string)
	if _, res = a.elicitedCall(t, "manage_settings", set, token, `{"action":"accept","content":{"approve":true}}`); res["isError"] == true {
		t.Errorf("an accepted change: %v", res)
	}
	if got := a.m.toolDoc("manage_settings", `{"action":"setting get","args":["test.retention"],"flags":{"tenant":"lab1"}}`); !strings.Contains(fmt.Sprint(got["answer"]), "30d") {
		t.Errorf("the accepted setting was not made: %v", got)
	}
	a.m.close()
}
