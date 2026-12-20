// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/filebase"
	"github.com/amrshadid/go-dicom/filereader"
	"github.com/amrshadid/go-dicom/tag"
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

// discSources are the corpus files of discRig's disc.
var discSources = []string{"ct2n-6293.dcm", "ct2n-6924.dcm", "MR_small.dcm"}

// discValues are the values of the corpus files named that an assistant must
// never be answered from a disc: the Study and Series Instance UIDs, the SOP
// Instance UID and the Study Date, each found in the file.
func discValues(t *testing.T, names ...string) []string {
	t.Helper()
	var out []string
	for _, n := range names {
		b, err := os.ReadFile(filepath.Join("..", "receive", "testdata", n))
		if err != nil {
			t.Fatal(err)
		}
		df, err := filereader.ReadDICOMFileWithOptions(filebase.NewFileReader(bytes.NewReader(b)), filereader.ReadOptions{SkipBulkData: true, Logger: slog.New(slog.DiscardHandler)})
		if err != nil {
			t.Fatal(err)
		}
		for _, tg := range []tag.Tag{tag.New(0x0020, 0x000D), tag.New(0x0020, 0x000E), tag.New(0x0008, 0x0018), tag.New(0x0008, 0x0020)} {
			if v, err := df.GetDataset().GetTextValue(tg); err == nil && len(strings.TrimSpace(v)) >= 8 {
				out = append(out, strings.TrimRight(strings.TrimSpace(v), "\x00"))
			}
		}
	}
	if len(out) < 4*len(names)-1 {
		t.Fatalf("found only %q in the corpus files: the test would prove little", out)
	}
	return out
}

// confirmTokenIn finds a preview's confirm token.
var confirmTokenIn = regexp.MustCompile(`"confirmToken":"([^"]*)"`)

// withoutConfirmTokens returns text with the value of each confirm token taken
// out, and the bytes those tokens hold. A token is random bytes and a seal in
// base64url, in which a word as short as "Uid" appears by chance, about once
// in a thousand runs; what it holds is searched decoded instead.
func withoutConfirmTokens(t *testing.T, text string) (rest, tokens string) {
	t.Helper()
	for _, m := range confirmTokenIn.FindAllStringSubmatch(text, -1) {
		b, err := base64.RawURLEncoding.DecodeString(m[1])
		if err != nil {
			t.Fatalf("a confirm token that is not base64url: %v", err)
		}
		tokens += string(b) + "\n"
	}
	return confirmTokenIn.ReplaceAllString(text, `"confirmToken":""`), tokens
}

// TestMCPDiscTreeAnswersHandlesAndCountsOnly guards dicomdir_tree: the
// answer is the tree by ordinals, with defined modalities and counts, and it
// holds no name, ID or description of the patient, no UID and no date of the
// disc, no path of this computer, and not the File ID of a file the disc
// lacks.
func TestMCPDiscTreeAnswersHandlesAndCountsOnly(t *testing.T) {
	m, _, folder := discRig(t)
	text, isErr := m.tool("dicomdir_tree", `{"path":"cd-01"}`)
	if isErr {
		t.Fatalf("dicomdir_tree: %s", text)
	}
	for _, want := range []string{`"ordinal":"P1.ST1.SE1"`, `"modality":"CT"`, `"missingCount":1`, `"images":3`, `"next"`} {
		if !strings.Contains(text, want) {
			t.Errorf("the tree lacks %q:\n%s", want, text)
		}
	}
	secrets := append([]string{"CompressedSamples", "CT1", "I0000001", "P0000002", filepath.Base(folder), "cd-01", "DICOMDIR", "Uid", "Date"},
		discValues(t, discSources...)...)
	for _, secret := range secrets {
		if strings.Contains(text, secret) {
			t.Errorf("the tree tells %q", secret)
		}
	}
	if code := m.close(); code != 0 {
		t.Errorf("exit %d", code)
	}
}

// TestMCPDiscAnswersCarryNoValueOfTheDisc guards every answer of the two disc
// tools against a hostile disc: a file named after a patient that the index
// does not name, and a file whose header and directory records hold a name
// as the Study Date and another as the Modality. The tree, the preview of
// the whole disc and of a selection, the confirmed upload and the refusals
// answer none of those, nor any UID or date of the disc's files; the
// modality that is no defined term is answered as "other".
func TestMCPDiscAnswersCarryNoValueOfTheDisc(t *testing.T) {
	m, r, folder := discRig(t)
	cd := filepath.Join(folder, "cd-01")
	if err := os.Mkdir(filepath.Join(cd, "SUB"), 0o700); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join("..", "receive", "testdata", "MR_small.dcm")
	disc.Write(t, filepath.Join(cd, "SMITH_JOHN_19700101.dcm"), src)
	// The second disc's one study: its file and its records carry the names.
	hostile := filepath.Join(folder, "cd-02")
	disc.Make(t, hostile, []disc.File{{ID: "DICOM/I0000001", Source: src, Set: []disc.Value{
		{Tag: tag.New(0x0008, 0x0020), VR: dataelem.DA, Text: "DOE^JANE"},
		{Tag: tag.New(0x0008, 0x0060), VR: dataelem.CS, Text: "SMITHJOHN"},
	}}})
	disc.Write(t, filepath.Join(hostile, "SMITH_JOHN_19700101.dcm"), filepath.Join("..", "receive", "testdata", "ct2n-6293.dcm"))
	secrets := append([]string{"SMITH_JOHN", "19700101", "DOE^JANE", "SMITHJOHN", "I0000001", "cd-01", "cd-02", folder, "Uid", "studyDate"},
		discValues(t, append(slices.Clone(discSources), "MR_small.dcm")...)...)
	answers := map[string]string{}
	ask := func(name, tool, args string) (string, bool) {
		text, isErr := m.tool(tool, args)
		answers[name] = text
		return text, isErr
	}
	for _, dir := range []string{"cd-01", "cd-02"} {
		if text, isErr := ask(dir+" tree", "dicomdir_tree", `{"path":"`+dir+`"}`); isErr {
			t.Fatalf("%s tree: %s", dir, text)
		}
		if text, isErr := ask(dir+" preview", "upload_selection", `{"tenant":"lab1","path":"`+dir+`"}`); isErr {
			t.Fatalf("%s preview: %s", dir, text)
		}
	}
	if !strings.Contains(answers["cd-02 tree"], `"modality":"other"`) || !strings.Contains(answers["cd-02 preview"], `"other"`) {
		t.Errorf("a modality that is no defined term was not answered as other:\n%s\n%s", answers["cd-02 tree"], answers["cd-02 preview"])
	}
	if !strings.Contains(answers["cd-01 preview"], `"notInDicomdir":1`) || !strings.Contains(answers["cd-01 preview"], `"dicomdirStudies":["P1.ST1"]`) {
		t.Errorf("the preview does not count the file the index does not name, or name the study by its ordinal:\n%s", answers["cd-01 preview"])
	}
	preview := m.toolDoc("upload_selection", `{"tenant":"lab1","path":"cd-02","select":["P1.ST1"]}`)
	token, _ := preview["confirmToken"].(string)
	shown, err := json.Marshal(preview)
	if err != nil || token == "" {
		t.Fatalf("the preview of a selection: %v %v", preview, err)
	}
	answers["cd-02 selection"] = string(shown)
	ask("confirmed", "upload_selection", `{"tenant":"lab1","path":"cd-02","select":["P1.ST1"],"confirm_token":"`+token+`"}`)
	ask("selection that names nothing", "upload_selection", `{"tenant":"lab1","path":"cd-02","select":["P1.ST9"]}`)
	ask("a token of another disc", "upload_selection", `{"tenant":"lab1","path":"cd-01","select":["P1.ST1"],"confirm_token":"`+token+`"}`)
	ask("no disc", "dicomdir_tree", `{"path":"cd-01/SUB"}`)
	for name, text := range answers {
		text, tokens := withoutConfirmTokens(t, text)
		for _, s := range secrets {
			if strings.Contains(text, s) {
				t.Errorf("%s answers %q:\n%s", name, s, text)
			}
			// A short word can stand in random bytes by chance.
			if len(s) >= 8 && strings.Contains(tokens, s) {
				t.Errorf("%s answers a confirm token that holds %q", name, s)
			}
		}
	}
	if !strings.Contains(answers["confirmed"], `"receptions":[`) || !strings.Contains(answers["confirmed"], "study_completion") {
		t.Errorf("the confirmed upload does not answer its receptions and how to follow them:\n%s", answers["confirmed"])
	}
	_ = r
	_ = m.close()
}

// TestMCPUploadTokenIsBoundToEachFilesTime guards the binding of a preview to
// the files it showed: a file of the selection rewritten in place at its old
// size (here only its time of change moves) makes the token one of another
// change, refused with nothing sent.
func TestMCPUploadTokenIsBoundToEachFilesTime(t *testing.T) {
	m, r, folder := discRig(t)
	args := `{"tenant":"lab1","path":"cd-01","select":["P1"]}`
	p := m.toolDoc("upload_selection", args)
	token, _ := p["confirmToken"].(string)
	if token == "" {
		t.Fatalf("preview: %v", p)
	}
	file := filepath.Join(folder, "cd-01", "DICOM", "P0000001", "S0000001", "R0000001", "I0000001")
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(file, later, later); err != nil {
		t.Fatal(err)
	}
	text, isErr := m.tool("upload_selection", strings.TrimSuffix(args, "}")+`,"confirm_token":"`+token+`"}`)
	if !isErr || !strings.Contains(text, "another change") {
		t.Errorf("a token after a file of the selection changed: %v %s", isErr, text)
	}
	if r.fake.LastRequest("/dicomweb/") != nil {
		t.Errorf("something was sent")
	}
	_ = m.close()
}

// TestMCPDiscFolderIsTheOneOpenedAtStart guards the one folder an assistant
// reads: it is opened when the server starts and every disc is reached
// through that handle, so the folder's path made a link to another folder
// afterwards still reads the folder named at start; and a disc's folder made
// a link out between the preview and the confirmation is refused, never
// followed, with nothing sent.
func TestMCPDiscFolderIsTheOneOpenedAtStart(t *testing.T) {
	m, r, folder := discRig(t)
	outside := t.TempDir()
	disc.Make(t, filepath.Join(outside, "cd-01"), []disc.File{{ID: "DICOM/I0000001", Source: filepath.Join("..", "receive", "testdata", "MR_small.dcm")}})
	// A first answer means the server has started and opened its folder.
	if text, isErr := m.tool("dicomdir_tree", `{"path":"cd-01"}`); isErr || !strings.Contains(text, `"images":3`) {
		t.Fatalf("the tree before the swap: %v %s", isErr, text)
	}
	moved := folder
	// Windows refuses to rename a folder a process holds open, which is
	// itself the guarantee; there the folder stays and only the disc inside
	// it is swapped below.
	if runtime.GOOS != "windows" {
		moved = folder + "-moved"
		if err := os.Rename(folder, moved); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(moved) })
		if err := os.Symlink(outside, folder); err != nil {
			t.Skipf("no symbolic links here: %v", err)
		}
		text, isErr := m.tool("dicomdir_tree", `{"path":"cd-01"}`)
		if isErr || !strings.Contains(text, `"images":3`) {
			t.Fatalf("after the folder's path became a link, the tree read another folder: %v %s", isErr, text)
		}
	}
	args := `{"tenant":"lab1","path":"cd-01","select":["P1"]}`
	p := m.toolDoc("upload_selection", args)
	token, _ := p["confirmToken"].(string)
	if token == "" {
		t.Fatalf("preview: %v", p)
	}
	cd := filepath.Join(moved, "cd-01")
	if err := os.Rename(cd, cd+"-away"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "cd-01"), cd); err != nil {
		t.Fatal(err)
	}
	text, isErr := m.tool("upload_selection", strings.TrimSuffix(args, "}")+`,"confirm_token":"`+token+`"}`)
	if !isErr || !strings.Contains(text, "symbolic link") {
		t.Errorf("a disc folder swapped for a link out was not refused: %v %s", isErr, text)
	}
	if r.fake.LastRequest("/dicomweb/") != nil {
		t.Errorf("something was sent")
	}
	_ = m.close()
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
