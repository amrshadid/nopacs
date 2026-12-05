// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/compress"
	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"
)

// reblankLossy are the parameters a pixel re-run codes a lossy image again
// with.
var reblankLossy = dataset.EncoderParams{JPEGQuality: 95, JPEG2000Rate: compress.JPEG2000Rate{PSNR: 50}}

// patternImage returns a native MONOCHROME2 image of rows by cols whose
// samples of bitsStored bits (in bitsAllocated, 8 or 16) alternate, in 3 by
// 3 squares, between the brightest value and a fifth of it: the strongest
// edges a region's border can meet, where lossy coding rings most.
func patternImage(t *testing.T, bitsAllocated, bitsStored, rows, cols uint16) *dataset.Dataset {
	t.Helper()
	bright := uint16(1<<bitsStored - 1)
	var px []byte
	for y := range rows {
		for x := range cols {
			v := bright / 5
			if (x/3+y/3)%2 == 0 {
				v = bright
			}
			px = binary.LittleEndian.AppendUint16(px, v)
			if bitsAllocated == 8 {
				px = px[:len(px)-1] // the low byte alone: v is below 256
			}
		}
	}
	vr := "OB"
	if bitsAllocated == 16 {
		vr = "OW"
	}
	ds := build(t, el{0x00080016, "UI", "1.2.840.10008.5.1.4.1.1.4"}, el{0x00080018, "UI", "1.2.3.4.5.6"},
		el{0x00280002, "US", us(1)}, el{0x00280004, "CS", "MONOCHROME2"},
		el{0x00280010, "US", us(rows)}, el{0x00280011, "US", us(cols)},
		el{0x00280100, "US", us(bitsAllocated)}, el{0x00280101, "US", us(bitsStored)},
		el{0x00280102, "US", us(bitsStored - 1)}, el{0x00280103, "US", us(0)},
		el{0x7FE00010, vr, px})
	ds.SetTransferSyntaxUID("1.2.840.10008.1.2.1")
	return ds
}

// elementBytes returns an element's value, nil when it is absent.
func elementBytes(ds *dataset.Dataset, t uint32) []byte {
	e, ok := ds.Get(tag.Tag(t))
	if !ok {
		return nil
	}
	b, _ := e.Bytes()
	return bytes.Clone(b)
}

// TestBlankStoredBlanksALossyImageOnce guards a lossy image blanked once
// being left alone by a second and a third run (a crash tried again, or the
// job started twice): the regions decode only near the filling, never to it
// exactly, and taking that for text would write a further degraded revision
// each time, Lossy Image Compression Ratio growing a value a run. The first
// run must still blank the region, which holds the brightest samples.
func TestBlankStoredBlanksALossyImageOnce(t *testing.T) {
	region := dataset.PixelRegion{X: 3, Y: 5, Width: 21, Height: 9}
	cases := []struct {
		syntax          string
		allocated, bits uint16
	}{
		{compress.JPEGBaseline, 8, 8},
		{compress.JPEGExtended, 8, 8},
		{compress.JPEGExtended, 16, 12},
		{compress.JPEG2000Lossy, 8, 8},
		{compress.JPEG2000Lossy, 16, 12},
		{compress.JPEG2000Lossy, 16, 16},
		{compress.HTJ2K, 8, 8},
		{compress.HTJ2K, 16, 16},
	}
	for _, c := range cases {
		ds := patternImage(t, c.allocated, c.bits, 48, 64)
		enc, _ := dataset.PixelEncoderFor(c.syntax)
		if err := enc.EncodeInPlace(ds, reblankLossy); err != nil {
			t.Fatalf("%s at %d bits: %v", c.syntax, c.bits, err)
		}
		if got, err := BlankStored(ds, []dataset.PixelRegion{region}, reblankLossy); err != nil || got.Unchanged || got.Kept || got.Reversible {
			t.Fatalf("%s at %d bits: the first run = %+v, %v; want the region blanked with loss", c.syntax, c.bits, got, err)
		}
		if flag := strings.TrimRight(string(elementBytes(ds, 0x00282110)), " \x00"); flag != "01" {
			t.Errorf("%s at %d bits: Lossy Image Compression is %q after the blanking, want 01", c.syntax, c.bits, flag)
		}
		if methods := strings.Split(strings.TrimRight(string(elementBytes(ds, 0x00282114)), " \x00"), `\`); len(methods) != 2 {
			t.Errorf("%s at %d bits: Lossy Image Compression Method is %q after the blanking, want the first coding's and the blanking's", c.syntax, c.bits, methods)
		}
		was, ratio := pixels(t, ds), elementBytes(ds, 0x00282112)
		for run := 2; run <= 3; run++ {
			got, err := BlankStored(ds, []dataset.PixelRegion{region}, reblankLossy)
			if err != nil || !got.Unchanged {
				t.Errorf("%s at %d bits: run %d = %+v, %v; want unchanged", c.syntax, c.bits, run, got, err)
			}
		}
		if !bytes.Equal(pixels(t, ds), was) {
			t.Errorf("%s at %d bits: an image already blank was coded again", c.syntax, c.bits)
		}
		if now := elementBytes(ds, 0x00282112); !bytes.Equal(now, ratio) {
			t.Errorf("%s at %d bits: Lossy Image Compression Ratio went from %q to %q", c.syntax, c.bits, ratio, now)
		}
	}
}

// TestCodingNoiseBoundsWhatPassesForTheFilling guards the bound itself: a
// sample just past codingNoise from the filling is content, never noise, at
// 8 and at 16 bits.
func TestCodingNoiseBoundsWhatPassesForTheFilling(t *testing.T) {
	for _, c := range []struct{ allocated, bits, bound uint16 }{{8, 8, 16}, {16, 12, 128}, {16, 16, 2048}} {
		ds := patternImage(t, c.allocated, c.bits, 4, 4)
		bound := c.bound
		if got := codingNoise(int(c.bits)); got != int64(bound) {
			t.Errorf("%d bits: the bound is %d, want %d", c.bits, got, bound)
		}
		sample := func(v uint16) []byte {
			var b []byte
			for i := range 16 {
				if i != 5 {
					b = binary.LittleEndian.AppendUint16(b, 0)
				} else {
					b = binary.LittleEndian.AppendUint16(b, v)
				}
				if c.allocated == 8 {
					b = b[:len(b)-1] // v is below 256 at 8 bits
				}
			}
			return b
		}
		zero := sample(0)
		if !withinCodingNoise(ds, sample(bound), zero) {
			t.Errorf("%d bits: a sample %d from the filling was taken for content", c.bits, bound)
		}
		if withinCodingNoise(ds, sample(bound+1), zero) {
			t.Errorf("%d bits: a sample %d from the filling was taken for noise", c.bits, bound+1)
		}
	}
}

// TestBlankStoredKeepsAReversibleStreamLossless guards a lossless image in
// a syntax that allows loss (a reversible JPEG 2000 or HTJ2K codestream
// under 1.2.840.10008.1.2.4.91 or .203): it is coded again without loss and
// keeps its syntax, every sample outside the region exactly as it was,
// whether Lossy Image Compression is absent or says 01 of a history the
// reversible codestream still carries without further loss.
func TestBlankStoredKeepsAReversibleStreamLossless(t *testing.T) {
	region := dataset.PixelRegion{X: 0, Y: 0, Width: 4, Height: 4}
	for _, c := range []struct{ twin, stored, flag string }{
		{compress.JPEG2000Lossless, compress.JPEG2000Lossy, ""},
		{compress.JPEG2000Lossless, compress.JPEG2000Lossy, "01"},
		{compress.HTJ2KLossless, compress.HTJ2K, ""},
	} {
		ds := image(t, "MR", "1.2.840.10008.5.1.4.1.1.4", "", 48, 64, 1)
		orig := bytes.Clone(pixels(t, ds))
		enc, _ := dataset.PixelEncoderFor(c.twin)
		if err := enc.EncodeInPlace(ds, dataset.EncoderParams{}); err != nil {
			t.Fatal(err)
		}
		ds.SetTransferSyntaxUID(c.stored)
		if c.flag != "" {
			if err := ds.Add(dataelem.NewDataElement(tag.Tag(tagLossyCompression), dataelem.VR("CS"), []byte(c.flag))); err != nil {
				t.Fatal(err)
			}
		}
		got, err := BlankStored(ds, []dataset.PixelRegion{region}, reblankLossy)
		if err != nil || got.Unchanged || got.Kept {
			t.Fatalf("%s, Lossy Image Compression %q: %+v, %v; want blanked", c.stored, c.flag, got, err)
		}
		if !got.Reversible {
			t.Errorf("%s, Lossy Image Compression %q: not reported coded without loss", c.stored, c.flag)
		}
		if ds.TransferSyntaxUID() != c.stored {
			t.Errorf("%s: the image came back in %s", c.stored, ds.TransferSyntaxUID())
		}
		if !j2kReversible(ds) {
			t.Errorf("%s: the codestream written names the irreversible wavelet", c.stored)
		}
		if err := ds.DecompressInPlace(); err != nil {
			t.Fatal(err)
		}
		if want := blankedExpect(orig, 64, region); !bytes.Equal(pixels(t, ds), want) {
			t.Errorf("%s, Lossy Image Compression %q: a sample outside the region changed", c.stored, c.flag)
		}
	}
}

// TestJ2KReversibleReadsTheWavelet guards the sign storedLossless reads
// when Lossy Image Compression says 01: a codestream the lossy coder wrote
// names the 9-7 wavelet, the lossless coder's the 5-3.
func TestJ2KReversibleReadsTheWavelet(t *testing.T) {
	for _, c := range []struct {
		syntax string
		want   bool
	}{{compress.JPEG2000Lossless, true}, {compress.JPEG2000Lossy, false}, {compress.HTJ2KLossless, true}, {compress.HTJ2K, false}} {
		ds := image(t, "MR", "1.2.840.10008.5.1.4.1.1.4", "", 16, 16, 1)
		enc, _ := dataset.PixelEncoderFor(c.syntax)
		if err := enc.EncodeInPlace(ds, reblankLossy); err != nil {
			t.Fatal(err)
		}
		if got := j2kReversible(ds); got != c.want {
			t.Errorf("%s: reversible = %v, want %v", c.syntax, got, c.want)
		}
	}
}
