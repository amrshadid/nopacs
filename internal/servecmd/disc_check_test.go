// SPDX-License-Identifier: Apache-2.0

package servecmd_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/cli"
	"github.com/amrshadid/nopacs/internal/cli/client"
)

// discPythonEnv names the Python, with pydicom, that runs
// scripts/check/disc-instances.py; listed in docs/develop/testing.md.
const discPythonEnv = "NOPACS_CHECK_DISC_PYTHON"

// discInstance is what disc-instances.py says of one DICOM file.
type discInstance struct {
	SHA256 string `json:"sha256"`
	Study  string `json:"study"`
	Pixels string `json:"pixels"`
	Path   string `json:"path"`
}

// discInstances reads the DICOM files under folder with pydicom, by SOP
// Instance UID.
func discInstances(t *testing.T, python, folder string) map[string]discInstance {
	t.Helper()
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "check", "disc-instances.py"))
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.CommandContext(t.Context(), python, "-I", script, folder).Output() //nolint:gosec // G204: the operator's interpreter and a test's own folder.
	if err != nil {
		var ee *exec.ExitError
		if ok := asExit(err, &ee); ok {
			t.Fatalf("disc-instances.py %s: %v\n%s", folder, err, ee.Stderr)
		}
		t.Fatal(err)
	}
	got := map[string]discInstance{}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("disc-instances.py: %v\n%s", err, out)
	}
	return got
}

// asExit says whether err is an *exec.ExitError.
func asExit(err error, target **exec.ExitError) bool {
	ee, ok := err.(*exec.ExitError) //nolint:errorlint // exec.Command returns it directly.
	if ok {
		*target = ee
	}
	return ok
}

// addTenant makes a tenant with a storage and a STOW-RS receiver "web" that
// lists the key keyID, archiving as received, or with a profile when deid.
func (s *stowSite) addTenant(name, keyID string, deid bool) {
	s.t.Helper()
	post(s.t, s.hc, "/nopacs.v1.TenantService/CreateTenant", `{"name":"`+name+`","databaseType":"DATABASE_TYPE_SQLITE"}`)
	post(s.t, s.hc, "/nopacs.v1.StorageService/CreateStorage", `{"tenant":"`+name+`","storage":{"name":"main","directory":{"root":"fast","path":"main"}}}`)
	post(s.t, s.hc, "/nopacs.v1.AccessService/SetGrant", `{"keyId":"`+keyID+`","scope":{"tenant":"`+name+`"},"role":"ROLE_WRITER"}`)
	how := `"asReceived":{}`
	if deid {
		post(s.t, s.hc, "/nopacs.v1.ProfileService/CreateProfileVersion", `{"tenant":"`+name+`","name":"research","document":{"bases":["annex-e/basic:2026d"]}}`)
		how = `"profile":{"name":"research","version":1}`
	} else {
		post(s.t, s.hc, "/nopacs.v1.SettingsService/SetSetting",
			`{"setting":{"name":"receiver.allow-as-received","scope":{"tenant":"`+name+`"},"value":"true"}}`)
	}
	post(s.t, s.hc, "/nopacs.v1.ReceiverService/CreateReceiver", `{"tenant":"`+name+`","receiver":{"name":"web","enabled":true,"storage":"main",`+
		`"quietPeriod":"5s",`+how+`,"stow":{"keyIds":["`+keyID+`"]}}}`)
	waitWithin(s.t, "the stow receiver of "+name+" to be up", 20*time.Second, func() bool {
		return bytes.Contains(post(s.t, s.hc, "/nopacs.v1.ReceiverService/ListReceivers", `{"tenant":"`+name+`"}`), []byte(`"RECEIVER_STATE_UP"`))
	})
}

// patientsOf lists the labels of a tenant's patients.
func (s *stowSite) patientsOf(tenant string) []string {
	s.t.Helper()
	var list struct {
		Patients []struct {
			Label string `json:"label"`
		} `json:"patients"`
	}
	if err := json.Unmarshal(post(s.t, s.hc, "/nopacs.v1.CatalogService/ListPatients", `{"tenant":"`+tenant+`","pageSize":1000}`), &list); err != nil {
		s.t.Fatal(err)
	}
	var out []string
	for _, p := range list.Patients {
		out = append(out, p.Label)
	}
	return out
}

// instancesIn is how many instances a tenant's catalog holds.
func (s *stowSite) instancesIn(tenant string) int {
	s.t.Helper()
	var list struct {
		Series []struct {
			InstanceCount string `json:"instanceCount"`
		} `json:"series"`
	}
	if err := json.Unmarshal(post(s.t, s.hc, "/nopacs.v1.CatalogService/ListSeries", `{"tenant":"`+tenant+`","pageSize":1000}`), &list); err != nil {
		s.t.Fatal(err)
	}
	n := 0
	for _, sr := range list.Series {
		var c int
		_, _ = fmt.Sscan(sr.InstanceCount, &c)
		n += c
	}
	return n
}

// download takes everything the tenant holds, as the local operator, into dest
// (a new folder), in the plain layout or in another.
func (s *stowSite) download(tenant, dest string, more ...string) {
	s.t.Helper()
	args := append(append([]string{"dataset", "download", tenant}, s.patientsOf(tenant)...), "--out", dest, "--quiet")
	if code, out, errOut := nopacs(s.t.Context(), s.dataDir, append(args, more...)...); code != 0 {
		s.t.Fatalf("download of %s: exit %d\n%s\n%s", tenant, code, out, errOut)
	}
}

// cliAs runs the command line over the network as the key.
func (s *stowSite) cliAs(key string, args ...string) (code int, stdout, stderr string) {
	var out, errb bytes.Buffer
	ctx, cancel := context.WithTimeout(s.t.Context(), 3*time.Minute)
	defer cancel()
	code = cli.Run(ctx, args, cli.Env{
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

// treeDoc is the part of "upload --tree --json" the check reads.
type treeDoc struct {
	Images   int `json:"images"`
	Files    int `json:"files"`
	Patients []struct {
		Ordinal string `json:"ordinal"`
		Studies []struct {
			Ordinal string `json:"ordinal"`
			UID     string `json:"studyInstanceUid"`
			Images  int    `json:"images"`
		} `json:"studies"`
	} `json:"patients"`
}

// tree reads a disc's tree with the command line, which asks no server.
func (s *stowSite) tree(disc string) treeDoc {
	s.t.Helper()
	code, out, errOut := s.cliAs("", "upload", s.tenant, disc, "--tree", "--json")
	if code != 0 {
		s.t.Fatalf("--tree: exit %d\n%s\n%s", code, out, errOut)
	}
	var d treeDoc
	if err := json.Unmarshal([]byte(out), &d); err != nil {
		s.t.Fatalf("--tree: %v\n%s", err, out)
	}
	return d
}

// sameInstances holds the archived files to the disc's by SOP Instance UID
// and SHA-256, the SHA-256 also computed by shasum, a tool that is not nopacs.
func sameInstances(t *testing.T, what string, want, got map[string]discInstance) {
	t.Helper()
	sum := shasum()
	for uid, w := range want {
		g, ok := got[uid]
		switch {
		case !ok:
			t.Errorf("%s: SOP Instance UID %s of the disc was not archived", what, uid)
		case g.SHA256 != w.SHA256:
			t.Errorf("%s: %s archived with SHA-256 %s, the disc's file has %s", what, uid, g.SHA256, w.SHA256)
		case sum != nil && sum(t, g.Path) != g.SHA256:
			t.Errorf("%s: shasum says %s for the archived file of %s, pydicom's script %s", what, sum(t, g.Path), uid, g.SHA256)
		}
	}
	for uid := range got {
		if _, ok := want[uid]; !ok {
			t.Errorf("%s: the archive holds %s, which the disc does not", what, uid)
		}
	}
	t.Logf("%s: %d instances compared by SOP Instance UID and SHA-256", what, len(want))
}

// mcpDriver is "nopacs mcp --folder" run in this process against the site as
// a masked key, spoken to as a host speaks.
type mcpDriver struct {
	t    *testing.T
	in   *io.PipeWriter
	out  *bufio.Scanner
	id   int
	done chan int
}

// startMCP runs the stdio server with a folder.
func (s *stowSite) startMCP(key, folder string) *mcpDriver {
	s.t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	m := &mcpDriver{t: s.t, in: inW, done: make(chan int, 1)}
	go func() {
		m.done <- cli.Run(s.t.Context(), []string{"mcp", "--folder", folder}, cli.Env{
			Stdin: inR, Stdout: outW, Stderr: io.Discard,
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
		_ = outW.Close()
	}()
	m.out = bufio.NewScanner(outR)
	m.out.Buffer(make([]byte, 0, 1<<20), 16<<20)
	return m
}

// call calls a tool and returns its text and whether it is a tool error.
func (m *mcpDriver) call(tool, args string) (string, bool) {
	m.t.Helper()
	m.id++
	line := fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}},"name":%q,"arguments":%s}}`,
		m.id, tool, args)
	if _, err := io.WriteString(m.in, line+"\n"); err != nil {
		m.t.Fatal(err)
	}
	if !m.out.Scan() {
		m.t.Fatalf("%s: no answer", tool)
	}
	var r struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
		Error json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(m.out.Bytes(), &r); err != nil || r.Error != nil || len(r.Result.Content) == 0 {
		m.t.Fatalf("%s: %v %s", tool, err, m.out.Text())
	}
	return r.Result.Content[0].Text, r.Result.IsError
}

// close ends the session.
func (m *mcpDriver) close() {
	_ = m.in.Close()
	select {
	case <-m.done:
	case <-time.After(10 * time.Second):
		m.t.Error("nopacs mcp did not end")
	}
}

// TestUploadADiscWithOutsideTools guards the upload of a disc against tools
// that are not nopacs, on a real server process: a disc made by dcmtk's
// dcmmkdir (nested folders, File IDs with no extension, one DICOM file the
// index does not name) and a disc made by nopacs' own media download are each
// read as a file-set and uploaded whole and by a selection of one study into
// tenants that archive as received, from the command line; what the archive
// gives back holds the disc's instances by SOP Instance UID (pydicom) and
// SHA-256 (pydicom's script and shasum). The tree has as many image records
// as dcmmkdir's index has File IDs (dcmdump). Through "nopacs mcp --folder",
// as a masked key, the tree and a confirmed selection reach a tenant that
// de-identifies, where the SOP Instance UIDs are remapped and the pixels are
// those of the disc's files, and no name of the disc reached the assistant.
func TestUploadADiscWithOutsideTools(t *testing.T) {
	python, asked := os.LookupEnv(discPythonEnv)
	if !asked {
		t.Skip(discPythonEnv + " is not set; `make check-disc-upload` runs this check with dcmtk, pydicom and shasum")
	}
	if python == "" {
		t.Fatal(discPythonEnv + " names an interpreter with pydicom")
	}
	if testing.Short() {
		t.Skip("runs a server process and outside tools; left out under -short")
	}
	scu := storescu(t)
	mkdir, dump := dcmtkTool(t, scu, "dcmmkdir"), dcmtkTool(t, scu, "dcmdump")
	ctx := t.Context()
	s := newSTOWSite(t, 1<<30)
	work := shortDir(t)

	// The disc dcmmkdir makes: nested folders, names without an extension.
	discA := filepath.Join(work, "discA")
	layout := map[string]string{
		"DICOM/P1/S1/I0000001": "ct2n-6293.dcm", "DICOM/P1/S1/I0000002": "ct2n-6924.dcm",
		"DICOM/P2/S1/I0000001": "MR_small.dcm", "DICOM/P3/S1/I0000001": "liver_1frame.dcm",
	}
	var ids []string
	for id, src := range layout {
		writeTestFile(t, filepath.Join(discA, filepath.FromSlash(id)), testdata(t, src))
		ids = append(ids, id)
	}
	slices.Sort(ids)
	runTool(t, ctx, discA, mkdir, append([]string{"+id", ".", "+D", "DICOMDIR", "+F", "OUTSIDE", "-Pgp", "-W"}, ids...)...)
	// A DICOM file the index does not name, in another nested folder.
	writeTestFile(t, filepath.Join(discA, "NOTES", "DEEP", "STRAY"), testdata(t, "rtplan.dcm"))
	fileIDs := strings.Count(runTool(t, ctx, discA, dump, "+P", "ReferencedFileID", "DICOMDIR"), "(0004,1500)")
	treeA := s.tree(discA)
	if treeA.Images != fileIDs || fileIDs != len(layout) || treeA.Files != len(layout) {
		t.Fatalf("dcmdump reads %d File IDs; the tree has %d image records and %d files, want %d", fileIDs, treeA.Images, treeA.Files, len(layout))
	}

	// Upload the whole disc, from the command line, into a tenant that
	// archives as received; the file the index does not name is sent too.
	code, out, errOut := s.uploadCLI(discA, "--json")
	if code != 0 {
		t.Fatalf("the upload of dcmmkdir's disc: exit %d\n%s\n%s", code, out, errOut)
	}
	doc := decodeUpload(t, []byte(out))
	if doc.Totals.Files != len(layout)+1 || doc.Totals.Archived != len(layout)+1 {
		t.Fatalf("totals of the whole disc: %+v, want %d files archived", doc.Totals, len(layout)+1)
	}
	back := filepath.Join(work, "backA")
	s.download(s.tenant, back)
	sameInstances(t, "dcmmkdir's disc, whole", discInstances(t, python, discA), discInstances(t, python, back))

	// The disc nopacs' own download makes, uploaded by a selection of one
	// study, then whole, into another tenant.
	discB := filepath.Join(work, "discB")
	s.download(s.tenant, discB, "--layout", "media")
	treeB := s.tree(discB)
	if len(treeB.Patients) == 0 || len(treeB.Patients[0].Studies) == 0 || treeB.Files == 0 {
		t.Fatalf("the tree of nopacs' disc: %+v", treeB)
	}
	instB := discInstances(t, python, discB)
	if len(instB) != treeB.Files {
		t.Fatalf("the media download holds %d instances, its tree %d files", len(instB), treeB.Files)
	}
	// The study selected is the CT's, the one of two instances. The disc
	// lists its patients by their labels, which are random, so "the first
	// study" is another one each run; the RT plan's is held by the receiver
	// that de-identifies below, rightly: its Institution Name, "Here", is
	// also a word of its Manufacturer, "Manufacturer name here".
	chosen := treeB.Patients[0].Studies[0]
	for _, p := range treeB.Patients {
		for _, st := range p.Studies {
			if st.Images > chosen.Images {
				chosen = st
			}
		}
	}
	if chosen.Images != 2 {
		t.Fatalf("the largest study of nopacs' disc has %d instances, want the CT's 2", chosen.Images)
	}
	wantStudy := map[string]discInstance{}
	for uid, in := range instB {
		if in.Study == chosen.UID {
			wantStudy[uid] = in
		}
	}
	if len(wantStudy) != chosen.Images || len(wantStudy) == len(instB) {
		t.Fatalf("the selected study has %d instances of the disc's %d (the tree says %d): the selection would prove nothing", len(wantStudy), len(instB), chosen.Images)
	}
	s.addTenant("stow2", s.keyID, false)
	code, out, errOut = s.cliAs(s.key, "upload", "stow2", discB, "--select", chosen.Ordinal, "--json")
	if code != 0 {
		t.Fatalf("the selection of %s: exit %d\n%s\n%s", chosen.Ordinal, code, out, errOut)
	}
	if n := s.instancesIn("stow2"); n != len(wantStudy) {
		t.Fatalf("stow2 holds %d instances after the selection, want %d", n, len(wantStudy))
	}
	selected := filepath.Join(work, "backB1")
	s.download("stow2", selected)
	sameInstances(t, "nopacs' disc, one study selected", wantStudy, discInstances(t, python, selected))
	if code, out, errOut = s.cliAs(s.key, "upload", "stow2", "--dicomdir", filepath.Join(discB, "DICOMDIR"), "--json"); code != 0 {
		t.Fatalf("the whole disc after the selection: exit %d\n%s\n%s", code, out, errOut)
	}
	whole := filepath.Join(work, "backB2")
	s.download("stow2", whole)
	sameInstances(t, "nopacs' disc, whole", instB, discInstances(t, python, whole))

	// Through MCP, as a masked key, into a tenant that de-identifies.
	var made struct {
		Key    struct{ ID string } `json:"key"`
		Secret string              `json:"secret"`
	}
	if err := json.Unmarshal(post(t, s.hc, "/nopacs.v1.AccessService/CreateKey", `{"holder":"disc assistant","masked":true}`), &made); err != nil || made.Secret == "" {
		t.Fatalf("CreateKey: %v", err)
	}
	s.addTenant("stow3", made.Key.ID, true)
	// What a failure below needs to be read: where the upload's receptions
	// stand, what was held, and the server's own account.
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("receptions: %s", post(t, s.hc, "/nopacs.v1.ReceptionService/ListReceptions", `{"tenant":"stow3","pageSize":10}`))
			t.Logf("held files: %s", post(t, s.hc, "/nopacs.v1.QuarantineService/ListQuarantinedFiles", `{"tenant":"stow3"}`))
			t.Logf("the server's log:\n%s", s.child.logText())
		}
	})
	m := s.startMCP(made.Secret, work)
	text, isErr := m.call("dicomdir_tree", `{"path":"discA"}`)
	if isErr || !strings.Contains(text, fmt.Sprintf(`"images":%d`, fileIDs)) {
		t.Fatalf("dicomdir_tree: %v %s", isErr, text)
	}
	for _, name := range []string{"CompressedSamples", "STRAY", "I0000001", "OUTSIDE", work} {
		if strings.Contains(text, name) {
			t.Errorf("the tree an assistant read tells %q", name)
		}
	}
	args := `{"tenant":"stow3","path":"discB","select":["` + chosen.Ordinal + `"]}`
	preview, isErr := m.call("upload_selection", args)
	var prev struct {
		Token string `json:"confirmToken"`
	}
	if err := json.Unmarshal([]byte(preview), &prev); err != nil || isErr || prev.Token == "" || s.instancesIn("stow3") != 0 {
		t.Fatalf("the preview: %v %s", isErr, preview)
	}
	done, isErr := m.call("upload_selection", strings.TrimSuffix(args, "}")+`,"confirm_token":"`+prev.Token+`"}`)
	if isErr || !strings.Contains(done, fmt.Sprintf(`"stored":%d`, len(wantStudy))) || !strings.Contains(done, `"receptions":[{"`) {
		t.Fatalf("the confirmed upload: %v %s", isErr, done)
	}
	// A disc is identified data: no UID of it reaches the assistant, in the
	// tree, the preview or the confirmed upload's answer.
	for uid, in := range instB {
		for _, v := range []string{uid, in.Study} {
			for name, text := range map[string]string{"tree": text, "preview": preview, "confirmed upload": done} {
				if v != "" && strings.Contains(text, v) {
					t.Errorf("the %s an assistant read tells %q", name, v)
				}
			}
		}
	}
	m.close()
	waitWithin(t, "the de-identified instances to be archived", 90*time.Second, func() bool { return s.instancesIn("stow3") == len(wantStudy) })
	deid := filepath.Join(work, "backB3")
	s.download("stow3", deid)
	archived := discInstances(t, python, deid)
	var wantPixels, gotPixels []string
	for uid, in := range wantStudy {
		wantPixels = append(wantPixels, in.Pixels)
		if _, same := archived[uid]; same {
			t.Errorf("the de-identifying receiver kept the SOP Instance UID %s", uid)
		}
	}
	for _, in := range archived {
		gotPixels = append(gotPixels, in.Pixels)
	}
	slices.Sort(wantPixels)
	slices.Sort(gotPixels)
	if !slices.Equal(wantPixels, gotPixels) {
		t.Errorf("the pixels archived through the assistant differ from the disc's: %v against %v", gotPixels, wantPixels)
	}
}
