// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/filebase"
	"github.com/amrshadid/go-dicom/filereader"
)

// transcodePythonEnv names the Python, with dicomweb-client, pydicom,
// pylibjpeg and Pillow, that runs the outside check of transcoding
// (docs/develop/testing.md). Set, even to nothing, it means the check was
// asked for, and a missing interpreter fails it.
const transcodePythonEnv = "NOPACS_CHECK_TRANSCODE_PYTHON"

// TestTranscodedReadsWithDicomwebClient guards DICOMweb's lossless
// transcoding against clients that are not NoPACs': an archive of RLE, JPEG-LS
// lossless and JPEG 2000 lossless instances and a CT is read by
// dicomweb-client asking Explicit VR Little Endian (every instance decoded,
// its samples pydicom's), `*` (the stored bytes) and a lossy syntax (406),
// and drawn as renders that Pillow decodes, a CT window changing the picture
// as pydicom's apply_windowing does within one gray level
// (scripts/check/transcode.py web). It fails on any difference.
func TestTranscodedReadsWithDicomwebClient(t *testing.T) {
	t.Parallel()
	python, asked := os.LookupEnv(transcodePythonEnv)
	if !asked {
		t.Skip(transcodePythonEnv + " is not set; it names a Python with dicomweb-client, pydicom, pylibjpeg and Pillow")
	}
	if python == "" {
		t.Fatal(transcodePythonEnv + " is empty; name an interpreter that has dicomweb-client, pydicom, pylibjpeg and Pillow")
	}
	// The MR files of the corpus share one SOP Instance UID; each is made
	// another instance of the series, as the other corpus checks do.
	files := [][]byte{corpusFile(t, "MR_small_RLE.dcm"), reUID(t, corpusFile(t, "MR_small_jpeg_ls_lossless.dcm"), '3'),
		reUID(t, corpusFile(t, "MR_small_jp2klossless.dcm"), '4'), corpusFile(t, "SC_rgb_rle_2frame.dcm"), corpusFile(t, "CT_small.dcm")}
	// Archived beside them, read by their own checks: a JPEG Baseline
	// image stored without Lossy Image Compression nor its method, whose
	// decoded copy must say both (PS3.3 C.7.6.1.1.5), and a copy of the CT
	// whose header alone marks it lossy, left out of a retrieve of the
	// study in JPEG-LS lossless (206).
	corpus := os.Getenv("NOPACS_PYDICOM_CORPUS")
	if corpus == "" {
		t.Fatal("NOPACS_PYDICOM_CORPUS is empty; name pydicom's test_files directory")
	}
	jpeg, err := os.ReadFile(filepath.Join(corpus, "SC_rgb_jpeg_dcmtk.dcm")) // #nosec G304 G703 -- a file of the public corpus the operator names.
	if err != nil {
		t.Fatal(err)
	}
	unmarked := withoutShort(t, withoutShort(t, reUID(t, jpeg, '5'), 0x0028, 0x2110), 0x0028, 0x2114)
	lossy := markedLossy(t)
	f := newPlaceFixture(t)
	a := receiveArchive(t, f, append(append([][]byte{}, files...), unmarked, lossy))
	s := serveWeb(t, f.env)
	work := t.TempDir()
	extra := map[string]string{}
	for name, b := range map[string][]byte{"unmarked": unmarked, "lossy": lossy} {
		p := filepath.Join(work, name+".dcm")
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
		extra[name] = p
		delete(a.sent, uidsOfFile(t, b).sop)
	}
	var paths []string
	ct := ""
	for uid, b := range a.sent {
		name := filepath.Join(work, uid+".dcm")
		if err := os.WriteFile(name, b, 0o600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, name)
		if p, err := filereader.ReadDICOMFileWithOptions(filebase.NewFileReader(strings.NewReader(string(b))), filereader.ReadOptions{SkipBulkData: true}); err == nil {
			if m, _ := p.GetDataset().GetTextValue(0x00080060); strings.TrimSpace(m) == "CT" {
				ct = uid
			}
		}
	}
	spec, err := json.Marshal(map[string]any{"files": paths, "ct": ct, "unmarked": extra["unmarked"], "partial": extra["lossy"]})
	if err != nil {
		t.Fatal(err)
	}
	specFile := filepath.Join(work, "spec.json")
	if err := os.WriteFile(specFile, spec, 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(python, "-I", filepath.Join("..", "..", "scripts", "check", "transcode.py"), "web", specFile, s.url+"/tenants/lab1/dicom-web") // #nosec G204 -- the operator's interpreter.
	cmd.Env = append(os.Environ(), "NOPACS_DICOMWEB_KEY="+f.lab1Reader.key)
	out, err := cmd.CombinedOutput()
	t.Logf("%s", out)
	if err != nil {
		t.Fatalf("the check with dicomweb-client failed: %v", err)
	}
	if !strings.Contains(string(out), "transcode web: 0 differ") {
		t.Fatal("the check did not report that nothing differs")
	}
}
