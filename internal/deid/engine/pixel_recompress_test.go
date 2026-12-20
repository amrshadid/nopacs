// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"bytes"
	"testing"

	"github.com/amrshadid/go-dicom/compress"
	"github.com/amrshadid/go-dicom/dataset"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// decodedSamples returns the native samples of ds's image, decoded from a
// copy, so ds is left as it is.
func decodedSamples(t testing.TB, ds *dataset.Dataset) []byte {
	t.Helper()
	scratch := imageScratch(ds)
	if err := scratch.DecompressInPlace(); err != nil {
		t.Fatalf("decoding %s: %v", ds.TransferSyntaxUID(), err)
	}
	b, ok := pixelBytes(scratch)
	if !ok {
		t.Fatal("decoded pixels are not in memory")
	}
	return append([]byte(nil), b...)
}

// assertFilled checks that after holds before's samples but for the region,
// which every frame of after holds as zeros (8-bit samples, one per pixel).
func assertFilled(t testing.TB, before, after []byte, rows, cols, frames int, reg dataset.PixelRegion) {
	t.Helper()
	if len(before) != len(after) || len(after) != rows*cols*frames {
		t.Fatalf("decoded sizes %d and %d, want %d", len(before), len(after), rows*cols*frames)
	}
	for f := range frames {
		for y := range rows {
			for x := range cols {
				i := f*rows*cols + y*cols + x
				in := x >= reg.X && x < reg.X+reg.Width && y >= reg.Y && y < reg.Y+reg.Height
				switch {
				case in && after[i] != 0:
					t.Fatalf("frame %d (%d,%d) inside the region is %d, want 0", f, x, y, after[i])
				case !in && after[i] != before[i]:
					t.Fatalf("frame %d (%d,%d) outside the region changed: %d, was %d", f, x, y, after[i], before[i])
				}
			}
		}
	}
}

// TestFillKeepsALosslessSyntax guards a fill of an image stored in a syntax
// with a lossless coder: the file keeps its transfer syntax (a filled RLE or
// JPEG-LS image is not written native and grown), the work says nothing was
// decoded to native, and the decoded samples hold the fill in the region and
// the stored samples everywhere else, in every frame (PS3.15 E.3.1 asks that
// the pixels be cleaned, not that they be uncompressed).
func TestFillKeepsALosslessSyntax(t *testing.T) {
	reg := dataset.PixelRegion{X: 1, Y: 2, Width: 9, Height: 4}
	rule := redactRule("bar", "", &v1.PixelRectangle{X: 1, Y: 2, Width: 9, Height: 4})
	const rows, cols, frames = 24, 32, 3
	for _, syntax := range []string{
		compress.RLELossless, compress.JPEGLSLossless, compress.JPEGLosslessNonHierarch, compress.JPEGLossless,
		compress.JPEG2000Lossless, compress.HTJ2KLossless, compress.JPEGXLLossless, compress.DeflatedImageFrameCompression,
	} {
		t.Run(syntax, func(t *testing.T) {
			enc, ok := dataset.PixelEncoderFor(syntax)
			if !ok {
				t.Fatalf("no coder for %s", syntax)
			}
			ds := image(t, "MR", "1.2.840.10008.5.1.4.1.1.4", "", rows, cols, frames)
			if err := enc.EncodeInPlace(ds, dataset.EncoderParams{}); err != nil {
				t.Fatalf("coding %s: %v", syntax, err)
			}
			if ds.TransferSyntaxUID() != syntax {
				t.Fatalf("test image is %s, want %s", ds.TransferSyntaxUID(), syntax)
			}
			before := decodedSamples(t, ds)
			rec := apply(t, pixelEngine(t, nil, rule), ds)
			if w := rec.Pixels; w == nil || w.Decoded || w.DecodedWhy != "" || len(w.Regions) != 1 {
				t.Fatalf("pixel work %+v", w)
			}
			if got := ds.TransferSyntaxUID(); got != syntax {
				t.Fatalf("transfer syntax is %s after the fill, want %s kept", got, syntax)
			}
			assertFilled(t, before, decodedSamples(t, ds), rows, cols, frames, reg)
		})
	}
}

// TestFillKeepsTheSyntaxOfCorpusFiles guards the same on public files that
// other encoders wrote: a filled RLE, JPEG-LS and JPEG 2000 image of the
// corpus keeps its syntax and decodes to the stored samples with the fill.
func TestFillKeepsTheSyntaxOfCorpusFiles(t *testing.T) {
	rule := redactRule("bar", "", &v1.PixelRectangle{X: 2, Y: 3, Width: 20, Height: 10})
	reg := dataset.PixelRegion{X: 2, Y: 3, Width: 20, Height: 10}
	for file, syntax := range map[string]string{
		"MR_small_RLE.dcm":              compress.RLELossless,
		"MR_small_jpeg_ls_lossless.dcm": compress.JPEGLSLossless,
		"MR_small_jp2klossless.dcm":     compress.JPEG2000Lossless,
	} {
		t.Run(file, func(t *testing.T) {
			ds, err := readPath(t, receiveTestdata+"/"+file)
			if err != nil {
				t.Fatal(err)
			}
			if ds.TransferSyntaxUID() != syntax {
				t.Fatalf("%s is %s, want %s", file, ds.TransferSyntaxUID(), syntax)
			}
			info, err := ds.GetPixelDataInfo()
			if err != nil || info.BitsAllocated != 16 {
				t.Fatalf("%s: %+v, %v", file, info, err)
			}
			// Black in 16 bits stored is 0, or the lowest value when the
			// samples are signed (-32768, 0x8000 little endian).
			black := []byte{0, 0}
			if info.PixelRepresentation == 1 {
				black = []byte{0, 0x80}
			}
			before := decodedSamples(t, ds)
			rec := apply(t, pixelEngine(t, nil, rule), ds)
			if rec.Pixels == nil || rec.Pixels.Decoded {
				t.Fatalf("pixel work %+v", rec.Pixels)
			}
			if got := ds.TransferSyntaxUID(); got != syntax {
				t.Fatalf("transfer syntax is %s after the fill, want %s", got, syntax)
			}
			after := decodedSamples(t, ds)
			if len(before) != len(after) {
				t.Fatalf("decoded sizes %d and %d", len(before), len(after))
			}
			for y := range info.Rows {
				for x := range info.Columns {
					i := 2 * (y*info.Columns + x)
					in := x >= reg.X && x < reg.X+reg.Width && y >= reg.Y && y < reg.Y+reg.Height
					same := bytes.Equal(before[i:i+2], after[i:i+2])
					if in && !bytes.Equal(after[i:i+2], black) || !in && !same {
						t.Fatalf("(%d,%d) inside=%v: %v, was %v, black is %v", x, y, in, after[i:i+2], before[i:i+2], black)
					}
				}
			}
		})
	}
}

// TestFillOfALossySyntaxIsWrittenNativeAndSaysSo guards the image a lossless
// coder cannot hold: JPEG Baseline loses detail, and coding the filled image
// in it again would lose more (PS3.3 C.7.6.1.1.5), so it is written native,
// the transfer syntax follows, and the record says why: Decoded, the reason,
// an entry for Transfer Syntax UID and Lossy Image Compression 01.
func TestFillOfALossySyntaxIsWrittenNativeAndSaysSo(t *testing.T) {
	const rows, cols, frames = 32, 32, 1
	ds := image(t, "MR", "1.2.840.10008.5.1.4.1.1.4", "", rows, cols, frames)
	if err := ds.CompressJPEGBaselineInPlace(90); err != nil {
		t.Fatal(err)
	}
	rec := apply(t, pixelEngine(t, nil, redactRule("bar", "", &v1.PixelRectangle{X: 0, Y: 0, Width: 32, Height: 8})), ds)
	w := rec.Pixels
	if w == nil || !w.Decoded || w.DecodedWhy != DecodedLossySyntax {
		t.Fatalf("pixel work %+v, want Decoded with the reason", w)
	}
	if got := ds.TransferSyntaxUID(); got != "1.2.840.10008.1.2.1" {
		t.Errorf("transfer syntax %s, want Explicit VR Little Endian", got)
	}
	if v, _ := text(ds, tagLossyCompression); v != "01" {
		t.Errorf("Lossy Image Compression %q, want 01", v)
	}
	var said bool
	for _, e := range rec.Entries {
		if e.Tag == tagTransferSyntax && e.Changed && e.Reason != "" {
			said = true
		}
	}
	if !said {
		t.Error("no entry says the transfer syntax changed and why")
	}
	px := pixels(t, ds)
	for i := range 8 * cols {
		if px[i] != 0 {
			t.Fatalf("sample %d of the filled rows is %d, want 0", i, px[i])
		}
	}
}
