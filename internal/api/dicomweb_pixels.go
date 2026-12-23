// SPDX-License-Identifier: Apache-2.0

package api

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/amrshadid/go-dicom/compress"
	"github.com/amrshadid/go-dicom/dataset"
	gdweb "github.com/amrshadid/go-dicom/dicomweb"
	"github.com/amrshadid/go-dicom/filebase"
	"github.com/amrshadid/go-dicom/filereader"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/blob/readat"
	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/dicomweb"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The bounds of the work one request for pictures (rendered or a
// thumbnail) or for decoded frames makes the server do. Decoding and
// drawing are the only answers of the DICOMweb services whose cost is CPU
// and memory rather than bytes read, so they are bounded by the samples
// they make: a request past a bound is refused with 413 before any frame
// is decoded, and asked again as several smaller requests, never as the
// same one later. They are fixed and not settings: a viewer asks for one
// frame or a few at a time, and these hold a whole series of a modality
// whose frames are small, and the largest single frame of any image in
// clinical use.
const (
	// MaxPictureFrames is the most frames one request turns into pixels:
	// pictures of a study, a series, an instance or a frame list, or
	// frames sent decoded.
	MaxPictureFrames = 256
	// MaxDecodedFrame is the most bytes one frame's samples take decoded
	// (Rows x Columns x Samples per Pixel x Bits Allocated): above the
	// largest projection radiograph or color slide frame, and far below
	// what a header that lies about its size could make the server hold.
	MaxDecodedFrame = 128 << 20
	// MaxPictureBytes is the most bytes of decoded samples one request
	// makes in all, which bounds the CPU time it takes, since every
	// decoder's and the renderer's work grows with the samples made.
	MaxPictureBytes = 1 << 30
	// pictureValueLimit is the longest value of an instance's header kept
	// for drawing it: its lookup tables (a palette or a modality LUT is up
	// to 128 KiB a channel) and its ICC profile, which a header read for
	// metadata leaves in the file. Pixel data is never read with the
	// header, whatever its length.
	pictureValueLimit = 1 << 20
)

// The messages of a request for pixels that cannot be met.
const (
	messageNotDrawn     = "the instance has no pixel data, so it is not rendered"
	messageFloatNotDraw = "the instance holds Float or Double Float Pixel Data, which is not rendered"
	messageNoneDrawn    = "none of the instances has pixel data that can be rendered"
	messageFrameDecode  = "a frame of the instance cannot be decoded here, though its stored bytes are whole; retrieve the instance or its frames as stored"
	messageBigEndian    = "the instance is in Explicit VR Big Endian, whose frames are not decoded or rendered; retrieve them as stored"
)

// tagPixelData is Pixel Data (7FE0,0010), the integer samples the
// renderer draws; Float and Double Float Pixel Data are not drawn.
var tagPixelData = tag.New(0x7FE0, 0x0010)

// pictureLogger is the logger every read of a header for drawing is given:
// what go-dicom logs while reading a damaged file names its tags, lengths
// and offsets, which reach no log.
var pictureLogger = slog.New(slog.DiscardHandler)

// pixelSource is one instance's frames as a request for pictures or for
// decoded frames reads them: its header, read once with the values drawing
// needs, and its frames, each read by ranged reads of its stored file and
// checked against the frame's SHA-256 when its line records one. It is
// the gdweb.FrameReader a picture is drawn from.
type pixelSource struct {
	ctx  context.Context
	x    *webRequest
	sl   *seriesLines
	held tenant.SeriesInstance
	// path names the series, for the message of a failure.
	series tenant.CatalogSeries
	attrs  *dataset.Dataset
	frames storedFrames
	// frameBytes is how many bytes one frame's samples take decoded.
	frameBytes int64
	// readErr is the last failure to read a frame's stored bytes, which a
	// picture's error hides behind the library's.
	readErr error
}

// count returns how many frames the instance has.
func (p *pixelSource) count() int { return len(p.frames.table) }

// openPixels reads what drawing or decoding an instance's frames needs:
// where its frames lie (framesOf) and its header with the values drawing
// needs. An instance without pixel data is NotFound; one whose frames are
// not byte ranges of its file, or are in Explicit VR Big Endian, or whose
// samples are floating point, is a *dicomweb.Error that says why; a header
// past receiver.header-limit is 413.
func (x *webRequest) openPixels(ctx context.Context, sl *seriesLines, s tenant.CatalogSeries, held tenant.SeriesInstance) (*pixelSource, error) {
	if err := x.readable(ctx, s, held); err != nil {
		return nil, err
	}
	line, err := sl.line(ctx, held.SOPInstanceUID)
	if err != nil {
		return nil, err
	}
	all, err := sl.src.framesOf(ctx, held, line)
	if fault.KindOf(err) == fault.Precondition {
		return nil, &dicomweb.Error{Status: http.StatusNotAcceptable, Message: fault.Message(err)}
	}
	if err != nil {
		return nil, err
	}
	ts := all.transferSyntax
	if ts != dicomweb.ImplicitLittle && ts != dicomweb.ExplicitLittle && !compress.IsEncapsulated(ts) {
		return nil, &dicomweb.Error{Status: http.StatusNotAcceptable, Message: messageBigEndian}
	}
	df, err := readPictureHeader(ctx, sl.src.file(held).Store(), held, sl.src.headerBound())
	if errors.Is(err, filereader.ErrHeaderTooLarge) || errors.Is(err, filereader.ErrValueTooLong) {
		return nil, tooLargeToAnswer("the instance's header is longer than receiver.header-limit, so it is not rendered or decoded")
	}
	if err != nil {
		// go-dicom's text may quote bytes of the file; the fixed message
		// says what failed.
		return nil, fault.Wrap(fault.DataLoss, errors.New("api: the instance's header cannot be read for its pixels"), "the instance's file is not what was archived")
	}
	px := df.PixelDataElement()
	if px == nil {
		return nil, fault.New(fault.NotFound, messageNoPixels)
	}
	if px.Tag != tagPixelData {
		return nil, &dicomweb.Error{Status: http.StatusNotImplemented, Message: messageFloatNotDraw}
	}
	attrs := df.GetDataset()
	info, err := attrs.GetPixelDataInfo()
	if err != nil || info.Rows < 1 || info.Columns < 1 || info.SamplesPerPixel < 1 || info.BitsAllocated < 1 {
		return nil, &dicomweb.Error{Status: http.StatusNotAcceptable, Message: "the instance's Image Pixel Module does not describe an image that can be decoded"}
	}
	frameBytes := int64(info.Rows) * int64(info.Columns) * int64(info.SamplesPerPixel) * int64((info.BitsAllocated+7)/8)
	return &pixelSource{ctx: ctx, x: x, sl: sl, held: held, series: s, attrs: attrs, frames: all, frameBytes: frameBytes}, nil
}

// readPictureHeader reads the header of the instance held, its file read
// through store, as drawing an image needs it: bulk data skipped, a value
// past pictureValueLimit refused, the header within bound bytes (from
// headerBoundOf). Drawing and a masked key's judgment of the pixels read it
// the one way, so both judge the same header.
func readPictureHeader(ctx context.Context, store blob.Store, held tenant.SeriesInstance, bound int64) (*filereader.DICOMFile, error) {
	size := held.Length
	ra := io.NewSectionReader(readat.New(ctx, store, held.Key, held.Offset+size), held.Offset, size)
	return filereader.ReadDICOMFileWithOptions(filebase.NewFileReader(io.NewSectionReader(ra, 0, size)), filereader.ReadOptions{
		SkipBulkData: true, BulkDataThreshold: pictureValueLimit,
		MaxValueLength: pictureValueLimit, MaxHeaderBytes: bound,
		Logger: pictureLogger,
	})
}

// ReadFrame returns frame i, counted from 0, as stored: its ranges of the
// instance's file joined, checked against its SHA-256 when its line
// records one (gdweb.FrameReader). A frame's stored bytes past
// MaxDecodedFrame are refused: no frame that fits once decoded is that
// long compressed.
func (p *pixelSource) ReadFrame(i int) ([]byte, error) {
	f, err := p.frames.frame(i + 1)
	if err != nil {
		p.readErr = err
		return nil, err
	}
	var length int64
	for _, r := range f.Ranges {
		if r.Offset < 0 || r.Length < 0 || r.Offset+r.Length > p.held.Length {
			p.readErr = fault.New(fault.DataLoss, messageBadSidecar)
			return nil, p.readErr
		}
		length += r.Length
	}
	if length > MaxDecodedFrame {
		p.readErr = pictureTooLarge("a frame's stored bytes are longer than " + strconv.Itoa(MaxDecodedFrame>>20) + " MiB")
		return nil, p.readErr
	}
	var sum *tenant.SHA256
	if f.SHA256 != "" {
		s, err := parseSHA256(f.SHA256)
		if err != nil {
			p.readErr = fault.New(fault.DataLoss, messageBadSidecar)
			return nil, p.readErr
		}
		sum = &s
	}
	src := p.sl.src.file(p.held)
	body := &rangesReader{ctx: p.ctx, src: src, base: p.held.Offset, ranges: f.Ranges}
	defer func() { _ = body.Close() }() // Only read from.
	out := bytes.NewBuffer(make([]byte, 0, length))
	chunk := min(max(length, 1), httpChunk)
	_, err = checkedread.CopyChecked(body, length, sum, [2][]byte{make([]byte, chunk), make([]byte, chunk)},
		func(b []byte) error { _, err := out.Write(b); return err })
	if err != nil {
		p.x.c.mismatched(p.ctx, src.Mismatch, err)
		p.readErr = instanceFailure(err, pathOf(p.series))
		return nil, p.readErr
	}
	return out.Bytes(), nil
}

// pictureTooLarge is the refusal of a request for pictures or decoded
// frames past one of the bounds of the work it makes (MaxPictureFrames,
// MaxDecodedFrame, MaxPictureBytes): 413, as an answer too large to make
// is (tooLargeToAnswer), with what to ask instead.
func pictureTooLarge(why string) *dicomweb.Error {
	return tooLargeToAnswer(why + "; ask for fewer frames in each request")
}

// pictureBudget counts the frames and decoded bytes a request has planned,
// and refuses the frame that passes a bound.
type pictureBudget struct {
	frames int
	bytes  int64
}

// add counts n frames of a source, or returns the refusal of the bound
// they pass.
func (b *pictureBudget) add(p *pixelSource, n int) *dicomweb.Error {
	if p.frameBytes > MaxDecodedFrame {
		return pictureTooLarge("a frame of the instance is " + strconv.FormatInt(p.frameBytes>>20, 10) + " MiB decoded, more than the " +
			strconv.Itoa(MaxDecodedFrame>>20) + " MiB one frame may take")
	}
	b.frames += n
	b.bytes += int64(n) * p.frameBytes
	if b.frames > MaxPictureFrames {
		return pictureTooLarge("the request turns more than " + strconv.Itoa(MaxPictureFrames) + " frames into pixels")
	}
	if b.bytes > MaxPictureBytes {
		return pictureTooLarge("the request decodes more than " + strconv.Itoa(MaxPictureBytes>>30) + " GiB of samples")
	}
	return nil
}

// pixelFailure returns what a failure to draw or decode a frame of p is:
// the failure to read its stored bytes when there was one; a refusal the
// library names (a syntax it does not decode, a viewport outside the
// frame) as its *dicomweb.Error; any other failure of the library's
// decoder, 406 with messageFrameDecode. The stored bytes were read and
// matched their checksum (a mismatch is readErr, data loss), so a decoder
// that cannot read them is a limit of this server, not damage to the
// archive: the caller can still retrieve the instance as stored (PS3.18
// 8.7.4). It is logged at WARN with the transfer syntax alone, so the
// syntax the decoder lacks is seen; the decoder's own text may quote the
// file's bytes and is not.
func pixelFailure(p *pixelSource, err error) error {
	if p.readErr != nil {
		return p.readErr
	}
	var re *gdweb.RequestError
	if errors.As(err, &re) {
		return &dicomweb.Error{Status: re.Status(), Message: re.Error()}
	}
	if errors.Is(err, dataset.ErrUndecodedSyntax) {
		return &dicomweb.Error{Status: http.StatusNotAcceptable, Message: "a frame of the instance is held in a transfer syntax that is not decoded here"}
	}
	if p.x != nil {
		p.x.c.log.Warn("api: a frame cannot be decoded for a picture or a decoded frame; answered 406",
			"transfer_syntax", p.frames.transferSyntax)
	}
	return &dicomweb.Error{Status: http.StatusNotAcceptable, Message: messageFrameDecode}
}

// asWebError reports the *dicomweb.Error err is, for the request to
// answer as a refusal of the protocol.
func asWebError(err error) (*dicomweb.Error, bool) {
	var perr *dicomweb.Error
	ok := errors.As(err, &perr)
	return perr, ok
}
