// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// downloadRig is a masked key on a fake that holds series ser-1 and ser-2 of
// pat-p/stu-1 (two instances each), and an "nopacs mcp" started with an empty
// folder, which it returns with the bytes of each file by the path a download
// writes it to.
func downloadRig(t *testing.T) (*mcpClient, *rig, string, map[string][]byte) {
	t.Helper()
	r := maskedRig(t)
	want := archiveSeries(r, 1, 2)
	for k, v := range archiveSeries(r, 2, 2) {
		want[k] = v
	}
	searchRows(r, 1, 2)
	folder := t.TempDir()
	m := startMCPArgs(t, r.env, func() time.Time { return fixedNow }, "--folder", folder)
	return m, r, folder, want
}

// sums is the SHA-256 of each file of a tree, by its slash path.
func sums(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for p, b := range readTree(t, dir) {
		h := sha256.Sum256(b)
		out[p] = hex.EncodeToString(h[:])
	}
	return out
}

// TestMCPDownloadWritesWhatTheCommandWrites guards download_data: the first
// call answers the plan and a token and writes nothing; the confirmed call
// writes a new subfolder whose files are, by SHA-256, the files "nopacs
// dataset download" writes for the same set with the same masked key and the
// bytes the archive holds; and the answers hold counts and the subfolder's
// name, no path of this computer, no file or instance name.
func TestMCPDownloadWritesWhatTheCommandWrites(t *testing.T) {
	m, r, folder, want := downloadRig(t)
	args := `{"tenant":"lab1","refs":["pat-p/stu-1"],"name":"first"}`
	p := m.toolDoc("download_data", args)
	token, _ := p["confirmToken"].(string)
	plan, _ := p["plan"].(map[string]any)
	if p["preview"] != true || token == "" || p["folder"] != "first" || plan["files"].(float64) != 4 || plan["series"].(float64) != 2 {
		t.Fatalf("the preview: %v", p)
	}
	if entries, _ := os.ReadDir(folder); len(entries) != 0 {
		t.Fatalf("the preview wrote %d entries into the folder", len(entries))
	}
	if n, _ := bytesReads(r); n != 0 {
		t.Fatalf("the preview read file bytes %d times", n)
	}
	text, isErr := m.tool("download_data", withToken(args, token))
	if isErr {
		t.Fatalf("download_data: %s", text)
	}
	for _, secret := range []string{folder, ".dcm", "1.7.1.1", "pat-p", "stu-1", os.TempDir()} {
		if strings.Contains(text, secret) {
			t.Errorf("the answer holds %q: %s", secret, text)
		}
	}
	for _, w := range []string{`"downloaded":true`, `"folder":"first"`, `"complete":true`, `"files":4`, `"failed":0`} {
		if !strings.Contains(text, w) {
			t.Errorf("the answer lacks %s: %s", w, text)
		}
	}
	got := readTree(t, filepath.Join(folder, "first"))
	if len(got) != len(want) {
		t.Fatalf("%d files written, want %d", len(got), len(want))
	}
	for p, b := range want {
		if string(got[p]) != string(b) {
			t.Errorf("%s differs from the archive's bytes", p)
		}
	}
	cli := filepath.Join(t.TempDir(), "cli")
	if res := r.run("dataset", "download", "lab1", "pat-p/stu-1", "--out", cli, "--quiet"); res.code != 0 {
		t.Fatalf("the command: %d %s", res.code, res.stderr)
	}
	theirs, ours := sums(t, cli), sums(t, filepath.Join(folder, "first"))
	if fmt.Sprint(theirs) != fmt.Sprint(ours) || len(ours) != 4 {
		t.Errorf("the files differ from the command's:\n command %v\n tool    %v", theirs, ours)
	}
	if runtime.GOOS != "windows" {
		if st, err := os.Stat(filepath.Join(folder, "first")); err != nil || st.Mode().Perm() != 0o700 {
			t.Errorf("the subfolder: %v %v", st, err)
		}
	}
	if code := m.close(); code != 0 {
		t.Errorf("exit %d", code)
	}
}

// TestMCPDownloadNeedsItsTokenAndItsFolder guards the two steps and the
// folder: a call with no token writes nothing, a token is refused for another
// set or another subfolder, when reused, and when made up, and a server
// started without --folder answers that it writes no file.
func TestMCPDownloadNeedsItsTokenAndItsFolder(t *testing.T) {
	m, r, folder, _ := downloadRig(t)
	args := `{"tenant":"lab1","refs":["pat-p/stu-1/ser-1"],"name":"one"}`
	token := m.toolDoc("download_data", args)["confirmToken"].(string)
	for name, a := range map[string]string{
		"another set":       withToken(`{"tenant":"lab1","refs":["pat-p/stu-1/ser-2"],"name":"one"}`, token),
		"another subfolder": withToken(`{"tenant":"lab1","refs":["pat-p/stu-1/ser-1"],"name":"two"}`, token),
		"another layout":    withToken(`{"tenant":"lab1","refs":["pat-p/stu-1/ser-1"],"name":"one","layout":"bagit"}`, token),
		"a made-up token":   withToken(args, "bm90LWEtdG9rZW4"),
	} {
		if text, isErr := m.tool("download_data", a); !isErr || !strings.HasPrefix(text, "FAILED_PRECONDITION: ") {
			t.Errorf("%s: error %v, %q", name, isErr, text)
		}
	}
	if entries, _ := os.ReadDir(folder); len(entries) != 0 {
		t.Fatalf("a refused call wrote %d entries", len(entries))
	}
	if n, _ := bytesReads(r); n != 0 {
		t.Errorf("a refused call read file bytes %d times", n)
	}
	if text, isErr := m.tool("download_data", withToken(args, token)); isErr {
		t.Fatalf("the right token: %s", text)
	}
	// With the folder gone a second use is the token's own refusal; with it
	// there, the name is refused first.
	if text, isErr := m.tool("download_data", withToken(args, token)); !isErr || !strings.Contains(text, "already exists") {
		t.Errorf("a token twice, the folder there: %v %q", isErr, text)
	}
	if err := os.RemoveAll(filepath.Join(folder, "one")); err != nil {
		t.Fatal(err)
	}
	if text, isErr := m.tool("download_data", withToken(args, token)); !isErr || !strings.Contains(text, "already used") {
		t.Errorf("a token twice: %v %q", isErr, text)
	}
	if _, err := os.Stat(filepath.Join(folder, "one")); err == nil {
		t.Errorf("a used token made the folder again")
	}
	m.close()

	plain := maskedRig(t)
	archiveSeries(plain, 1, 1)
	nofolder := startMCP(t, plain.env)
	if text, isErr := nofolder.tool("download_data", `{"tenant":"lab1","refs":["pat-p"]}`); !isErr || !strings.Contains(text, "--folder") {
		t.Errorf("no folder named: %v %q", isErr, text)
	}
	nofolder.close()
}

// TestMCPDownloadStaysInsideItsFolder guards where the files go: a name that
// is a path, a hidden entry or ".." is refused; a name that exists, even as a
// symbolic link out of the folder, is refused at the preview; and a link put
// at the name between the preview and the confirmed call is refused too, and
// leaves the folder it points at empty.
func TestMCPDownloadStaysInsideItsFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a symbolic link needs a privilege on Windows")
	}
	m, _, folder, _ := downloadRig(t)
	for _, name := range []string{"../esc", "a/b", ".hidden", "..", "/abs", `a\b`, strings.Repeat("x", 65)} {
		a := fmt.Sprintf(`{"tenant":"lab1","refs":["pat-p"],"name":%q}`, name)
		if text, isErr := m.tool("download_data", a); !isErr || !strings.HasPrefix(text, "INVALID_ARGUMENT: ") {
			t.Errorf("name %q: %v %q", name, isErr, text)
		}
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(folder, "linked")); err != nil {
		t.Fatal(err)
	}
	if text, isErr := m.tool("download_data", `{"tenant":"lab1","refs":["pat-p"],"name":"linked"}`); !isErr || !strings.Contains(text, "already exists") {
		t.Errorf("a link at the name: %v %q", isErr, text)
	}
	args := `{"tenant":"lab1","refs":["pat-p"],"name":"late"}`
	token := m.toolDoc("download_data", args)["confirmToken"].(string)
	if err := os.Symlink(outside, filepath.Join(folder, "late")); err != nil {
		t.Fatal(err)
	}
	if text, isErr := m.tool("download_data", withToken(args, token)); !isErr || !strings.Contains(text, "already exists") {
		t.Errorf("a link swapped in after the preview: %v %q", isErr, text)
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Errorf("the folder the link points at holds %d entries", len(entries))
	}
	m.close()
}

// TestMCPDownloadBySearchAndLayouts guards the other ways of naming a set: a
// search's rows downloaded as the command's --search downloads them (the same
// files by SHA-256), an exclusion taking a part out, a layout that is a BagIt
// bag, and the refusals that name nothing, name two ways, or name a level
// without a search.
func TestMCPDownloadBySearchAndLayouts(t *testing.T) {
	m, r, folder, _ := downloadRig(t)
	args := `{"tenant":"lab1","search":"Modality == \"MR\"","name":"found","exclude":["pat-p/stu-1/ser-2"]}`
	p := m.toolDoc("download_data", args)
	if p["plan"].(map[string]any)["files"].(float64) != 2 {
		t.Fatalf("the search's plan: %v", p)
	}
	if text, isErr := m.tool("download_data", withToken(args, p["confirmToken"].(string))); isErr {
		t.Fatalf("download by search: %s", text)
	}
	if reqs := r.fake.SearchRequests(); len(reqs) == 0 || reqs[len(reqs)-1].GetQuery() != `Modality == "MR"` {
		t.Errorf("the search request: %v", reqs)
	}
	cli := filepath.Join(t.TempDir(), "cli")
	if res := r.run("dataset", "download", "lab1", "--search", `Modality == "MR"`, "--exclude", "pat-p/stu-1/ser-2", "--out", cli, "--quiet"); res.code != 0 {
		t.Fatalf("the command: %d %s", res.code, res.stderr)
	}
	if fmt.Sprint(sums(t, cli)) != fmt.Sprint(sums(t, filepath.Join(folder, "found"))) {
		t.Errorf("a search's files differ from the command's")
	}
	if _, err := os.Stat(filepath.Join(folder, "found.selection.json")); err == nil {
		t.Errorf("the frozen set's file was written beside the subfolder")
	}

	bag := `{"tenant":"lab1","refs":["pat-p/stu-1/ser-1"],"name":"bag","layout":"bagit"}`
	if text, isErr := m.tool("download_data", withToken(bag, m.toolDoc("download_data", bag)["confirmToken"].(string))); isErr || !strings.Contains(text, `"layout":"bagit"`) {
		t.Fatalf("bagit: %v %s", isErr, text)
	}
	for _, f := range []string{"bagit.txt", "manifest-sha256.txt", "tagmanifest-sha256.txt"} {
		if _, err := os.Stat(filepath.Join(folder, "bag", f)); err != nil {
			t.Errorf("the bag lacks %s: %v", f, err)
		}
	}
	for name, a := range map[string]string{
		"nothing named":      `{"tenant":"lab1"}`,
		"two ways":           `{"tenant":"lab1","refs":["pat-p"],"search":"Modality == \"MR\""}`,
		"level, no search":   `{"tenant":"lab1","refs":["pat-p"],"level":"study"}`,
		"a path as a ref":    `{"tenant":"lab1","refs":["../x"]}`,
		"a layout not known": `{"tenant":"lab1","refs":["pat-p"],"layout":"zip"}`,
		"a ref not in it":    `{"tenant":"lab1","refs":["pat-zz"]}`,
	} {
		if text, isErr := m.tool("download_data", a); !isErr {
			t.Errorf("%s: answered %s", name, text)
		}
	}
	m.close()
}

// TestMCPDownloadIsBounded guards the bound of one call: a set of more than
// 2,000 files is refused at the preview with the command to run instead, and
// nothing is written.
func TestMCPDownloadIsBounded(t *testing.T) {
	r := maskedRig(t)
	var insts []*fakeserver.Instance
	for i := range 2001 {
		insts = append(insts, inst(fmt.Sprintf("1.8.%d", i), 8))
	}
	r.fake.AddSeries("lab1", &v1.Series{PatientLabel: "pat-big", StudyLabel: "stu-1", Label: "ser-1", InstanceCount: 2001, Modality: "MR", ArchiveTime: timestamppb.New(fixedNow)}, insts...)
	folder := t.TempDir()
	m := startMCPArgs(t, r.env, func() time.Time { return fixedNow }, "--folder", folder)
	text, isErr := m.tool("download_data", `{"tenant":"lab1","refs":["pat-big"],"name":"big"}`)
	if !isErr || !strings.HasPrefix(text, "RESOURCE_EXHAUSTED: ") || !strings.Contains(text, "nopacs dataset download") {
		t.Errorf("a set past the bound: %v %q", isErr, text)
	}
	if entries, _ := os.ReadDir(folder); len(entries) != 0 {
		t.Errorf("%d entries written", len(entries))
	}
	m.close()
}
