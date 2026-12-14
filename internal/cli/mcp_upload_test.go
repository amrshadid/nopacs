// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/mcp"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
	"github.com/amrshadid/nopacs/internal/upload"
)

// uploadKey is the key the upload tests' fake server accepts.
const uploadKey = "nopacs_k00000000001_SSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSS"

// stowLog is what the test server's STOW-RS service received: the SHA-256 of
// each part.
type stowLog struct {
	mu    sync.Mutex
	parts []string
}

// sums is the SHA-256 of every part received so far.
func (l *stowLog) sums() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.parts...)
}

// uploadRig is the upload_files tool over a folder, a masked key on a fake
// server whose tenant has a STOW-RS receiver that lists the key, and what the
// receiver got.
type uploadRig struct {
	tools  *mcpTools
	folder string
	stow   *stowLog
	now    time.Time
}

// newUploadRig opens a temporary folder as the folder the server was started
// with and serves the fake archive.
func newUploadRig(t *testing.T) *uploadRig {
	t.Helper()
	fake := fakeserver.New()
	fake.Now = func() time.Time { return time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC) }
	fake.RequireKey = uploadKey
	fake.CallerKeyID = "k00000000001"
	fake.AddKey(&v1.Key{Id: "k00000000001", Holder: "review agent", Masked: true})
	fake.SetCallerMasked(true)
	fake.AddTenant(&v1.Tenant{Name: "lab1", DatabaseType: v1.DatabaseType_DATABASE_TYPE_SQLITE, State: v1.TenantState_TENANT_STATE_READY})
	fake.AddGrant("k00000000001", &v1.Scope{Kind: &v1.Scope_Tenant{Tenant: "lab1"}}, v1.Role_ROLE_READER)
	fake.CreateStorage("lab1", &v1.Storage{Name: "main", Type: &v1.Storage_Directory{Directory: &v1.DirectoryStorage{Root: "fast", Path: "mri"}}})
	fake.CreateReceiver("lab1", &v1.Receiver{Name: "upload", Enabled: true, Storage: "main", QuietPeriod: durationpb.New(60 * time.Second),
		Type: &v1.Receiver_Stow{Stow: &v1.StowReceiver{KeyIds: []string{"k00000000001"}, MaxRequestBytes: 64 << 20}}})
	log := &stowLog{}
	fake.DICOMwebHandler = func(w http.ResponseWriter, r *http.Request) {
		_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		mr := multipart.NewReader(r.Body, params["boundary"])
		var stored []any
		for {
			p, err := mr.NextPart()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return
			}
			b, err := io.ReadAll(p)
			if err != nil {
				return
			}
			id, err := header.Identify(b, true)
			if err != nil {
				http.Error(w, "not DICOM", http.StatusBadRequest)
				return
			}
			sum := sha256.Sum256(b)
			log.mu.Lock()
			log.parts = append(log.parts, hex.EncodeToString(sum[:]))
			log.mu.Unlock()
			stored = append(stored, map[string]any{
				"00081150": map[string]any{"vr": "UI", "Value": []string{"1.2.840.10008.5.1.4.1.1.2"}},
				"00081155": map[string]any{"vr": "UI", "Value": []string{id.SOPInstanceUID}},
			})
		}
		b, _ := json.Marshal(map[string]any{"00081199": map[string]any{"vr": "SQ", "Value": stored}})
		w.Header().Set("Content-Type", "application/dicom+json")
		_, _ = w.Write(b)
	}
	addr := fake.ServeTLS(t)
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, fake.CertPEM(), 0o600); err != nil {
		t.Fatal(err)
	}
	vars := map[string]string{client.EnvServer: addr, client.EnvKey: uploadKey, client.EnvCAFile: ca}
	c, err := client.New(client.Config{Server: addr, CAFile: ca, Getenv: func(k string) string { return vars[k] }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	folder := t.TempDir()
	root, err := os.OpenRoot(folder)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	now := time.Now()
	return &uploadRig{
		tools:  &mcpTools{a: &app{env: Env{Stderr: io.Discard}.withDefaults(), mcpFolder: root}, c: c, confirms: &mcp.Confirmations{Now: func() time.Time { return now }}},
		folder: folder, stow: log, now: now,
	}
}

// call runs upload_files with the arguments (a JSON object) and returns the
// answer or the refusal.
func (r *uploadRig) call(t *testing.T, args string) (map[string]any, error) {
	t.Helper()
	a, err := mcp.ArgsOf(json.RawMessage(args))
	if err != nil {
		t.Fatal(err)
	}
	text, err := r.tools.uploadFiles(context.Background(), a)
	if err != nil {
		return nil, err
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(text), &doc); err != nil {
		t.Fatalf("%v: %s", err, text)
	}
	return doc, nil
}

// put copies a corpus file of the reception tests into the rig's folder.
func (r *uploadRig) put(t *testing.T, source, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "receive", "testdata", source))
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(r.folder, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, b, 0o600); err != nil { // #nosec G703 -- a name of the test's own list, in its temporary directory.
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// TestMCPUploadFilesPreviewsThenSendsWhatItShowed guards upload_files: the
// first call sends nothing and answers counts without a name, UID or path,
// with the non-DICOM files counted and not sent; the confirmed call sends the
// DICOM files of the subfolder, byte for byte, found by their DICM prefix
// whatever their name.
func TestMCPUploadFilesPreviewsThenSendsWhatItShowed(t *testing.T) {
	r := newUploadRig(t)
	want := map[string]bool{
		r.put(t, "ct2n-6293.dcm", "scans/a/first.bin"): true,
		r.put(t, "MR_small.dcm", "scans/second"):       true,
	}
	if err := os.WriteFile(filepath.Join(r.folder, "scans", "notes.txt"), []byte(strings.Repeat("a note, not a DICOM file. ", 20)), 0o600); err != nil {
		t.Fatal(err)
	}
	r.put(t, "ct2n-6924.dcm", "elsewhere/third.dcm")
	args := `{"tenant":"lab1","path":"scans"}`
	p, err := r.call(t, args)
	if err != nil {
		t.Fatal(err)
	}
	token, _ := p["confirmToken"].(string)
	plan, _ := p["plan"].(map[string]any)
	if p["preview"] != true || token == "" || plan["files"] != float64(2) {
		t.Fatalf("preview: %v", p)
	}
	if left, _ := plan["leftOut"].(map[string]any); left["not_dicom"] != float64(1) {
		t.Errorf("the note was not counted as left out: %v", plan)
	}
	shown, _ := json.Marshal(p)
	for _, secret := range []string{"first.bin", "second", "notes.txt", "scans", r.folder, "elsewhere", "2.16.840"} {
		if strings.Contains(string(shown), secret) {
			t.Errorf("the preview tells %q: %s", secret, shown)
		}
	}
	if n := len(r.stow.sums()); n != 0 {
		t.Fatalf("the preview sent %d files", n)
	}
	done, err := r.call(t, `{"tenant":"lab1","path":"scans","confirm_token":"`+token+`"}`)
	if err != nil {
		t.Fatal(err)
	}
	if done["uploaded"] != true || done["files"] != float64(2) || done["stored"] != float64(2) || !strings.Contains(done["next"].(string), "study_completion") {
		t.Errorf("the confirmed call: %v", done)
	}
	got := r.stow.sums()
	if len(got) != 2 || !want[got[0]] || !want[got[1]] || got[0] == got[1] {
		t.Errorf("the receiver got %v, want the two DICOM files of the subfolder, byte for byte (%v)", got, want)
	}
	if _, err := r.call(t, `{"tenant":"lab1","path":"scans","confirm_token":"`+token+`"}`); err == nil || !strings.Contains(err.Error(), "FAILED_PRECONDITION") {
		t.Errorf("a token used twice: %v", err)
	}
	if n := len(r.stow.sums()); n != 2 {
		t.Errorf("the receiver holds %d files after a reused token, want 2", n)
	}
}

// TestMCPUploadFilesStaysInsideTheFolder guards the one folder the tool
// reads: a path with "..", an absolute path, a symbolic link to a folder (out
// of the folder or inside it) and a path that is no folder are each refused
// with nothing sent and no path of this computer in the answer; a link to a
// file inside the folder is left out, and its target is not sent through it.
func TestMCPUploadFilesStaysInsideTheFolder(t *testing.T) {
	r := newUploadRig(t)
	r.put(t, "ct2n-6293.dcm", "scans/a.dcm")
	outside := t.TempDir()
	b, err := os.ReadFile(filepath.Join("..", "receive", "testdata", "MR_small.dcm"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "out.dcm"), b, 0o600); err != nil { // #nosec G703 -- a file of the test's own temporary directory.
		t.Fatal(err)
	}
	for name, link := range map[string][2]string{
		"out-folder": {outside, "away"}, "in-folder": {filepath.Join(r.folder, "scans"), "alias"},
		"out-file": {filepath.Join(outside, "out.dcm"), "scans/leak.dcm"},
	} {
		if err := os.Symlink(link[0], filepath.Join(r.folder, filepath.FromSlash(link[1]))); err != nil {
			t.Skipf("%s: no symbolic links here: %v", name, err)
		}
	}
	for name, path := range map[string]string{
		"dotdot": "../x", "dotdot inside": "scans/../../x", "absolute": filepath.ToSlash(outside), "link out": "away",
		"link in": "alias", "through a link": "alias/a.dcm", "a file": "scans/a.dcm", "missing": "nowhere",
	} {
		_, err := r.call(t, `{"tenant":"lab1","path":"`+path+`"}`)
		switch {
		case err == nil:
			t.Errorf("%s: path %q was planned", name, path)
		case strings.Contains(err.Error(), outside) || strings.Contains(err.Error(), r.folder):
			t.Errorf("%s: the refusal tells a path of this computer: %v", name, err)
		}
	}
	p, err := r.call(t, `{"tenant":"lab1","path":"scans"}`)
	if err != nil {
		t.Fatal(err)
	}
	plan, _ := p["plan"].(map[string]any)
	if left, _ := plan["leftOut"].(map[string]any); plan["files"] != float64(1) || left["link"] != float64(1) {
		t.Errorf("the link to a file out of the folder was not left out: %v", plan)
	}
	if n := len(r.stow.sums()); n != 0 {
		t.Errorf("%d files were sent", n)
	}
}

// TestMCPUploadFilesTokenIsBoundToTheFilesAndTheCall guards the token: a file
// rewritten in place at its old size (only its time of change moves), a file
// added, another subfolder and another tool's token each make a confirmed
// call a refusal with nothing sent; an upload with no DICOM file at all, and
// a server started with no folder, are refused.
func TestMCPUploadFilesTokenIsBoundToTheFilesAndTheCall(t *testing.T) {
	r := newUploadRig(t)
	file := filepath.Join(r.folder, "scans", "a.dcm")
	r.put(t, "ct2n-6293.dcm", "scans/a.dcm")
	r.put(t, "MR_small.dcm", "other/b.dcm")
	p, err := r.call(t, `{"tenant":"lab1","path":"scans"}`)
	if err != nil {
		t.Fatal(err)
	}
	token, _ := p["confirmToken"].(string)
	confirm := func(path string) error {
		_, err := r.call(t, `{"tenant":"lab1","path":"`+path+`","confirm_token":"`+token+`"}`)
		return err
	}
	if err := confirm("other"); err == nil || !strings.Contains(err.Error(), "another change") {
		t.Errorf("a token for another subfolder: %v", err)
	}
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(file, later, later); err != nil {
		t.Fatal(err)
	}
	if err := confirm("scans"); err == nil || !strings.Contains(err.Error(), "another change") {
		t.Errorf("a token after a file's time of change moved: %v", err)
	}
	p, err = r.call(t, `{"tenant":"lab1","path":"scans"}`)
	if err != nil {
		t.Fatal(err)
	}
	token, _ = p["confirmToken"].(string)
	r.put(t, "ct2n-6924.dcm", "scans/c.dcm")
	if err := confirm("scans"); err == nil || !strings.Contains(err.Error(), "another change") {
		t.Errorf("a token after a file was added: %v", err)
	}
	// A token of upload_selection is no token of upload_files: the change it
	// binds names the tool.
	plan := &upload.Plan{}
	if uploadChange(toolUploadFiles, "lab1", "upload", ".", nil, plan) == uploadChange(toolUploadSelection, "lab1", "upload", ".", nil, plan) {
		t.Errorf("the change a token binds does not name the tool")
	}
	if n := len(r.stow.sums()); n != 0 {
		t.Errorf("%d files were sent", n)
	}
	if err := os.MkdirAll(filepath.Join(r.folder, "empty"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.folder, "empty", "x.txt"), []byte("no"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.call(t, `{"tenant":"lab1","path":"empty"}`); err == nil || !strings.Contains(err.Error(), "no DICOM file") || !strings.Contains(err.Error(), "not_dicom 1") {
		t.Errorf("a folder with no DICOM file: %v", err)
	}
	r.tools.a.mcpFolder = nil
	if _, err := r.call(t, `{"tenant":"lab1"}`); err == nil || !strings.Contains(err.Error(), "--folder") {
		t.Errorf("with no folder: %v", err)
	}
}
