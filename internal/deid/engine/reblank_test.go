// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/amrshadid/go-dicom/compress"
	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
)

// blankedExpect returns the samples of a native 8-bit single-frame image
// with the region zeroed.
func blankedExpect(px []byte, cols int, r dataset.PixelRegion) []byte {
	out := bytes.Clone(px)
	for y := r.Y; y < r.Y+r.Height; y++ {
		for x := r.X; x < r.X+r.Width; x++ {
			out[y*cols+x] = 0
		}
	}
	return out
}

// TestBlankStoredKeepsTheStoredSyntaxLosslessly guards the blanking of an
// archived image: for every lossless syntax a coder writes, the image comes
// out in the syntax it went in, its region zero and every other sample
// exactly as before, never uncompressed (which would grow a series several
// times over).
func TestBlankStoredKeepsTheStoredSyntaxLosslessly(t *testing.T) {
	region := dataset.PixelRegion{X: 8, Y: 4, Width: 20, Height: 10}
	for _, enc := range dataset.PixelEncoders() {
		if enc.Lossy {
			continue
		}
		t.Run(enc.Name, func(t *testing.T) {
			ds := image(t, "MR", "1.2.840.10008.5.1.4.1.1.4", "", 48, 64, 1)
			want := blankedExpect(pixels(t, ds), 64, region)
			if err := enc.EncodeInPlace(ds, dataset.EncoderParams{}); err != nil {
				t.Fatal(err)
			}
			got, err := BlankStored(ds, []dataset.PixelRegion{region}, dataset.EncoderParams{})
			if err != nil || got.Kept {
				t.Fatalf("BlankStored = %+v, %v", got, err)
			}
			if ds.TransferSyntaxUID() != enc.UID {
				t.Fatalf("transfer syntax %s, want the stored %s", ds.TransferSyntaxUID(), enc.UID)
			}
			if err := ds.DecompressInPlace(); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(pixels(t, ds), want) {
				t.Error("samples differ from the original with the region zeroed")
			}
		})
	}
}

// TestBlankStoredFillsNativePixels guards native pixels: they are filled in
// place and stay native.
func TestBlankStoredFillsNativePixels(t *testing.T) {
	region := dataset.PixelRegion{X: 0, Y: 0, Width: 5, Height: 5}
	ds := image(t, "MR", "1.2.840.10008.5.1.4.1.1.4", "", 16, 16, 1)
	want := blankedExpect(pixels(t, ds), 16, region)
	if got, err := BlankStored(ds, []dataset.PixelRegion{region}, dataset.EncoderParams{}); err != nil || got.Kept {
		t.Fatalf("BlankStored = %+v, %v", got, err)
	}
	if !bytes.Equal(pixels(t, ds), want) || ds.TransferSyntaxUID() != "1.2.840.10008.1.2.1" {
		t.Error("native pixels not filled in place")
	}
}

// TestBlankStoredKeepsAnImageNoCoderWrites guards syntaxes the library
// cannot write: JPEG XL JPEG Recompression (.111) and MPEG-2 video (.100) are left
// untouched and reported as kept, and a real coding failure (a lossy syntax asked with no
// quality) is an error with the data set as it was.
func TestBlankStoredKeepsAnImageNoCoderWrites(t *testing.T) {
	for _, syntax := range []string{"1.2.840.10008.1.2.4.111", "1.2.840.10008.1.2.4.100"} {
		if _, ok := dataset.PixelEncoderFor(syntax); ok {
			t.Fatalf("%s has a coder now: the test needs another syntax", syntax)
		}
		ds := j2kFile(t, 16, 16, syntax, []byte{0xFF, 0x4F, 0xFF, 0xD9})
		before := pixels(t, ds)
		got, err := BlankStored(ds, []dataset.PixelRegion{{Width: 4, Height: 4}}, dataset.EncoderParams{})
		if err != nil || !got.Kept || got.Syntax != syntax {
			t.Errorf("%s: BlankStored = %+v, %v; want kept", syntax, got, err)
		}
		if ds.TransferSyntaxUID() != syntax || !bytes.Equal(pixels(t, ds), before) {
			t.Errorf("%s: the data set changed", syntax)
		}
	}
	ds := image(t, "MR", "1.2.840.10008.5.1.4.1.1.4", "", 16, 16, 1)
	if err := ds.CompressJPEGBaselineInPlace(90); err != nil {
		t.Fatal(err)
	}
	_, err := BlankStored(ds, []dataset.PixelRegion{{Width: 4, Height: 4}}, dataset.EncoderParams{})
	if err == nil || errors.Is(err, dataset.ErrNoEncoder) {
		t.Errorf("a lossy syntax with no quality: err = %v, want a failure that is not ErrNoEncoder", err)
	}
	if ds.TransferSyntaxUID() != compress.JPEGBaseline {
		t.Error("the data set changed on a failure")
	}
}

// TestBlankStoredReportsAnImageAlreadyBlank guards the re-run's "nothing to
// write": an image whose regions already hold zeros (blanked there before)
// comes back Unchanged, in a lossless syntax as natively, with its data set
// not touched, so no new revision is written for it.
func TestBlankStoredReportsAnImageAlreadyBlank(t *testing.T) {
	region := dataset.PixelRegion{X: 2, Y: 3, Width: 6, Height: 5}
	for _, syntax := range []string{"", compress.JPEGLSLossless} {
		ds := image(t, "MR", "1.2.840.10008.5.1.4.1.1.4", "", 16, 16, 1)
		if syntax != "" {
			enc, _ := dataset.PixelEncoderFor(syntax)
			if err := enc.EncodeInPlace(ds, dataset.EncoderParams{}); err != nil {
				t.Fatal(err)
			}
		}
		if got, err := BlankStored(ds, []dataset.PixelRegion{region}, dataset.EncoderParams{}); err != nil || got.Unchanged || got.Kept {
			t.Fatalf("%q: the first blanking = %+v, %v; want a change", syntax, got, err)
		}
		was := pixels(t, ds)
		got, err := BlankStored(ds, []dataset.PixelRegion{region}, dataset.EncoderParams{})
		if err != nil || !got.Unchanged {
			t.Fatalf("%q: the second blanking = %+v, %v; want unchanged", syntax, got, err)
		}
		if !bytes.Equal(pixels(t, ds), was) {
			t.Errorf("%q: an unchanged image's pixel data was rewritten", syntax)
		}
	}
}

// TestSwapImagePutsBackWhatItTookOnAFailedPut guards a data set never left
// half changed: when a put of the new image elements fails partway, the
// elements taken out are all back, with their values, and the transfer
// syntax is the one it had.
func TestSwapImagePutsBackWhatItTookOnAFailedPut(t *testing.T) {
	ds := image(t, "MR", "1.2.840.10008.5.1.4.1.1.4", "", 16, 16, 1)
	beforeTags := ds.Tags()
	beforePixels := pixels(t, ds)
	scratch := imageScratch(ds)
	var next []*dataelem.DataElement
	for i, tg := range scratch.Tags() {
		e, _ := scratch.Get(tg)
		next = append(next, dataelem.NewDataElement(tg, e.GetVR(), e.GetValue()))
		if i == 1 {
			next = append(next, nil) // Add refuses a nil element.
		}
	}
	if err := swapImage(ds, next, compress.JPEGLSLossless); err == nil {
		t.Fatal("a put that fails partway was not reported")
	}
	if ds.TransferSyntaxUID() != "1.2.840.10008.1.2.1" {
		t.Errorf("the transfer syntax is %s after a failed swap", ds.TransferSyntaxUID())
	}
	if got := ds.Tags(); len(got) != len(beforeTags) {
		t.Fatalf("the data set holds %d elements after a failed swap, want %d", len(got), len(beforeTags))
	}
	for _, tg := range beforeTags {
		if !ds.Contains(tg) {
			t.Errorf("%s is missing after a failed swap", tg)
		}
	}
	if !bytes.Equal(pixels(t, ds), beforePixels) {
		t.Error("the pixel data differs after a failed swap")
	}
}

// pydicomBlankCheck reads the original, the expected and the blanked file
// with pydicom and prints OK when the blanked file's pixels are the
// expected file's (the region filled with black as the library fills a
// native image) and equal the original's everywhere outside the region.
const pydicomBlankCheck = `
import sys, numpy, pydicom
orig, expected, blanked, x, y, w, h = sys.argv[1], sys.argv[2], sys.argv[3], *map(int, sys.argv[4:8])
a = pydicom.dcmread(orig).pixel_array
e = pydicom.dcmread(expected).pixel_array
d = pydicom.dcmread(blanked)
b = d.pixel_array
if a.shape != b.shape or e.shape != b.shape or (e != b).any():
    print("MISMATCH with the expected", a.shape, b.shape)
    sys.exit(1)
keep = numpy.ones(a.shape, dtype=bool)
if int(d.SamplesPerPixel) > 1:
    keep[..., y:y+h, x:x+w, :] = False
else:
    keep[..., y:y+h, x:x+w] = False
if (a[keep] != b[keep]).any():
    print("PIXELS OUTSIDE THE REGION CHANGED")
    sys.exit(1)
if (a[~keep] == b[~keep]).all():
    print("THE REGION IS NOT BLANKED")
    sys.exit(1)
print("OK", d.file_meta.TransferSyntaxUID)
`

// TestBlankStoredHTJ2KReadBackByPydicom is the outside check of the blanking
// of an HTJ2K image: corpus images (pydicom's, with corpusEnv and pythonEnv
// set) coded as HTJ2K Lossless and HTJ2K Lossless RPCL are blanked in their
// stored syntax, and pydicom with OpenJPEG decodes the result to the very
// samples of the original with the region zero.
func TestBlankStoredHTJ2KReadBackByPydicom(t *testing.T) {
	dir, py := os.Getenv(corpusEnv), os.Getenv(pythonEnv)
	if dir == "" || py == "" {
		t.Skipf("%s and %s name the corpus and the interpreter", corpusEnv, pythonEnv)
	}
	work := t.TempDir()
	region := dataset.PixelRegion{X: 10, Y: 6, Width: 30, Height: 12}
	for _, name := range []string{"CT_small.dcm", "MR_small.dcm", "SC_rgb_dcmtk_+eb+cr.dcm"} {
		for _, syntax := range []string{compress.HTJ2KLossless, compress.HTJ2KLosslessRPCL} {
			ds, err := readPath(t, filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			if err := ds.DecompressInPlace(); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(work, "orig.dcm"), writeFile(t, ds), 0o600); err != nil { //nolint:gosec // G703: the test's own temporary directory.
				t.Fatal(err)
			}
			if _, err := BlankStored(ds, []dataset.PixelRegion{region}, dataset.EncoderParams{}); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(work, "expected.dcm"), writeFile(t, ds), 0o600); err != nil { //nolint:gosec // G703: the test's own temporary directory.
				t.Fatal(err)
			}
			if ds, err = readPath(t, filepath.Join(work, "orig.dcm")); err != nil {
				t.Fatal(err)
			}
			enc, _ := dataset.PixelEncoderFor(syntax)
			if err := enc.EncodeInPlace(ds, dataset.EncoderParams{}); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if res, err := BlankStored(ds, []dataset.PixelRegion{region}, dataset.EncoderParams{}); err != nil || res.Kept {
				t.Fatalf("%s %s: BlankStored = %+v, %v", name, syntax, res, err)
			}
			if err := os.WriteFile(filepath.Join(work, "blanked.dcm"), writeFile(t, ds), 0o600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(t.Context(), py, "-I", "-c", pydicomBlankCheck, //nolint:gosec // G204: the interpreter is the test runner's own and the script is this file's.
				filepath.Join(work, "orig.dcm"), filepath.Join(work, "expected.dcm"), filepath.Join(work, "blanked.dcm"), "10", "6", "30", "12")
			out, err := cmd.CombinedOutput()
			if err != nil || !bytes.HasPrefix(out, []byte("OK "+syntax)) {
				t.Errorf("%s as %s: pydicom: %v: %s", name, syntax, err, out)
			}
		}
	}
}
