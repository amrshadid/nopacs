// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/compress"

	"github.com/amrshadid/nopacs/internal/receive/frames"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/transcode"
)

// jxlCheck is the outside check of a JPEG XL frame: the codestream
// decoded by libjxl's djxl to a PGM, its samples against pydicom's pixels
// of the native file it was made from, as their bit patterns in Bits
// Stored.
const jxlCheck = `
import json, subprocess, sys
import numpy as np
import pydicom

djxl, codestream, pgm, dcm = sys.argv[1:5]
subprocess.run([djxl, codestream, pgm], check=True, capture_output=True)
data = open(pgm, "rb").read()
# A PGM (Netpbm) header: magic, width, height, the largest value; the
# samples are the file's last bytes, big endian when past 255.
magic, width, height, maxval = data.split(maxsplit=4)[:4]
width, height, maxval = int(width), int(height), int(maxval)
size = 2 if maxval > 255 else 1
got = np.frombuffer(data[len(data) - width * height * size:], dtype=">u2" if size == 2 else np.uint8)
got = got.reshape(height, width).astype(np.int64)
ds = pydicom.dcmread(dcm)
# The codestream holds the stored bits as unsigned samples: a signed value
# is its bit pattern in Bits Stored.
want = ds.pixel_array.astype(np.int64) & ((1 << ds.BitsStored) - 1)
print(json.dumps({"magic": magic.decode(), "shape": list(got.shape), "want": list(want.shape), "maxval": maxval,
                  "differ": int(np.count_nonzero(got != want))}))
`

// TestAJPEGXLLosslessImageIsServedDecodedAndDrawn guards an instance
// stored in JPEG XL Lossless (PS3.5 A.4.12, 1.2.840.10008.1.2.4.110),
// made by the archive's own coder from a public native file (a signed MR
// image of 16 bits): its frame
// asked for decoded is the native file's samples byte for byte; its frame
// as stored is a JPEG XL codestream that libjxl's djxl decodes to the
// samples, as their bit patterns, that pydicom reads from the native file;
// and it is drawn as a
// rendered picture and a thumbnail. The outside check needs djxl on the
// PATH and Python with pydicom and NumPy, and is skipped without them.
func TestAJPEGXLLosslessImageIsServedDecodedAndDrawn(t *testing.T) {
	t.Parallel()
	native := corpusFile(t, "MR_small.dcm")
	jxl, source, err := transcode.ConvertFile(native, compress.JPEGXLLossless)
	if err != nil {
		t.Fatalf("coding the file in JPEG XL Lossless (from %s): %v", source, err)
	}
	f := newPlaceFixture(t)
	receiveArchive(t, f, [][]byte{jxl})
	web := serveWeb(t, f.env)
	get := func(rest string, headers ...string) httpAnswer {
		return web.get(t, http.MethodGet, webPath(rest), f.lab1Reader, headers...)
	}
	h, err := header.Read(bytes.NewReader(native), int64(len(native)))
	if err != nil {
		t.Fatal(err)
	}
	table, err := frames.Table(h, bytes.NewReader(native))
	if err != nil || len(table) != 1 {
		t.Fatalf("the native file's frames: %d, %v", len(table), err)
	}
	var samples []byte
	for _, r := range table[0] {
		samples = append(samples, native[r.Offset:r.Offset+r.Length]...)
	}

	i := instancePath(uidsOfFile(t, jxl))
	decoded := partsOf(t, get(i+"/frames/1", "Accept", `multipart/related; type="application/octet-stream"; transfer-syntax=1.2.840.10008.1.2.1`), "application/octet-stream")
	if len(decoded) != 1 || !bytes.Equal(decoded[0].body, samples) {
		t.Fatalf("the JPEG XL frame decoded: %d parts, not the native file's %d bytes of samples", len(decoded), len(samples))
	}
	stored := partsOf(t, get(i+"/frames/1", "Accept", `multipart/related; type="image/jxl"`), "image/jxl")
	if len(stored) != 1 || !isJPEGXL(stored[0].body) {
		t.Fatalf("the frame as stored: %d parts, not a JPEG XL stream", len(stored))
	}
	decodedImage(t, get(i+"/frames/1/rendered", "Accept", "image/png"), "image/png")
	decodedImage(t, get(i+"/thumbnail"), "image/jpeg")

	djxl, err := exec.LookPath("djxl")
	if err != nil {
		t.Skip("the outside check needs libjxl's djxl on the PATH")
	}
	py := pythonWithPillow(t)
	work := t.TempDir()
	codestream, dcm := filepath.Join(work, "frame.jxl"), filepath.Join(work, "native.dcm")
	if err := os.WriteFile(codestream, stored[0].body, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dcm, native, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(py, "-I", "-c", jxlCheck, djxl, codestream, filepath.Join(work, "frame.pgm"), dcm).CombinedOutput() // #nosec G204 -- the test's own script and files.
	if err != nil {
		t.Fatalf("the outside check: %v %s", err, out)
	}
	var got struct {
		Shape, Want []int
		Differ      int
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("the outside check's output %q: %v", out, err)
	}
	t.Logf("djxl against pydicom: %s", strings.TrimSpace(string(out)))
	if len(got.Shape) != 2 || len(got.Want) != 2 || got.Shape[0] != got.Want[0] || got.Shape[1] != got.Want[1] || got.Differ != 0 {
		t.Errorf("djxl's decoding of the stored frame differs from pydicom's pixels of the native file: %s", out)
	}
}

// isJPEGXL tells a JPEG XL stream by its start: a bare codestream begins
// with FF 0A (ISO/IEC 18181-1 9.1), a file in the container format with
// its signature box (ISO/IEC 18181-2 9.1).
func isJPEGXL(b []byte) bool {
	return bytes.HasPrefix(b, []byte{0xFF, 0x0A}) || bytes.HasPrefix(b, []byte{0, 0, 0, 0x0C, 'J', 'X', 'L', ' '})
}
