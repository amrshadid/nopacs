// SPDX-License-Identifier: Apache-2.0

package transcode

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/compress"

	"github.com/amrshadid/nopacs/internal/receive/frames"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// TestJPEGXLLosslessKeepsA16BitImageAndSaysWhatItCosts guards ConvertFile
// into JPEG XL Lossless (PS3.5 A.4.12, 1.2.840.10008.1.2.4.110) for 16-bit
// images, signed and unsigned: decoded again it holds the very samples of
// the native file, and libjxl's djxl (ISO/IEC 18181) reads them too. It
// logs the bytes of the native frame and of the JPEG XL one, and the time
// each way, for whoever measures a change to the coder. The unsigned image
// needs pydicom's corpus; the outside check djxl and Python with pydicom and
// NumPy.
func TestJPEGXLLosslessKeepsA16BitImageAndSaysWhatItCosts(t *testing.T) {
	for _, name := range []string{"CT_small.dcm", "examples_overlay.dcm"} {
		t.Run(name, func(t *testing.T) {
			var native []byte
			if name == "CT_small.dcm" {
				native = corpus(t, name)
			} else {
				dir := os.Getenv("NOPACS_PYDICOM_CORPUS")
				if dir == "" {
					t.Skip("NOPACS_PYDICOM_CORPUS is not set; it names pydicom's public test files")
				}
				var err error
				if native, err = os.ReadFile(filepath.Join(dir, name)); err != nil { // #nosec G304 G703 -- a file of the public corpus the operator names.
					t.Fatal(err)
				}
			}
			_, want := samplesOf(t, native)

			start := time.Now()
			coded, _, err := ConvertFile(native, compress.JPEGXLLossless)
			encode := time.Since(start)
			if err != nil {
				t.Fatal(err)
			}
			start = time.Now()
			syntax, got := samplesOf(t, coded)
			decode := time.Since(start)
			if syntax != compress.JPEGXLLossless || !bytes.Equal(got, want) {
				t.Fatalf("converted to %s, %d samples' bytes, not the %d of the native file", syntax, len(got), len(want))
			}

			h, err := header.Read(bytes.NewReader(coded), int64(len(coded)))
			if err != nil {
				t.Fatal(err)
			}
			table, err := frames.Table(h, bytes.NewReader(coded))
			if err != nil || len(table) != 1 {
				t.Fatalf("the converted file's frames: %d, %v", len(table), err)
			}
			var stream []byte
			for _, r := range table[0] {
				stream = append(stream, coded[r.Offset:r.Offset+r.Length]...)
			}
			t.Logf("%s: pixel bytes native %d, JPEG XL Lossless %d (%.2f:1); whole file %d to %d; encode %v, decode %v",
				name, len(want), len(stream), float64(len(want))/float64(len(stream)), len(native), len(coded),
				encode.Round(100*time.Microsecond), decode.Round(100*time.Microsecond))
			testkit.CheckJPEGXL(t, stream, native)
		})
	}
}
