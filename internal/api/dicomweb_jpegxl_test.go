// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/compress"

	"github.com/amrshadid/nopacs/internal/receive/frames"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/testkit"
	"github.com/amrshadid/nopacs/internal/transcode"
)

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
	testkit.CheckJPEGXL(t, stored[0].body, native)
}

// isJPEGXL tells a JPEG XL stream by its start: a bare codestream begins
// with FF 0A (ISO/IEC 18181-1 9.1), a file in the container format with
// its signature box (ISO/IEC 18181-2 9.1).
func isJPEGXL(b []byte) bool {
	return bytes.HasPrefix(b, []byte{0xFF, 0x0A}) || bytes.HasPrefix(b, []byte{0, 0, 0, 0x0C, 'J', 'X', 'L', ' '})
}

// The JPEG XL syntaxes (PS3.5 A.4.12, 8.2.15).
const (
	jxlLossless = "1.2.840.10008.1.2.4.110"
	jxlAny      = "1.2.840.10008.1.2.4.112"
)

// jxlFrameOf returns the bytes of the only frame of the encapsulated Part
// 10 file, the fragments of its frame table joined.
func jxlFrameOf(t *testing.T, file []byte) []byte {
	t.Helper()
	h, err := header.Read(bytes.NewReader(file), int64(len(file)))
	if err != nil {
		t.Fatal(err)
	}
	table, err := frames.Table(h, bytes.NewReader(file))
	if err != nil || len(table) != 1 {
		t.Fatalf("the file's frames: %d, %v", len(table), err)
	}
	var out []byte
	for _, r := range table[0] {
		out = append(out, file[r.Offset:r.Offset+r.Length]...)
	}
	return out
}

// TestANativeImageIsGivenInJPEGXL guards what a DICOMweb reader asking a
// native instance for JPEG XL is answered, for each kind of pixels: a
// retrieve in JPEG XL Lossless (PS3.18 8.7.3.5) answers a Part 10 file in
// that syntax with the same UIDs and no lossy flag; its frames asked as
// image/jxl in JPEG XL Lossless and in JPEG XL (PS3.18 Table 8.7.3-2) come
// in the syntax named, coded without loss in both (PS3.3 C.7.6.1.1.5 marks a
// lossy coding, and none is made); libjxl's djxl decodes each codestream to
// the samples pydicom reads from the native file. A retrieve of the whole
// instance in JPEG XL, whose coder may lose, is 406. The kinds other than
// signed 16-bit need pydicom's corpus and are skipped without it.
func TestANativeImageIsGivenInJPEGXL(t *testing.T) {
	t.Parallel()
	for _, kind := range []struct {
		name, file string
		corpus     bool
	}{
		{name: "signed16", file: "MR_small.dcm"},
		{name: "unsigned16", file: "examples_overlay.dcm", corpus: true},
		{name: "unsigned8", file: "examples_palette.dcm", corpus: true},
		{name: "rgb8", file: "examples_rgb_color.dcm", corpus: true},
	} {
		t.Run(kind.name, func(t *testing.T) {
			t.Parallel()
			var native []byte
			if !kind.corpus {
				native = corpusFile(t, kind.file)
			} else {
				dir := os.Getenv(corpusEnv)
				if dir == "" {
					t.Skip(corpusEnv + " is not set; it names pydicom's public test files")
				}
				var err error
				if native, err = os.ReadFile(filepath.Join(dir, kind.file)); err != nil { // #nosec G304 G703 -- a file of the public corpus the operator names.
					t.Fatal(err)
				}
			}
			f := newPlaceFixture(t)
			receiveArchive(t, f, [][]byte{native})
			web := serveWeb(t, f.env)
			u := uidsOfFile(t, native)
			get := func(rest string, headers ...string) httpAnswer {
				return web.get(t, http.MethodGet, webPath(rest), f.lab1Reader, headers...)
			}
			i := instancePath(u)

			whole := partsOf(t, get(i, "Accept", `multipart/related; type="application/dicom"; transfer-syntax=`+jxlLossless), "application/dicom")
			if len(whole) != 1 {
				t.Fatalf("the instance in JPEG XL Lossless: %d parts", len(whole))
			}
			syntax, err := header.ReadTransferSyntax(bytes.NewReader(whole[0].body), int64(len(whole[0].body)))
			if err != nil || syntax != jxlLossless {
				t.Fatalf("the instance came in %q (%v), want %s", syntax, err, jxlLossless)
			}
			if got := uidsOfFile(t, whole[0].body); got != u {
				t.Errorf("the converted instance has other UIDs: %+v", got)
			}
			info, err := transcode.Inspect(whole[0].body)
			if err != nil || info.Lossy {
				t.Errorf("the converted instance is marked lossy: %+v, %v", info, err)
			}
			streams := map[string][]byte{"instance " + jxlLossless: jxlFrameOf(t, whole[0].body)}

			for _, ts := range []string{jxlLossless, jxlAny} {
				parts := partsOf(t, get(i+"/frames/1", "Accept", `multipart/related; type="image/jxl"; transfer-syntax=`+ts), "image/jxl")
				if len(parts) != 1 || !isJPEGXL(parts[0].body) {
					t.Fatalf("the frame in %s: %d parts, not a JPEG XL stream", ts, len(parts))
				}
				if !strings.HasSuffix(parts[0].contentType, "transfer-syntax="+ts) {
					t.Errorf("the frame's part is %q, want transfer-syntax=%s", parts[0].contentType, ts)
				}
				streams["frame "+ts] = parts[0].body
			}

			if a := get(i, "Accept", `multipart/related; type="application/dicom"; transfer-syntax=`+jxlAny); a.status != http.StatusNotAcceptable {
				t.Errorf("the instance asked in JPEG XL: status %d, want 406", a.status)
			}
			for name, stream := range streams {
				t.Run(strings.ReplaceAll(name, " ", "-"), func(t *testing.T) { testkit.CheckJPEGXL(t, stream, native) })
			}
		})
	}
}
