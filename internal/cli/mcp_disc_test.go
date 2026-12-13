// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/disc"
)

// discRig is a masked key on a fake server whose tenant has a STOW-RS
// receiver that lists the key, an "nopacs mcp" started with a folder that
// holds the disc "cd-01", and the folder's path.
func discRig(t *testing.T, flags ...string) (*mcpClient, *rig, string) {
	t.Helper()
	r := maskedRig(t)
	r.fake.CreateStorage("lab1", &v1.Storage{Name: "main", Type: &v1.Storage_Directory{Directory: &v1.DirectoryStorage{Root: "fast", Path: "mri"}}})
	r.fake.CreateReceiver("lab1", &v1.Receiver{Name: "upload", Enabled: true, Storage: "main", QuietPeriod: durationpb.New(60 * time.Second),
		Type: &v1.Receiver_Stow{Stow: &v1.StowReceiver{KeyIds: []string{"k00000000001"}, MaxRequestBytes: 64 << 20}}})
	folder := t.TempDir()
	src := func(n string) string { return filepath.Join("..", "receive", "testdata", n) }
	disc.Make(t, filepath.Join(folder, "cd-01"), []disc.File{
		{ID: "DICOM/P0000001/S0000001/R0000001/I0000001", Source: src("ct2n-6293.dcm")},
		{ID: "DICOM/P0000001/S0000001/R0000001/I0000002", Source: src("ct2n-6924.dcm")},
		{ID: "DICOM/P0000002/S0000001/R0000001/I0000001", Source: src("MR_small.dcm")},
	})
	// A file the index names and the disc lacks: its File ID must not be told.
	if err := os.Remove(filepath.Join(folder, "cd-01", "DICOM", "P0000002", "S0000001", "R0000001", "I0000001")); err != nil {
		t.Fatal(err)
	}
	m := startMCPArgs(t, r.env, func() time.Time { return fixedNow }, append([]string{"--folder", folder}, flags...)...)
	return m, r, folder
}

// TestMCPDiscTreeAnswersHandlesAndCountsOnly guards dicomdir_tree: the
// answer is the same tree the command line prints (ordinals, UIDs, dates,
// modalities, counts), and it holds no name, ID or description of the
// patient, no path of this computer, and not the File ID of a file the disc
// lacks.
func TestMCPDiscTreeAnswersHandlesAndCountsOnly(t *testing.T) {
	m, _, folder := discRig(t)
	text, isErr := m.tool("dicomdir_tree", `{"path":"cd-01"}`)
	if isErr {
		t.Fatalf("dicomdir_tree: %s", text)
	}
	for _, want := range []string{`"ordinal":"P1.ST1.SE1"`, `"studyInstanceUid":"`, `"missingCount":1`, `"images":3`, `"next"`} {
		if !strings.Contains(text, want) {
			t.Errorf("the tree lacks %q:\n%s", want, text)
		}
	}
	for _, secret := range []string{"CompressedSamples", "CT1", "I0000001", "P0000002", filepath.Base(folder), "cd-01", "DICOMDIR"} {
		if strings.Contains(text, secret) {
			t.Errorf("the tree tells %q", secret)
		}
	}
	if code := m.close(); code != 0 {
		t.Errorf("exit %d", code)
	}
}

// TestMCPDiscToolsStayInsideTheFolder guards the one folder an assistant may
// read: a path with "..", an absolute path, a link that points out, a path
// that is no folder and a server started with no folder are each refused with
// the reason and without a path of this computer.
func TestMCPDiscToolsStayInsideTheFolder(t *testing.T) {
	m, _, folder := discRig(t)
	// A disc outside the folder, which a path that escaped would read.
	outside := t.TempDir()
	disc.Make(t, outside, []disc.File{{ID: "DICOM/P0000001/S0000001/R0000001/I0000001", Source: filepath.Join("..", "receive", "testdata", "MR_small.dcm")}})
	if err := os.Symlink(outside, filepath.Join(folder, "away")); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	for name, args := range map[string]string{
		"dotdot": `{"path":"../x"}`, "absolute": `{"path":"` + filepath.ToSlash(outside) + `"}`, "link out": `{"path":"away"}`,
		"missing": `{"path":"nowhere"}`, "no disc": `{"path":"."}`,
	} {
		text, isErr := m.tool("dicomdir_tree", args)
		if !isErr {
			t.Errorf("%s: answered %s", name, text)
			continue
		}
		if strings.Contains(text, outside) || strings.Contains(text, folder) {
			t.Errorf("%s: the refusal tells a path of this computer: %s", name, text)
		}
	}
	if text, isErr := m.tool("upload_selection", `{"tenant":"lab1","path":"../x"}`); !isErr || !strings.Contains(text, "INVALID_ARGUMENT") {
		t.Errorf("upload_selection with .. : %v %s", isErr, text)
	}
	_ = m.close()
	r := maskedRig(t)
	bare := startMCP(t, r.env)
	if text, isErr := bare.tool("dicomdir_tree", `{}`); !isErr || !strings.Contains(text, "--folder") {
		t.Errorf("with no folder: %v %s", isErr, text)
	}
	_ = bare.close()
}

// TestMCPUploadSelectionPreviewsThenNeedsItsToken guards upload_selection's
// two calls: the first answers the plan of the selected records with no name,
// ID, description or path and sends nothing; a token is refused for another
// selection; and a selection that names nothing the disc holds is refused.
func TestMCPUploadSelectionPreviewsThenNeedsItsToken(t *testing.T) {
	m, r, folder := discRig(t)
	args := `{"tenant":"lab1","path":"cd-01","select":["P1"]}`
	p := m.toolDoc("upload_selection", args)
	token, _ := p["confirmToken"].(string)
	if p["preview"] != true || token == "" {
		t.Fatalf("preview: %v", p)
	}
	plan, _ := p["plan"].(map[string]any)
	if plan["files"] != float64(2) || !strings.Contains(p["receiver"].(string), "upload") {
		t.Errorf("the plan: %v", p)
	}
	shown, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"CompressedSamples", "CT1", "I0000001", "P0000001", filepath.Base(folder), "cd-01"} {
		if strings.Contains(string(shown), secret) {
			t.Errorf("the preview tells %q", secret)
		}
	}
	if r.fake.LastRequest("/dicomweb/") != nil {
		t.Errorf("the preview sent something")
	}
	if text, isErr := m.tool("upload_selection", `{"tenant":"lab1","path":"cd-01","select":["P1.ST1"],"confirm_token":"`+token+`"}`); !isErr || !strings.Contains(text, "another change") {
		t.Errorf("a token for another selection: %v %s", isErr, text)
	}
	if text, isErr := m.tool("upload_selection", `{"tenant":"lab1","path":"cd-01","select":["P9"]}`); !isErr || !strings.Contains(text, "names no patient") {
		t.Errorf("a selection that names nothing: %v %s", isErr, text)
	}
	if text, isErr := m.tool("upload_selection", `{"tenant":"lab1","path":"cd-01","select":["P2"]}`); !isErr || !strings.Contains(text, "no DICOM file") {
		t.Errorf("a selection whose file the disc lacks: %v %s", isErr, text)
	}
	_ = m.close()
}
