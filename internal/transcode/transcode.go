// SPDX-License-Identifier: Apache-2.0

// Package transcode re-encodes an instance, losslessly, into the transfer
// syntax a peer or a reader takes, for every path that sends or serves an
// archived instance: a sender's C-STORE and STOW-RS, a C-MOVE or C-GET, and
// a DICOMweb read. The instance stays the same (UID and samples) and only
// its bytes change, so the caller counts it transcoded and names the syntax
// it went in. No instance is ever made lossy: a lossy copy is a new
// instance with a new SOP Instance UID (PS3.3 C.7.6.1.1.5), which an
// archive that keeps what it received does not invent, so a syntax that
// would lose detail is refused here whatever the peer accepts.
//
// The conversion holds the instance whole in memory, which a streamed read
// never does; a caller takes a place from checkedread.Slots (TakeDecode)
// before it reads, and checks DecodedSize against the bound
// (transcode.max-bytes) before it converts.
package transcode

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"

	"github.com/amrshadid/go-dicom/compress"
	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/filebase"
	"github.com/amrshadid/go-dicom/filewriter"
	"github.com/amrshadid/go-dicom/network"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/receive/header"
)

// ErrNotConvertible is matched, through errors.Is, by the error of a
// conversion that no lossless coder or decoder can make: the target syntax
// has no coder or would lose detail, or the stored pixel data is in a
// syntax that is not decoded.
var ErrNotConvertible = errors.New("transcode: the instance cannot be converted losslessly into that transfer syntax")

// ErrTooLarge is matched, through errors.Is, by the error of an instance
// whose stored bytes or whose pixels decoded are past the bound.
var ErrTooLarge = errors.New("transcode: the instance is larger than transcode.max-bytes")

// Lossless reports whether an instance can be written in syntax without
// loss: an uncompressed syntax this archive writes, or a compressed one
// whose coder is lossless. Explicit VR Big Endian, retired, is not written.
func Lossless(syntax string) bool {
	switch syntax {
	case network.ExplicitVRLittleEndianUID, network.ImplicitVRLittleEndianUID, network.DeflatedExplicitVRLittleEndianUID:
		return true
	}
	e, ok := dataset.PixelEncoderFor(syntax)
	return ok && !e.Lossy
}

// Info is what the header of a Part 10 file says of its pixels.
type Info struct {
	// Decoded is the bytes the pixels take decoded: Rows x Columns x
	// Samples per Pixel x the bytes of Bits Allocated x Number of Frames
	// (PS3.3 C.7.6.3, C.7.6.6). Zero is a file without pixel data. The
	// largest int64 is returned when the product passes it, so a header
	// that claims too much is taken at its word, never wrapped.
	Decoded int64
	// Lossy says the pixels have been through a lossy coding: Lossy Image
	// Compression (0028,2110) is "01" (PS3.3 C.7.6.1.1.5).
	Lossy bool
}

// Inspect reads the header of the Part 10 file and returns what it says of
// its pixels. A header that cannot be read is an error.
func Inspect(file []byte) (Info, error) {
	h, err := header.Read(bytes.NewReader(file), int64(len(file)))
	if err != nil {
		return Info{}, fmt.Errorf("transcode: the header cannot be read: %w", err)
	}
	ds, err := h.Values()
	if err != nil {
		return Info{}, fmt.Errorf("transcode: the header's values cannot be read: %w", err)
	}
	var info Info
	if v, err := ds.GetTextValue(tagLossyImageCompression); err == nil {
		info.Lossy = strings.TrimSpace(v) == "01"
	}
	px, err := ds.GetPixelDataInfo()
	if err != nil || px.Rows < 1 || px.Columns < 1 || px.SamplesPerPixel < 1 || px.BitsAllocated < 1 {
		return info, nil
	}
	n := int64(1)
	for _, f := range []int64{int64(px.Rows), int64(px.Columns), int64(px.SamplesPerPixel), int64((px.BitsAllocated + 7) / 8), int64(max(px.NumberOfFrames, 1))} {
		if n > math.MaxInt64/f {
			info.Decoded = math.MaxInt64
			return info, nil
		}
		n *= f
	}
	info.Decoded = n
	return info, nil
}

// tagLossyImageCompression is Lossy Image Compression (0028,2110).
var tagLossyImageCompression = tag.New(0x0028, 0x2110)

// LossySyntax reports whether pixels held in syntax may have lost detail:
// a syntax whose coder is lossy, JPEG-LS Near-Lossless included, and the
// JPEG XL syntaxes that may hold a lossy coding or recompress a lossy
// JPEG.
func LossySyntax(syntax string) bool {
	switch syntax {
	case "1.2.840.10008.1.2.4.111", "1.2.840.10008.1.2.4.112":
		return true
	}
	e, ok := dataset.PixelEncoderFor(syntax)
	return ok && e.Lossy
}

// CanCode reports whether an instance held in the stored syntax, with the
// pixels info describes, can be written in target without making a second
// loss look like none: any lossless syntax from lossless pixels, and from
// lossy ones only the uncompressed syntaxes, which decode them (a name such
// as "JPEG 2000 Lossless" would say the image lost nothing).
func CanCode(stored string, info Info, target string) bool {
	if !Lossless(target) {
		return false
	}
	return !compress.IsEncapsulated(target) || (!info.Lossy && !LossySyntax(stored))
}

// Convert returns the data set set, bare (the bytes after the file meta
// information) and held in source, written in target, losslessly. Pixels
// decoded from a lossy syntax keep their loss said in the copy (markLossy).
// The error matches ErrNotConvertible when target has no lossless coder or
// the stored pixel data is in a syntax that is not decoded; any other error
// is the coder's or the decoder's own failure, whose text never carries a
// value of the instance.
func Convert(set []byte, source, target string) ([]byte, error) {
	if !Lossless(target) {
		return nil, ErrNotConvertible
	}
	failed := errors.New("transcode: the instance could not be converted")
	ds, err := network.DecodeDataset(set, source)
	if err != nil {
		return nil, failed
	}
	ds, err = ds.Transcode(target, dataset.TranscodeOptions{})
	switch {
	case errors.Is(err, dataset.ErrNoEncoder), errors.Is(err, dataset.ErrUndecodedSyntax), errors.Is(err, dataset.ErrLossyNotAllowed):
		return nil, ErrNotConvertible
	case err != nil:
		return nil, failed
	}
	if LossySyntax(source) {
		if err := markLossy(ds, source); err != nil {
			return nil, failed
		}
	}
	out, err := network.EncodeDataset(ds, target)
	if err != nil {
		return nil, failed
	}
	return out, nil
}

// tagLossyMethod is Lossy Image Compression Method (0028,2114).
var tagLossyMethod = tag.New(0x0028, 0x2114)

// markLossy says, in a data set decoded from the lossy syntax it was stored
// in, that its pixels have been through a lossy coding: Lossy Image
// Compression (0028,2110) "01", and, when it names none, Lossy Image
// Compression Method (0028,2114) for that syntax (PS3.3 C.7.6.1.1.5). A
// sender that stored a JPEG without the flag would otherwise have its
// decoded copy read as never compressed lossily.
func markLossy(ds *dataset.Dataset, stored string) error {
	if err := ds.Add(dataelem.NewDataElement(tagLossyImageCompression, dataelem.CS, "01")); err != nil {
		return err
	}
	method := lossyMethod(stored)
	if _, ok := ds.Get(tagLossyMethod); ok || method == "" {
		return nil
	}
	return ds.Add(dataelem.NewDataElement(tagLossyMethod, dataelem.CS, method))
}

// lossyMethod is the defined term of Lossy Image Compression Method for a
// lossy syntax (PS3.3 C.7.6.1.1.5.1), or "" for one it names none of here.
func lossyMethod(syntax string) string {
	switch syntax {
	case "1.2.840.10008.1.2.4.50", "1.2.840.10008.1.2.4.51":
		return "ISO_10918_1"
	case "1.2.840.10008.1.2.4.81":
		return "ISO_14495_1"
	case "1.2.840.10008.1.2.4.91":
		return "ISO_15444_1"
	case "1.2.840.10008.1.2.4.203":
		return "ISO_15444_15"
	}
	return ""
}

// Whole returns head followed by every byte of r, in one buffer: head is the
// start of a Part 10 file already read (its preamble and meta group), r
// the rest. It returns ErrTooLarge when the whole is longer than limit,
// which it finds without reading past limit+1 bytes. size, when it is not
// negative, is the whole's expected length, which sizes the buffer once.
func Whole(head []byte, r io.Reader, size, limit int64) ([]byte, error) {
	if size >= 0 && size > limit {
		return nil, ErrTooLarge
	}
	capacity := int64(len(head))
	if size >= 0 {
		capacity = size
	}
	buf := bytes.NewBuffer(make([]byte, 0, capacity))
	buf.Write(head)
	n, err := io.Copy(buf, io.LimitReader(r, limit+1-int64(len(head))))
	if err != nil {
		return nil, err
	}
	if int64(len(head))+n > limit {
		return nil, ErrTooLarge
	}
	return buf.Bytes(), nil
}

// ConvertFile returns the Part 10 file file written in target, losslessly:
// its data set converted (Convert) under a file meta information naming
// the new syntax, with the same SOP Class and SOP Instance UIDs (PS3.10
// 7.1). It returns the syntax the file was stored in. The errors are
// Convert's.
func ConvertFile(file []byte, target string) (out []byte, source string, err error) {
	req, err := network.StoreStreamRequestFromFile(bytes.NewReader(file), int64(len(file)))
	if err != nil {
		return nil, "", ErrNotConvertible
	}
	set, err := io.ReadAll(req.DataSet)
	if err != nil {
		return nil, "", errors.New("transcode: the data set cannot be read")
	}
	conv, err := Convert(set, req.TransferSyntaxUID, target)
	if err != nil {
		return nil, req.TransferSyntaxUID, err
	}
	var w memFile
	fw := filewriter.NewDCMFileWriter(filebase.NewFileWriter(&w))
	if err := fw.WritePreamble(); err != nil {
		return nil, req.TransferSyntaxUID, errors.New("transcode: the file meta information cannot be written")
	}
	if err := fw.WriteDICMPrefix(); err != nil {
		return nil, req.TransferSyntaxUID, errors.New("transcode: the file meta information cannot be written")
	}
	meta := &filewriter.FileMetaInfo{MediaStorageSOPClassUID: req.SOPClassUID, MediaStorageSOPInstanceUID: req.SOPInstanceUID, TransferSyntaxUID: target}
	if err := fw.WriteFileMetaInfo(meta); err != nil {
		return nil, req.TransferSyntaxUID, errors.New("transcode: the file meta information cannot be written")
	}
	return append(w.b, conv...), req.TransferSyntaxUID, nil
}

// memFile is an io.WriteSeeker over a byte slice, for the writer of a file
// meta information, which seeks back to fill in the group's length.
type memFile struct {
	b   []byte
	pos int64
}

// Write writes p at the current position, growing the file.
func (m *memFile) Write(p []byte) (int, error) {
	if end := m.pos + int64(len(p)); end > int64(len(m.b)) {
		m.b = append(m.b, make([]byte, end-int64(len(m.b)))...)
	}
	copy(m.b[m.pos:], p)
	m.pos += int64(len(p))
	return len(p), nil
}

// Seek moves the position, within or at the end of the file.
func (m *memFile) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
	case io.SeekCurrent:
		offset += m.pos
	case io.SeekEnd:
		offset += int64(len(m.b))
	default:
		return 0, errors.New("transcode: unknown seek origin")
	}
	if offset < 0 || offset > int64(len(m.b)) {
		return 0, errors.New("transcode: seek outside the file")
	}
	m.pos = offset
	return offset, nil
}
