// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// picturesClientCheck asks for rendered frames, thumbnails and decoded
// frames with clients that are not NoPACs', dicomweb-client for what it
// has methods for and curl for the thumbnails it has none for, and
// compares each answer with pydicom's reading of the file received. It
// prints one line a check and a last line with how many differ.
const picturesClientCheck = `
import io, subprocess, sys, tempfile
import numpy as np
import pydicom
from PIL import Image
from dicomweb_client.api import DICOMwebClient
from pydicom.pixels import apply_modality_lut, apply_windowing
from requests.exceptions import HTTPError

url, key, ct_file, multi_file, j2k_file, native_file = sys.argv[1:7]
client = DICOMwebClient(url, headers={"Authorization": "Bearer " + key})
checks, failures = 0, 0

def check(name, ok, detail):
    global checks, failures
    checks += 1
    failures += 0 if ok else 1
    print(("ok   " if ok else "FAIL ") + name + ": " + detail)

def uids(ds):
    return ds.StudyInstanceUID, ds.SeriesInstanceUID, ds.SOPInstanceUID

ct = pydicom.dcmread(ct_file)
picture = client.retrieve_instance_rendered(*uids(ct), media_types=("image/jpeg",),
                                            params={"window": "40,400,linear", "quality": "100"})
got = np.asarray(Image.open(io.BytesIO(picture)).convert("L"), dtype=np.float64)
ct.WindowCenter, ct.WindowWidth, ct.VOILUTFunction = 40, 400, "LINEAR"
values = apply_windowing(apply_modality_lut(ct.pixel_array, ct), ct)
bits = ct.BitsStored
low, high = (0, 2**bits - 1) if ct.PixelRepresentation == 0 else (-(2**(bits - 1)), 2**(bits - 1) - 1)
low, high = low * float(ct.RescaleSlope) + float(ct.RescaleIntercept), high * float(ct.RescaleSlope) + float(ct.RescaleIntercept)
want = np.round((values - low) / (high - low) * 255)
diff = np.abs(got - want)
check("retrieve_instance_rendered CT window 40,400", got.shape == want.shape and diff.max() <= 6,
      "%d bytes of JPEG, %s, max difference from pydicom %.0f, mean %.3f" % (len(picture), got.shape, diff.max(), diff.mean()))

multi = pydicom.dcmread(multi_file)
png = client.retrieve_instance_frames_rendered(*uids(multi), frame_numbers=[2], media_types=("image/png",))
got = np.asarray(Image.open(io.BytesIO(png)).convert("RGB"), dtype=np.float64)
# pydicom hands back a YBR_FULL_422 JPEG frame converted to RGB.
want = multi.pixel_array[1].astype(np.float64)
diff = np.abs(got - want)
check("retrieve_instance_frames_rendered frame 2 as PNG", png[:8] == b"\x89PNG\r\n\x1a\n" and got.shape == want.shape and diff.mean() <= 3,
      "%d bytes of PNG, %s, mean difference from pydicom's decoded and RGB frame %.3f, max %.0f" % (len(png), got.shape, diff.mean(), diff.max()))

try:
    client.retrieve_instance_rendered(*uids(multi), media_types=("image/gif",))
    check("retrieve_instance_rendered as image/gif", False, "answered")
except HTTPError as e:
    check("retrieve_instance_rendered as image/gif", e.response.status_code == 406, "HTTP %d" % e.response.status_code)

j2k, native = pydicom.dcmread(j2k_file), pydicom.dcmread(native_file)
frames = client.retrieve_instance_frames(*uids(j2k), frame_numbers=[1],
                                         media_types=(("application/octet-stream", "1.2.840.10008.1.2.1"),))
want = native.pixel_array.astype("<i2" if native.PixelRepresentation else "<u2").tobytes()
check("retrieve_instance_frames JPEG 2000 decoded", len(frames) == 1 and frames[0] == want,
      "%d bytes, equal to pydicom's samples of the native file: %s" % (len(frames[0]), frames[0] == want))

for level, path in (("study", "/studies/%s/thumbnail" % multi.StudyInstanceUID),
                    ("series", "/studies/%s/series/%s/thumbnail" % (multi.StudyInstanceUID, multi.SeriesInstanceUID))):
    with tempfile.NamedTemporaryFile(suffix=".jpg") as tmp:
        meta = subprocess.run(["curl", "-sS", "-H", "Authorization: Bearer " + key, "-H", "Accept: image/jpeg",
                               "-o", tmp.name, "-w", "%{http_code} %{content_type}", url + path],
                              capture_output=True, check=True).stdout.decode()
        status, media = meta.split(" ", 1)
        size = Image.open(tmp.name).size if status == "200" else None
    check("curl " + level + " thumbnail", status == "200" and media == "image/jpeg" and size == (128, 96),
          "HTTP %s %s, %s" % (status, media, size))

print("%d checks; %d differ" % (checks, failures))
sys.exit(1 if failures else 0)
`

// TestDICOMwebPicturesWithDicomwebClient guards rendered frames,
// thumbnails and decoded frames against clients that are not NoPACs':
// dicomweb-client's retrieve_instance_rendered (a CT frame with a window,
// compared with pydicom's own windowing of the file),
// retrieve_instance_frames_rendered (a frame of a three-frame JPEG as PNG,
// compared with pydicom's decoded frame), a 406 for image/gif, and
// retrieve_instance_frames of a JPEG 2000 frame decoded (compared with
// pydicom's samples of the native file it was made from); curl for the
// study's and the series' thumbnails, which dicomweb-client has no method
// for. It needs the Python dicomwebPythonEnv names, with Pillow and NumPy
// too, and curl on the PATH; the script's output is logged.
func TestDICOMwebPicturesWithDicomwebClient(t *testing.T) {
	t.Parallel()
	python, asked := os.LookupEnv(dicomwebPythonEnv)
	if !asked {
		t.Skip(dicomwebPythonEnv + " is not set; it names a Python with dicomweb-client, pydicom, NumPy and Pillow")
	}
	if python == "" {
		t.Fatal(dicomwebPythonEnv + " is empty; name an interpreter that has dicomweb-client and pydicom")
	}
	if _, err := exec.LookPath("curl"); err != nil {
		t.Fatal("curl is not on the PATH")
	}
	names := []string{"CT_small.dcm", "jpeg_3frame_nobot.dcm", "MR_small_jp2klossless.dcm"}
	var files [][]byte
	for _, n := range names {
		files = append(files, corpusFile(t, n))
	}
	f := newPlaceFixture(t)
	receiveArchive(t, f, files)
	s := serveWeb(t, f.env)
	work := t.TempDir()
	args := []string{"-I", "-c", picturesClientCheck, s.url + "/tenants/lab1/dicom-web", f.lab1Reader.key}
	for i, b := range append(files, corpusFile(t, "MR_small.dcm")) {
		name := filepath.Join(work, strings.Repeat("f", i+1)+".dcm")
		if err := os.WriteFile(name, b, 0o600); err != nil {
			t.Fatal(err)
		}
		args = append(args, name)
	}
	out, err := exec.Command(python, args...).CombinedOutput() // #nosec G204 -- the operator's interpreter and the test's own script.
	t.Logf("%s", out)
	if err != nil {
		t.Fatalf("the check with dicomweb-client and curl failed: %v", err)
	}
	if !strings.Contains(string(out), "; 0 differ") {
		t.Fatal("the check did not report that nothing differs")
	}
}
