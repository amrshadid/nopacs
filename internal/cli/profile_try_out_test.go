// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"os"
	osexec "os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/deid/check"
	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/testkit"
	"github.com/amrshadid/nopacs/internal/trial"
)

// sourceDocument is the basic profile with a patient named by a constant and
// given the code of the table "subject".
func sourceDocument(onMissing string) string {
	return `{"bases": ["annex-e/basic:2026d"], "rules": [
	 {"name": "subject", "selector": {"keyword": "PatientID"}, "reason": "the study's codes",
	  "action": {"lookup": {"table": "subject", "onMissing": "` + onMissing + `"}}},
	 {"name": "name", "selector": {"keyword": "PatientName"}, "reason": "a placeholder name",
	  "action": {"replace": {"constant": "SUBJECT"}}}]}`
}

// sourceRun is a run with --out --json.
type sourceRun struct {
	Written    int `json:"written"`
	NotWritten int `json:"notWritten"`
	Skipped    int `json:"notDicomSkipped"`
	Other      int `json:"notRegularSkipped"`
	Files      []struct {
		File    string `json:"file"`
		Written bool   `json:"written"`
		Output  string `json:"output"`
		Reason  string `json:"reason"`
	} `json:"files"`
}

// runSource runs a de-identification and reads its answer.
func runSource(t *testing.T, args ...string) (sourceRun, result) {
	t.Helper()
	res := runWith(map[string]string{}, append([]string{"profile", "try", "--local", "--json"}, args...)...)
	var got sourceRun
	if err := json.Unmarshal([]byte(res.stdout), &got); err != nil {
		t.Fatalf("the answer: %v\n%+v", err, res)
	}
	return got, res
}

// filesUnder lists the files below dir.
func filesUnder(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			out = append(out, p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// identified writes two synthetic patients' files into a directory, each
// under a file name that holds the patient's name, and returns the files.
func identified(t *testing.T) (string, []testkit.IdentifiedFile) {
	t.Helper()
	files := testkit.IdentifiedFiles(t, filepath.Join("..", "receive", "testdata"), 2)
	in := filepath.Join(t.TempDir(), "Quorvanth-scans")
	if err := os.Mkdir(in, 0o700); err != nil {
		t.Fatal(err)
	}
	for i, f := range files {
		writeFile(t, in, "Quorvanth"+string("AB"[i])+".dcm", string(f.Bytes))
	}
	return in, files
}

// TestDeidentifyAtTheSource guards "profile try --local --out": each file
// the check after passes is written, named by its new UIDs and by nothing of
// the input, owner only; no value that identifies the input's patient is in
// its bytes or its path; the written files pass the check after when read
// back, against the values removed from the originals; and pydicom reads each
// with the PatientName and PatientID the profile sets.
func TestDeidentifyAtTheSource(t *testing.T) {
	in, files := identified(t)
	writeFile(t, in, "README.txt", "not DICOM")
	dir := t.TempDir()
	doc := writeFile(t, dir, "p.json", sourceDocument("LOOKUP_MISSING_QUARANTINE"))
	codes := writeFile(t, dir, "codes.csv", "value,code\nMRN-5800417,SUBJ01\nMRN-5810417,SUBJ02\n")
	out := filepath.Join(dir, "out")
	got, res := runSource(t, "--document", doc, "--lookup", "subject="+codes, "--out", out, in)
	if res.code != 0 || got.Written != 2 || got.NotWritten != 0 || got.Skipped != 1 {
		t.Fatalf("%+v", res)
	}
	written := filesUnder(t, out)
	if len(written) != 2 {
		t.Fatalf("files under --out: %v", written)
	}
	layout := regexp.MustCompile(`^2\.25\.[0-9]+[/\\]2\.25\.[0-9]+[/\\]2\.25\.[0-9]+\.dcm$`)
	for _, p := range written {
		rel, err := filepath.Rel(out, p)
		if err != nil || !layout.MatchString(rel) {
			t.Errorf("an output is not named by the new UIDs alone: %s", rel)
		}
		b, err := os.ReadFile(p) // #nosec G304 -- the test's own output.
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range testkit.IdentifiedSecrets {
			if bytes.Contains(b, []byte(secret)) || strings.Contains(rel, secret) {
				t.Errorf("%s holds %q", rel, secret)
			}
		}
		if runtime.GOOS != "windows" {
			for path, mode := range map[string]fs.FileMode{p: 0o600, filepath.Dir(p): 0o700, filepath.Dir(filepath.Dir(p)): 0o700, out: 0o700} {
				info, err := os.Stat(path)
				if err != nil || info.Mode().Perm() != mode {
					t.Errorf("%s: mode %v (%v), want %v", path, info.Mode().Perm(), err, mode)
				}
			}
		}
	}
	checkWrittenAgain(t, sourceDocument("LOOKUP_MISSING_QUARANTINE"), files, written)
	outsideCheck(t, out)
}

// checkWrittenAgain reads each written file with the check after, searching
// it for every value the engine removed from each original.
func checkWrittenAgain(t *testing.T, document string, files []testkit.IdentifiedFile, written []string) {
	t.Helper()
	p := mustExpand(t, document)
	var removed []trial.Kept
	var names []string
	for i := range files {
		names = append(names, string("AB"[i]))
	}
	_, err := trial.TryLocal(context.Background(), trial.LocalTrial{
		Expanded: p, Method: "test", Names: names,
		Read:  func(n string) ([]byte, error) { return files[strings.Index("AB", n)].Bytes, nil },
		Codes: []trial.LookupCode{{Table: "subject", Key: []byte("MRN-5800417"), Code: "SUBJ01"}, {Table: "subject", Key: []byte("MRN-5810417"), Code: "SUBJ02"}},
		Keep:  func(k trial.Kept) { removed = append(removed, k) },
	})
	if err != nil || len(removed) != len(files) {
		t.Fatalf("the originals: %v", err)
	}
	for _, path := range written {
		b, err := os.ReadFile(path) // #nosec G304 -- the test's own output.
		if err != nil {
			t.Fatal(err)
		}
		for _, k := range removed {
			if len(k.Trial.Record.Needles) == 0 {
				t.Fatal("no removed value to search for")
			}
			report, err := check.New(check.Options{MaxFileBytes: 1 << 26}).CheckWritten(context.Background(), bytes.NewReader(b), int64(len(b)),
				k.Trial.Record.Needles, k.Trial.Record.Written, nil)
			if err != nil || report.Searched == 0 {
				t.Errorf("%s fails the check after read back: %v (searched %d)", path, err, report.Searched)
			}
		}
	}
}

// outsideCheck has pydicom read the written files.
func outsideCheck(t *testing.T, out string) {
	t.Helper()
	py, named := os.LookupEnv("NOPACS_PYTHON")
	if !named {
		var err error
		if py, err = osexec.LookPath("python3"); err != nil {
			t.Skip("no Python: set NOPACS_PYTHON to a Python with pydicom")
		}
	}
	if b, err := osexec.Command(py, "-I", "-c", "import pydicom").CombinedOutput(); err != nil { // #nosec G204 -- the operator's interpreter.
		if named {
			t.Fatalf("NOPACS_PYTHON lacks pydicom: %v %s", err, b)
		}
		t.Skip("python3 lacks pydicom; set NOPACS_PYTHON for the outside check")
	}
	b, err := osexec.Command(py, "-I", filepath.Join("..", "..", "scripts", "check", "deid-out-pydicom.py"), out).CombinedOutput() // #nosec G204 -- the repository's script and the test's files.
	if err != nil {
		t.Fatalf("pydicom: %v %s", err, b)
	}
	t.Logf("pydicom: %s", b)
	var got []struct {
		Name    string `json:"name"`
		ID      string `json:"id"`
		Removed string `json:"removed"`
		Named   bool   `json:"named_by_uids"`
		Meta    bool   `json:"meta_uid"`
	}
	if err := json.Unmarshal(b, &got); err != nil || len(got) != 2 {
		t.Fatalf("pydicom's answer: %v %s", err, b)
	}
	ids := map[string]bool{}
	for _, f := range got {
		ids[f.ID] = true
		if f.Name != "SUBJECT" || f.Removed != "YES" || !f.Named || !f.Meta {
			t.Errorf("pydicom reads %+v", f)
		}
	}
	if !ids["SUBJ01"] || !ids["SUBJ02"] {
		t.Errorf("pydicom reads the IDs %v", ids)
	}
}

// TestDeidentifyAtTheSourceFailsClosed guards that a file that is not judged
// safe is never written, each with its reason and exit 5: one the check after
// holds, one a lookup has no code for (a rule that would assign the next
// code included, whose file the engine does produce), one that is not DICOM,
// and one whose rule writes an archive's label, which only a server has.
func TestDeidentifyAtTheSourceFailsClosed(t *testing.T) {
	in, _ := identified(t)
	dir := t.TempDir()
	text := writeFile(t, dir, "notes.dcm", "not a DICOM file")
	codes := writeFile(t, dir, "codes.csv", "MRN-5800417,SUBJ01\n")
	keeps := `{"bases": ["annex-e/basic:2026d"], "rules": [{"name": "keeps", "selector": {"keyword": "StudyDescription"},
	 "action": {"set": {"constant": "MRN-5800417"}}, "reason": "writes back a value the profile removes"}]}`
	label := `{"bases": ["annex-e/basic:2026d"], "rules": [{"name": "subject", "selector": {"keyword": "ClinicalTrialSubjectID"},
	 "action": {"set": {"template": "{label:patient}"}}, "reason": "the archive's label"}]}`
	for name, c := range map[string]struct {
		document, reason string
		written, refused int
		lookup           bool
	}{
		"held by the check after": {document: keeps, reason: "held: residual_value", written: 1, refused: 2},
		"a code missing":          {document: sourceDocument("LOOKUP_MISSING_QUARANTINE"), reason: "no code in the lookup table subject", written: 1, refused: 2, lookup: true},
		"a code to assign":        {document: sourceDocument("LOOKUP_MISSING_ASSIGN"), reason: "no code in the lookup table subject", written: 1, refused: 2, lookup: true},
		"an archive's label":      {document: label, reason: "held: deid_failed (bad_value", refused: 3},
	} {
		out := filepath.Join(t.TempDir(), "out")
		args := []string{"--document", writeFile(t, t.TempDir(), "p.json", c.document), "--out", out}
		if c.lookup {
			args = append(args, "--lookup", "subject="+codes)
		}
		got, res := runSource(t, append(args, in, text)...)
		if res.code != 5 || got.Written != c.written || got.NotWritten != c.refused || len(filesUnder(t, out)) != c.written {
			t.Errorf("%s: written %d, not %d, on disk %v; %+v", name, got.Written, got.NotWritten, filesUnder(t, out), res)
			continue
		}
		reasons := ""
		for _, f := range got.Files {
			if f.Written == (f.Reason != "") || f.Written == (f.Output == "") {
				t.Errorf("%s: %+v", name, f)
			}
			reasons += f.Reason + "\n"
		}
		if !strings.Contains(reasons, c.reason) || !strings.Contains(reasons, "not_dicom") {
			t.Errorf("%s: reasons\n%s", name, reasons)
		}
	}
}

// TestDeidentifyAtTheSourceNeverReplaces guards that an output that exists is
// not replaced: two inputs of one instance give one output, the second
// reported, the first's bytes untouched.
func TestDeidentifyAtTheSourceNeverReplaces(t *testing.T) {
	files := testkit.IdentifiedFiles(t, filepath.Join("..", "receive", "testdata"), 1)
	dir := t.TempDir()
	one := writeFile(t, dir, "one.dcm", string(files[0].Bytes))
	two := writeFile(t, dir, "two.dcm", string(files[0].Bytes))
	doc := writeFile(t, dir, "p.json", basicJSON)
	out := filepath.Join(dir, "out")
	got, res := runSource(t, "--document", doc, "--out", out, one, two)
	if res.code != 5 || got.Written != 1 || got.NotWritten != 1 || !strings.Contains(got.Files[1].Reason, "never replaces a file") {
		t.Fatalf("%+v", res)
	}
	if on := filesUnder(t, out); len(on) != 1 || on[0] != got.Files[0].Output {
		t.Fatalf("on disk: %v", on)
	}
	res = runWith(map[string]string{}, "profile", "try", "--local", "--document", doc, "--out", out, one)
	if res.code != 0 || !strings.Contains(res.stdout, "1 written, 0 not written") || !strings.Contains(res.stdout, "keys of this run alone") {
		t.Errorf("a second run, its own keys and so its own names: %+v", res)
	}
}

// TestDeidentifyAtTheSourceTemplate guards that --local applies the pixel
// templates of --template-file: without it an image a template rule would
// fill is held and not written, with it the image is written filled.
func TestDeidentifyAtTheSourceTemplate(t *testing.T) {
	dir := t.TempDir()
	original, err := os.ReadFile(filepath.Join("..", "receive", "testdata", testkit.PixelTemplateImage))
	if err != nil {
		t.Fatal(err)
	}
	image := writeFile(t, dir, "us.dcm", string(original))
	document, err := protojson.Marshal(testkit.PixelTemplateProfile())
	if err != nil {
		t.Fatal(err)
	}
	doc := writeFile(t, dir, "p.json", string(document))
	templates := writeFile(t, dir, "t.json", `[{"manufacturer": "sonosite, INC.", "model": "TURBO", "rows": 240, "columns": 320,
	 "rectangles": [{"x": 2, "y": 3, "width": 10, "height": 5}]}]`)
	got, res := runSource(t, "--document", doc, "--out", filepath.Join(dir, "none"), image)
	if res.code != 5 || got.Written != 0 || !strings.Contains(got.Files[0].Reason, "no_pixel_template") {
		t.Fatalf("without a template: %+v", res)
	}
	got, res = runSource(t, "--document", doc, "--template-file", templates, "--out", filepath.Join(dir, "out"), image)
	if res.code != 0 || got.Written != 1 {
		t.Fatalf("with a template: %+v", res)
	}
	b, err := os.ReadFile(got.Files[0].Output)
	if err != nil || !testkit.FilledByTemplate(t, original, b) {
		t.Errorf("the image is not filled: %v", err)
	}
}

// TestDeidentifyAtTheSourceFlags guards that --out and --lookup are refused
// without --local, and --out with the flags of the element table.
func TestDeidentifyAtTheSourceFlags(t *testing.T) {
	dir := t.TempDir()
	doc := writeFile(t, dir, "p.json", basicJSON)
	for _, args := range [][]string{
		{"profile", "try", "lab1", "--document", doc, "--out", dir, doc},
		{"profile", "try", "lab1", "--document", doc, "--lookup", "a=" + doc, doc},
		{"profile", "try", "--local", "--document", doc, "--out", dir, "--show-values", doc},
		{"profile", "try", "--local", "--document", doc, "--lookup", "nofile", doc},
	} {
		if res := runWith(map[string]string{}, args...); res.code != 2 {
			t.Errorf("%v: %+v", args, res)
		}
	}
}

// mustExpand expands a document as a local run does.
func mustExpand(t *testing.T, document string) *v1.ExpandedProfile {
	t.Helper()
	var doc v1.ProfileDocument
	if err := protojson.Unmarshal([]byte(document), &doc); err != nil {
		t.Fatal(err)
	}
	e, ps := profile.Expand(&doc, profile.Shipped())
	if len(ps) > 0 {
		t.Fatal(ps)
	}
	return e
}

// TestDeidentifyAtTheSourceKeepsOutApart guards that --out is never inside
// what is read, nor what is read inside it, a link to either included: a
// second run would write the first run's files again under new UIDs.
func TestDeidentifyAtTheSourceKeepsOutApart(t *testing.T) {
	files := testkit.IdentifiedFiles(t, filepath.Join("..", "receive", "testdata"), 1)
	dir := t.TempDir()
	in := filepath.Join(dir, "in")
	if err := os.MkdirAll(filepath.Join(in, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	one := writeFile(t, in, "one.dcm", string(files[0].Bytes))
	doc := writeFile(t, dir, "p.json", basicJSON)
	cases := map[string][2]string{
		"out is the input":            {in, in},
		"out inside the input":        {filepath.Join(in, "out"), in},
		"out deeper in the input":     {filepath.Join(in, "sub", "a", "b"), in},
		"out dots back into it":       {filepath.Join(dir, "x", "..", "in", "out"), in},
		"an input file under the out": {in, one},
		"an input under the out":      {dir, in},
	}
	if runtime.GOOS != "windows" {
		link := filepath.Join(dir, "link")
		if err := os.Symlink(in, link); err != nil {
			t.Fatal(err)
		}
		cases["out through a link into the input"] = [2]string{filepath.Join(link, "out"), in}
	}
	for name, c := range cases {
		res := runWith(map[string]string{}, "profile", "try", "--local", "--document", doc, "--out", c[0], c[1])
		if res.code != 2 || !strings.Contains(res.stderr, "--out") {
			t.Errorf("%s: %+v", name, res)
		}
	}
	if got := filesUnder(t, in); len(got) != 1 {
		t.Errorf("files under the input: %v", got)
	}
	// A directory whose name only begins as the input's is apart from it.
	if res := runWith(map[string]string{}, "profile", "try", "--local", "--document", doc, "--out", in+"-out", in); res.code != 0 {
		t.Errorf("a sibling directory: %+v", res)
	}
	// A link followed by "..": the out is read by its text, beside the
	// link, and nothing is made where the system would follow the link,
	// inside the input.
	if runtime.GOOS != "windows" {
		into := filepath.Join(dir, "into-sub")
		if err := os.Symlink(filepath.Join(in, "sub"), into); err != nil {
			t.Fatal(err)
		}
		if res := runWith(map[string]string{}, "profile", "try", "--local", "--document", doc,
			"--out", filepath.Join(dir, "into-sub")+string(filepath.Separator)+".."+string(filepath.Separator)+"out9", in); res.code != 0 {
			t.Errorf("an out through a link and dots: %+v", res)
		}
		if _, err := os.Stat(filepath.Join(in, "out9")); !os.IsNotExist(err) {
			t.Errorf("a directory was made inside the input through the link: %v", err)
		}
		if got := filesUnder(t, filepath.Join(dir, "out9")); len(got) != 1 {
			t.Errorf("files under the out beside the link: %v", got)
		}
	}
}

// TestDeidentifyAtTheSourceEmptyOut guards that an empty --out, as a script
// with an unset variable gives, is a usage error and not a trial that exits 0.
func TestDeidentifyAtTheSourceEmptyOut(t *testing.T) {
	dir := t.TempDir()
	doc := writeFile(t, dir, "p.json", basicJSON)
	ct := filepath.Join("..", "receive", "testdata", "ct5n-2062.dcm")
	for _, args := range [][]string{
		{"profile", "try", "--local", "--document", doc, "--out=", ct},
		{"profile", "try", "--local", "--document", doc, "--out", "", ct},
		{"profile", "try", "lab1", "--document", doc, "--out=", ct},
	} {
		if res := runWith(map[string]string{}, args...); res.code != 2 || !strings.Contains(res.stderr, "--out names no directory") {
			t.Errorf("%v: %+v", args, res)
		}
	}
}

// TestDeidentifyAtTheSourceCountsSkipped guards that a link under an input is
// counted as a link, not as a file that is not DICOM.
func TestDeidentifyAtTheSourceCountsSkipped(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a link needs a privilege there")
	}
	in, _ := identified(t)
	dir := t.TempDir()
	writeFile(t, in, "README.txt", "not DICOM")
	if err := os.Symlink(filepath.Join(in, "QuorvanthA.dcm"), filepath.Join(in, "link.dcm")); err != nil {
		t.Fatal(err)
	}
	doc := writeFile(t, dir, "p.json", basicJSON)
	got, res := runSource(t, "--document", doc, "--out", filepath.Join(dir, "out"), in)
	if res.code != 0 || got.Written != 2 || got.Skipped != 1 || got.Other != 1 {
		t.Fatalf("%+v", res)
	}
	res = runWith(map[string]string{}, "profile", "try", "--local", "--document", doc, "--out", filepath.Join(dir, "again"), in)
	if !strings.Contains(res.stdout, "1 other file(s) under the directories do not begin as DICOM") || !strings.Contains(res.stdout, "1 link(s) or other entries") {
		t.Errorf("%s", res.stdout)
	}
}

// TestProfileTrySendsATemplatesStation guards that a --template-file's
// station is sent with each template: without it a station's template is
// tried on every station of the device.
func TestProfileTrySendsATemplatesStation(t *testing.T) {
	r := newRig(t)
	dir := t.TempDir()
	doc := writeFile(t, dir, "p.json", basicJSON)
	templates := writeFile(t, dir, "t.json", `[{"manufacturer": "maker", "model": "m", "station": "US-2", "rows": 240, "columns": 320,
	 "rectangles": [{"x": 0, "y": 0, "width": 10, "height": 5}]}]`)
	ct := filepath.Join("..", "receive", "testdata", "ct5n-2062.dcm")
	r.must("tenant", "create", "lab1")
	r.fake.SetTrialAnswer(&v1.TryProfileResponse{})
	r.must("profile", "try", "lab1", "--document", doc, "--template-file", templates, ct)
	sent := r.fake.TrialRequests()
	if len(sent) != 1 || len(sent[0].GetPixelTemplates()) != 1 || sent[0].GetPixelTemplates()[0].GetStation() != "US-2" {
		t.Fatalf("sent: %v", sent)
	}
}
