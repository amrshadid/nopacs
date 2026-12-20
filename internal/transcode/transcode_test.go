// SPDX-License-Identifier: Apache-2.0

package transcode

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/compress"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/filebase"
	"github.com/amrshadid/go-dicom/filereader"
	"github.com/amrshadid/go-dicom/network"
	"github.com/amrshadid/go-dicom/tag"
)

// corpus reads a file of the repository's corpus of reception tests.
func corpus(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "receive", "testdata", name))
	if err != nil {
		t.Skipf("corpus file %s: %v", name, err)
	}
	return b
}

// samplesOf returns the transfer syntax of a Part 10 file and its pixel
// samples decoded, by go-dicom's decoder of that syntax.
func samplesOf(t *testing.T, file []byte) (string, []byte) {
	t.Helper()
	parsed, err := filereader.ReadDICOMFileWithOptions(filebase.NewFileReader(bytes.NewReader(file)), filereader.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ds := parsed.GetDataset()
	syntax := ds.TransferSyntaxUID()
	if compress.IsEncapsulated(syntax) {
		if err := ds.DecompressInPlace(); err != nil {
			t.Fatal(err)
		}
	}
	e, ok := ds.Get(tag.New(0x7FE0, 0x0010))
	if !ok {
		t.Fatal("no pixel data")
	}
	b, ok := e.Bytes()
	if !ok {
		t.Fatal("pixel data not in memory")
	}
	return syntax, b
}

// TestConvertKeepsEverySample guards Convert and ConvertFile: an instance
// stored in RLE, JPEG-LS lossless or JPEG 2000 lossless, converted into
// Explicit VR Little Endian, holds the very samples the stored syntax
// decodes to, in a Part 10 file that names the target; converted on into
// RLE and decoded again it still does.
func TestConvertKeepsEverySample(t *testing.T) {
	for _, name := range []string{"MR_small_RLE.dcm", "SC_rgb_rle_2frame.dcm", "MR_small_jpeg_ls_lossless.dcm", "MR_small_jp2klossless.dcm"} {
		t.Run(name, func(t *testing.T) {
			stored := corpus(t, name)
			_, want := samplesOf(t, stored)
			native, from, err := ConvertFile(stored, network.ExplicitVRLittleEndianUID)
			if err != nil {
				t.Fatalf("converting to Explicit VR Little Endian: %v (from %s)", err, from)
			}
			syntax, got := samplesOf(t, native)
			if syntax != network.ExplicitVRLittleEndianUID || !bytes.Equal(got, want) {
				t.Fatalf("the native file is in %s and its samples are %d bytes, equal %v to the %d decoded from %s",
					syntax, len(got), bytes.Equal(got, want), len(want), from)
			}
			rle, _, err := ConvertFile(native, compress.RLELossless)
			if err != nil {
				t.Fatalf("converting to RLE: %v", err)
			}
			syntax, again := samplesOf(t, rle)
			if syntax != compress.RLELossless || !bytes.Equal(again, want) {
				t.Fatalf("the RLE file is in %s and its samples differ from the stored ones (equal %v)", syntax, bytes.Equal(again, want))
			}
		})
	}
}

// TestLossyIsNeverATarget guards CanCode: an instance is never re-encoded
// into a syntax that loses detail, nor is one that has lost detail already
// re-encoded into a compressed syntax, whatever the peer accepts; only the
// uncompressed syntaxes decode it.
func TestLossyIsNeverATarget(t *testing.T) {
	if CanCode(compress.RLELossless, Info{}, compress.JPEGBaseline) {
		t.Error("an instance may be re-encoded into JPEG Baseline, which loses detail")
	}
	if CanCode(compress.JPEGBaseline, Info{}, compress.RLELossless) {
		t.Error("a JPEG Baseline instance may be re-encoded into RLE, hiding its loss")
	}
	if CanCode(compress.RLELossless, Info{Lossy: true}, compress.JPEGLSLossless) {
		t.Error("an instance marked lossy may be re-encoded into JPEG-LS lossless")
	}
	if !CanCode(compress.JPEGBaseline, Info{Lossy: true}, network.ExplicitVRLittleEndianUID) {
		t.Error("a lossy instance cannot be decoded to Explicit VR Little Endian")
	}
	if !CanCode(compress.RLELossless, Info{}, compress.JPEGLSLossless) {
		t.Error("an RLE instance cannot be re-encoded into JPEG-LS lossless")
	}
}

// withoutShort returns the Part 10 file with its one element of tag t, in
// Explicit VR Little Endian with a 16-bit length (PS3.5 7.1.2), cut out; a
// file holding it other than once fails the test.
func withoutShort(t *testing.T, file []byte, group, element uint16) []byte {
	t.Helper()
	key := binary.LittleEndian.AppendUint16(nil, group)
	key = binary.LittleEndian.AppendUint16(key, element)
	if n := bytes.Count(file, key); n != 1 {
		t.Fatalf("the file holds (%04X,%04X) %d times", group, element, n)
	}
	at := bytes.Index(file, key)
	end := at + 8 + int(binary.LittleEndian.Uint16(file[at+6:]))
	return append(append([]byte{}, file[:at]...), file[end:]...)
}

// TestDecodedLossyKeepsItsMark guards a JPEG Baseline instance stored
// without Lossy Image Compression: decoded to Explicit VR Little Endian, the
// copy says its pixels were compressed lossily, "01" with the method of
// JPEG (PS3.3 C.7.6.1.1.5), and an instance from a lossless syntax is not
// marked.
func TestDecodedLossyKeepsItsMark(t *testing.T) {
	stored := withoutShort(t, corpus(t, "jpeg_3frame_nobot.dcm"), 0x0028, 0x2110)
	if info, err := Inspect(stored); err != nil || info.Lossy {
		t.Fatalf("the stored copy without its flag reads %+v, %v", info, err)
	}
	native, _, err := ConvertFile(stored, network.ExplicitVRLittleEndianUID)
	if err != nil {
		t.Fatal(err)
	}
	ds := valuesOf(t, native)
	lossy, _ := ds.GetTextValue(tag.New(0x0028, 0x2110))
	method, _ := ds.GetTextValue(tag.New(0x0028, 0x2114))
	if strings.TrimSpace(lossy) != "01" || strings.TrimSpace(method) != "ISO_10918_1" {
		t.Errorf("the decoded copy says Lossy Image Compression %q, method %q; want 01, ISO_10918_1", lossy, method)
	}
	plain, _, err := ConvertFile(corpus(t, "MR_small_RLE.dcm"), network.ExplicitVRLittleEndianUID)
	if err != nil {
		t.Fatal(err)
	}
	if v, err := valuesOf(t, plain).GetTextValue(tag.New(0x0028, 0x2110)); err == nil && strings.TrimSpace(v) == "01" {
		t.Error("an instance decoded from RLE is marked lossy")
	}
}

// valuesOf reads the data set of a Part 10 file, its pixel data left out.
func valuesOf(t *testing.T, file []byte) *dataset.Dataset {
	t.Helper()
	parsed, err := filereader.ReadDICOMFileWithOptions(filebase.NewFileReader(bytes.NewReader(file)), filereader.ReadOptions{SkipBulkData: true})
	if err != nil {
		t.Fatal(err)
	}
	return parsed.GetDataset()
}

// TestConvertRefusesWhatNoCoderWrites guards the error of a target no
// lossless coder writes: it matches ErrNotConvertible, so a caller tells it
// from a coder's failure.
func TestConvertRefusesWhatNoCoderWrites(t *testing.T) {
	_, _, err := ConvertFile(corpus(t, "MR_small_RLE.dcm"), compress.JPEGBaseline)
	if !errors.Is(err, ErrNotConvertible) {
		t.Fatalf("converting to a lossy syntax gave %v", err)
	}
}

// TestInspectReadsTheDecodedSize guards Info.Decoded: Rows x Columns x
// Samples per Pixel x bytes allocated x frames, from the header alone.
func TestInspectReadsTheDecodedSize(t *testing.T) {
	info, err := Inspect(corpus(t, "SC_rgb_rle_2frame.dcm"))
	if err != nil {
		t.Fatal(err)
	}
	_, samples := samplesOf(t, corpus(t, "SC_rgb_rle_2frame.dcm"))
	if info.Decoded != int64(len(samples)) {
		t.Errorf("the header says %d bytes decoded, the decoder gives %d", info.Decoded, len(samples))
	}
}

// TestWholeStopsAtTheBound guards Whole: it refuses a stream longer than
// its limit without reading past the limit, and returns a stream within it
// whole.
func TestWholeStopsAtTheBound(t *testing.T) {
	got, err := Whole([]byte("ab"), bytes.NewReader([]byte("cd")), 4, 8)
	if err != nil || string(got) != "abcd" {
		t.Fatalf("a stream within the bound gave %q, %v", got, err)
	}
	if _, err := Whole([]byte("ab"), bytes.NewReader(bytes.Repeat([]byte("x"), 100)), -1, 8); !errors.Is(err, ErrTooLarge) {
		t.Errorf("a stream past the bound gave %v", err)
	}
}
