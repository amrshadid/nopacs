// SPDX-License-Identifier: Apache-2.0

package download_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/filebase"
	"github.com/amrshadid/go-dicom/filereader"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/cli/download"
)

// The variables of the media outside check, listed in docs/develop/testing.md:
// the Python with pydicom that runs scripts/check/media-pydicom.py, the
// directory of dcmtk's programs (dcmmkdir, dcmdump, dcmconv), and, when set,
// the bin directory of dcm4che's tools, whose dcmdir is a third reader.
const (
	pythonMediaEnv  = "NOPACS_CHECK_MEDIA_PYTHON"
	dcmtkMediaEnv   = "NOPACS_DCMTK"
	dcm4cheMediaEnv = "NOPACS_DCM4CHE"
)

// outside holds what the outside check needs and skips the test without it.
type outside struct {
	t      *testing.T
	python string
	dcmtk  string
}

func needOutside(t *testing.T) *outside {
	t.Helper()
	python := os.Getenv(pythonMediaEnv)
	if python == "" {
		t.Skip(pythonMediaEnv + " is not set; `make check-media` runs this check with pydicom and dcmtk")
	}
	dcmtk := os.Getenv(dcmtkMediaEnv)
	if dcmtk == "" {
		t.Fatal(dcmtkMediaEnv + " names dcmtk's directory, which the media check needs with " + pythonMediaEnv)
	}
	return &outside{t: t, python: python, dcmtk: dcmtk}
}

// tool runs one of dcmtk's programs in dir and returns its output and error.
func (o *outside) tool(dir, name string, args ...string) (string, error) {
	o.t.Helper()
	cmd := exec.Command(filepath.Join(o.dcmtk, name), args...) // #nosec G204 -- dcmtk's directory is the operator's own.
	cmd.Dir = dir
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return out.String(), err
}

// pydicom has pydicom's FileSet read dir and compare it with the instances
// (SOP Instance UID to Patient ID) it must index.
func (o *outside) pydicom(dir, id string, instances map[string]string) {
	o.t.Helper()
	cfg, _ := json.Marshal(map[string]any{"dir": dir, "file_set_id": id, "instances": instances})
	p := filepath.Join(o.t.TempDir(), "want.json")
	if err := os.WriteFile(p, cfg, 0o600); err != nil {
		o.t.Fatal(err)
	}
	cmd := exec.Command(o.python, "-I", filepath.Join("..", "..", "..", "scripts", "check", "media-pydicom.py"), p) // #nosec G204 -- the operator's interpreter and this repository's script.
	out, err := cmd.CombinedOutput()
	if err != nil {
		o.t.Fatalf("pydicom's FileSet does not agree with the set: %v\n%s", err, out)
	}
	o.t.Logf("%s", out)
}

// fileIDs counts the file IDs dcmdump lists for the DICOMDIR in dir.
func (o *outside) fileIDs(dir string) int {
	o.t.Helper()
	out, err := o.tool(dir, "dcmdump", "+P", "ReferencedFileID", "DICOMDIR")
	if err != nil {
		o.t.Fatalf("dcmdump cannot read the DICOMDIR: %v\n%s", err, out)
	}
	return strings.Count(out, "(0004,1500)")
}

// dcm4che has dcm4che's dcmdir list the DICOMDIR in dir, when
// dcm4cheMediaEnv names its tools, and fails the test unless the instances
// its records reference (Referenced SOP Instance UID in File, PS3.10 F.3)
// are exactly those of want: a reader written apart from dcmtk and pydicom,
// in another language, finds every file the index must hold and no other.
func (o *outside) dcm4che(dir string, want map[string]string) {
	o.t.Helper()
	bin := os.Getenv(dcm4cheMediaEnv)
	if bin == "" {
		o.t.Logf("%s is not set; dcm4che's dcmdir is not run", dcm4cheMediaEnv)
		return
	}
	// A wide line: dcmdir cuts a line at its width (78 by default), which
	// would cut a long UID.
	cmd := exec.Command(filepath.Join(bin, "dcmdir"), "-w", "500", "-l", "DICOMDIR") // #nosec G204 G702 -- dcm4che's directory is the operator's own.
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		o.t.Fatalf("dcm4che's dcmdir cannot list the DICOMDIR: %v\n%s", err, out)
	}
	got := map[string]bool{}
	for _, line := range strings.Split(string(out), "\n") {
		if !strings.HasPrefix(line, "(0004,1511) UI [") {
			continue
		}
		uid, _, ok := strings.Cut(strings.TrimPrefix(line, "(0004,1511) UI ["), "]")
		if ok {
			got[uid] = true
		}
	}
	for uid := range want {
		if !got[uid] {
			o.t.Errorf("dcm4che's dcmdir lists no record of %s", uid)
		}
	}
	if len(got) != len(want) {
		o.t.Errorf("dcm4che's dcmdir lists %d instances, want %d\n%s", len(got), len(want), out)
	}
}

// syntaxOf reads the transfer syntax a DICOM file is stored in.
func syntaxOf(t *testing.T, data []byte) string {
	t.Helper()
	df, err := filereader.ReadDICOMFileWithOptions(filebase.NewFileReader(bytes.NewReader(data)), filereader.ReadOptions{SkipBulkData: true})
	if err != nil {
		t.Fatal(err)
	}
	return df.GetDataset().TransferSyntaxUID()
}

// idsOf reads the SOP Instance UID and the Patient ID of a DICOM file.
func idsOf(t *testing.T, data []byte) (sop, patient string) {
	t.Helper()
	df, err := filereader.ReadDICOMFileWithOptions(filebase.NewFileReader(bytes.NewReader(data)), filereader.ReadOptions{SkipBulkData: true})
	if err != nil {
		t.Fatal(err)
	}
	text := func(g, e uint16) string {
		el, ok := df.GetDataset().Get(tag.New(g, e))
		if !ok {
			return ""
		}
		raw, _ := el.Bytes()
		return strings.TrimRight(string(raw), " \x00")
	}
	return text(0x0008, 0x0018), text(0x0010, 0x0020)
}

// TestMediaSetsWithOutsideTools guards the file-set against tools that are not
// nopacs': pydicom's FileSet reads a downloaded set (every file where its
// record says, every UID and patient as the file holds them, nothing left out
// of the index), dcmdump lists a file ID for each file, dcm4che's dcmdir (when
// its tools are named) lists a record of each instance, and dcmmkdir appends a
// file to the set's DICOMDIR with its own consistency checks and the set
// reads back with one more instance.
func TestMediaSetsWithOutsideTools(t *testing.T) {
	o := needOutside(t)
	r := newMediaRig(t, diskSet)
	dir := filepath.Join(t.TempDir(), "disc")
	if _, err := download.Run(context.Background(), download.Options{Client: r.c, Tenant: "lab1", Refs: [][]string{{"pat-a"}, {"pat-b"}},
		Dir: dir, Layout: download.LayoutMedia, FileSetID: download.FileSetID("Outside Check")}); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{}
	for _, in := range r.insts {
		sop, patient := idsOf(t, in.Data)
		want[sop] = patient
	}
	o.pydicom(dir, "OUTSIDE_CHECK", want)
	if n := o.fileIDs(dir); n != len(want) {
		t.Errorf("dcmdump lists %d file IDs, want %d", n, len(want))
	}
	o.dcm4che(dir, want)

	extra := corpus(t, "CT_small.dcm")
	id := filepath.Join("DICOM", "ZZZZZZZZ", "Z0000001")
	if err := os.MkdirAll(filepath.Join(dir, filepath.Dir(id)), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, id), extra, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := o.tool(dir, "dcmmkdir", "+A", "+id", ".", "+D", "DICOMDIR", "+F", "OUTSIDE_CHECK", "-Pgp", "-W", id); err != nil {
		t.Fatalf("dcmmkdir cannot append to the DICOMDIR: %v\n%s", err, out)
	}
	sop, patient := idsOf(t, extra)
	want[sop] = patient
	o.pydicom(dir, "OUTSIDE_CHECK", want)
	if n := o.fileIDs(dir); n != len(want) {
		t.Errorf("after dcmmkdir +A, dcmdump lists %d file IDs, want %d", n, len(want))
	}
}

// TestExplicitMediaSetIsAcceptedByTheGeneralPurposeProfile guards the claim of
// the uncompressed profile: with --media-syntax explicit a set whose archive
// holds RLE, JPEG-LS and JPEG 2000 images ends in Explicit VR Little Endian
// only (the copies are made by dcmtk's dcmdrle and dcmdjpls, the outside
// tools the stand-in server answers with), claims STD-GEN-CD, and dcmmkdir with that profile
// (-Pgp) indexes every file of the set; the same files left as stored claim no
// profile and dcmmkdir refuses the compressed ones, so the claim is made for
// what the tool agrees to.
func TestExplicitMediaSetIsAcceptedByTheGeneralPurposeProfile(t *testing.T) {
	o := needOutside(t)
	files := map[string][]string{"pat-a/stu-1/ser-1": {"SC_rgb_rle_2frame.dcm", "MR_small_jpeg_ls_lossless.dcm", "ct2n-6293.dcm"}}
	r := newMediaRig(t, files)
	converted := map[string][]byte{}
	work := t.TempDir()
	for _, in := range r.insts {
		sop, _ := idsOf(t, in.Data)
		src, dst := filepath.Join(work, sop+".src"), filepath.Join(work, sop+".explicit")
		if err := os.WriteFile(src, in.Data, 0o600); err != nil {
			t.Fatal(err)
		}
		// dcmtk's own decoder for each compressed syntax; an instance already
		// in Explicit VR Little Endian is served as stored.
		decoder := map[string]string{"1.2.840.10008.1.2.5": "dcmdrle", "1.2.840.10008.1.2.4.80": "dcmdjpls"}[syntaxOf(t, in.Data)]
		if decoder == "" {
			converted[sop] = in.Data
			continue
		}
		if out, err := o.tool(work, decoder, src, dst); err != nil {
			t.Fatalf("%s cannot decode %s: %v\n%s", decoder, sop, err, out)
		}
		b, err := os.ReadFile(dst)
		if err != nil {
			t.Fatal(err)
		}
		converted[sop] = b
	}
	if len(converted) != len(r.insts) {
		t.Fatalf("%d instances have an Explicit VR Little Endian copy, want %d", len(converted), len(r.insts))
	}
	r.fake.DICOMwebHandler = func(w http.ResponseWriter, req *http.Request) {
		uid := req.URL.Path[strings.LastIndex(req.URL.Path, "/")+1:]
		b, ok := converted[uid]
		if !ok {
			http.Error(w, "not convertible", http.StatusNotAcceptable)
			return
		}
		answerWith(b, new(string))(w, req)
	}
	dir := filepath.Join(t.TempDir(), "disc")
	res, err := download.Run(context.Background(), download.Options{Client: r.c, Tenant: "lab1", Refs: [][]string{{"pat-a"}}, Dir: dir,
		Layout: download.LayoutMedia, MediaExplicit: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("media report: %+v", res.Media)
	if res.Media == nil || res.Media.Profile != "STD-GEN-CD" || res.Media.Converted != 2 {
		t.Fatalf("the report %+v, want the profile claimed after two conversions", res.Media)
	}
	want := map[string]string{}
	for _, in := range r.insts {
		sop, patient := idsOf(t, in.Data)
		want[sop] = patient
	}
	o.pydicom(dir, "", want)
	built := t.TempDir()
	if o, err := o.tool(dir, "dcmmkdir", "-Pgp", "+r", "+id", dir, "+D", filepath.Join(built, "DICOMDIR"), "+F", "CHECK", "DICOM"); err != nil {
		t.Fatalf("dcmmkdir -Pgp refuses the set the profile was claimed for: %v\n%s", err, o)
	}
	if n := o.fileIDs(built); n != len(r.insts) {
		t.Errorf("dcmmkdir indexed %d files, want %d", n, len(r.insts))
	}

	stored := filepath.Join(t.TempDir(), "stored")
	sres, err := download.Run(context.Background(), download.Options{Client: r.c, Tenant: "lab1", Refs: [][]string{{"pat-a"}}, Dir: stored, Layout: download.LayoutMedia})
	if err != nil {
		t.Fatal(err)
	}
	if sres.Media.Profile != "" {
		t.Errorf("a set of compressed files as stored claims %q", sres.Media.Profile)
	}
	// dcmmkdir leaves a file whose syntax the profile does not allow out of
	// the index and says so on standard error.
	out, _ := o.tool(stored, "dcmmkdir", "-Pgp", "+r", "+id", stored, "+D", filepath.Join(t.TempDir(), "DICOMDIR"), "DICOM")
	if !strings.Contains(out, "LittleEndianExplicit expected but RLELossless found") || !strings.Contains(out, "2 file(s) cannot be added") {
		t.Errorf("dcmmkdir -Pgp did not refuse the compressed files of the stored set:\n%s", out)
	}
}
