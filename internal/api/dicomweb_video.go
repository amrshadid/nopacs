// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"errors"
	"io"
	"net/http"

	"github.com/amrshadid/go-dicom/encaps"
	"github.com/amrshadid/go-dicom/video"

	"github.com/amrshadid/nopacs/internal/blob/readat"
	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/dicomweb"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/receive/sidecar"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The messages of a request for the frames of a video instance that cannot
// be met.
const (
	messageVideoOneStream    = "a video instance holds one stream, its frame 1; ask for frame 1"
	messageVideoNotConverted = "the instance's video stream cannot be put into the media type asked for here; retrieve its frames as stored (application/octet-stream)"
	messageVideoDamaged      = "the instance's video stream cannot be read from its file"
	messageVideoFragments    = "the instance's video stream has too many fragments to be served as video; retrieve the instance or its bulk data instead"
	// videoValueHeader is the bytes of the element header that precede the
	// value of Pixel Data in a video syntax, which is always Explicit VR
	// Little Endian, OB, with an undefined length: tag, VR, reserved, length
	// (PS3.5 7.1.2, A.4).
	videoValueHeader = 12
	// maxVideoFragments is the most fragments (items) a video's Pixel Data
	// may hold to be served: the walk that lists them holds one range each,
	// and a file of nothing but empty items would make millions of them.
	maxVideoFragments = 1 << 20
)

// errTooManyFragments is a video that holds more fragments than are served.
var errTooManyFragments = errors.New("api: the video holds too many fragments")

// limitedItems is an io.ReaderAt that fails after n reads: the walk over the
// items of Pixel Data (encaps.ItemRanges) reads one item header each, so it
// stops at n items.
type limitedItems struct {
	src io.ReaderAt
	n   int
	// failed is the first error of the source that is not the end of the
	// file: a storage that did not answer, or a request that was canceled,
	// which is not a damaged file.
	failed error
}

// ReadAt reads from the source until the allowance is spent.
func (l *limitedItems) ReadAt(p []byte, off int64) (int, error) {
	if l.n--; l.n < 0 {
		return 0, errTooManyFragments
	}
	n, err := l.src.ReadAt(p, off)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) && l.failed == nil {
		l.failed = err
	}
	return n, err
}

// videoSyntax reports whether the frames of an instance whose line names the
// transfer syntax ts are a video's.
func videoSyntax(ts string) bool { return video.CodecOfSyntax(ts) != video.UnknownCodec }

// convertedVideo reports whether the media type of the frames of an instance
// in the transfer syntax ts (PS3.18 Table 8.7.3-5) is made from the stored
// stream: video/mp4 for H.264, and for H.265 video/H265, an Annex B
// elementary stream. The stream is held in a transport or program stream or
// an MP4 file, whichever the sender wrote, which is not that type until it is
// put into it. MPEG-2 is video/mpeg whichever of its containers holds it, so
// its stored bytes are the answer.
func convertedVideo(ts string) bool {
	c := video.CodecOfSyntax(ts)
	return c == video.AVC || c == video.HEVC
}

// videoFrames answers a request for the frames of an instance whose line
// names a video transfer syntax (PS3.5 8.2.5 to 8.2.11): the Pixel Data's
// fragments are one stream cut with no regard to its frames, so there is no
// frame table to read frames by, and the instance's frame 1 is the whole
// stream (PS3.18 10.4.1.1.4). It is answered in the media type the video has
// (dicomweb.FrameMedia, PS3.18 Table 8.7.3-5): H.264 an MP4 file and H.265
// an Annex B elementary stream, made from the stored stream by
// video.RemuxMP4 and video.WriteElementaryStream, which copy its pictures
// and decode nothing, the stream read by ranges as it is written, never held
// whole; MPEG-2 as stored. A request that takes application/octet-stream and
// not the video's type is answered the stored stream as it lies in the file.
// A request that accepts neither is 406.
//
// No checksum is recorded for a stream, only for the whole file, so the file
// is read and matched with its archived checksum before the first byte is
// answered: a file that does not match is data loss, never a stream cut half
// way. That reads the instance once more than the answer does.
//
// A masked key meets what it meets at the frames of any instance: the caller
// located the instance and checked it readable as it does for them, and no
// picture is drawn, so no judgment of burned-in text is made.
func (x *webRequest) videoFrames(ctx context.Context, t target, sl *seriesLines, line sidecar.Instance) error {
	in := *t.instance
	ts := line.TransferSyntax
	// The line must be the instance's, as it must for any frame (framesOf).
	if line.Key != in.Key || line.Size != in.Size || (!in.ArchivedSHA256.IsZero() && line.SHA256 != in.ArchivedSHA256.String()) {
		return x.fail(fault.New(fault.DataLoss, messageBadSidecar))
	}
	if n := x.res.FrameNumbers; len(n) != 1 || n[0] != 1 {
		return x.refuse(&dicomweb.Error{Status: http.StatusNotFound, Message: messageVideoOneStream})
	}
	media, syntax, perr := dicomweb.AcceptFrames(x.r, ts)
	if perr != nil {
		return x.refuse(perr)
	}
	if line.PixelData == nil || line.PixelData.Length < videoValueHeader {
		return x.fail(fault.New(fault.NotFound, messageNoPixels))
	}
	var mp *dicomweb.Multipart
	stream, stop, err := x.openStream(ctx, func() {
		x.w.Header().Set("Content-Type", mp.ContentType())
		x.w.WriteHeader(http.StatusOK)
	})
	if err != nil {
		return x.fail(err)
	}
	defer stop()
	mp = dicomweb.NewMultipart(stream, media)
	if x.r.Method == http.MethodHead {
		return stream.end(nil, 0)
	}
	ctx = stream.ctx
	src := sl.src.file(in)
	if err := x.verifyFile(ctx, src, in); err != nil {
		return stream.end(instanceFailure(err, pathOf(t.series)), 0)
	}
	file := io.NewSectionReader(readat.New(ctx, src.Store(), in.Key, in.Offset+in.Length), in.Offset, in.Length)
	walk := &limitedItems{src: file, n: maxVideoFragments}
	items, err := encaps.ItemRanges(walk, line.PixelData.Offset+videoValueHeader, line.PixelData.Length-videoValueHeader)
	if errors.Is(err, errTooManyFragments) {
		return stream.end(&dicomweb.Error{Status: http.StatusNotAcceptable, Message: messageVideoFragments}, 0)
	}
	if walk.failed != nil {
		// The storage or the request failed: its own kind, not a damaged file.
		return stream.end(walk.failed, 0)
	}
	if err != nil || len(items) < 2 {
		// The line says there is a stream and the file holds none: not what
		// was archived. The error's text may name bytes of the file.
		return stream.end(fault.Wrap(fault.DataLoss, errors.New("api: the video's fragments cannot be read"), messageVideoDamaged), 0)
	}
	joined := encaps.Join(file, items[1:]) // The first item is the Basic Offset Table.
	var part io.Writer
	out := writerFunc(func(b []byte) (int, error) {
		if part == nil {
			w, err := mp.Part(media, syntax)
			if err != nil {
				return 0, err
			}
			part = w
		}
		return part.Write(b)
	})
	var cerr error
	switch {
	case media == dicomweb.MediaOctetStream || !convertedVideo(ts):
		_, cerr = io.Copy(out, io.NewSectionReader(joined, 0, joined.Size()))
	case video.CodecOfSyntax(ts) == video.AVC:
		cerr = video.RemuxMP4(out, joined, joined.Size())
	default:
		cerr = video.WriteElementaryStream(out, joined, joined.Size())
	}
	if cerr != nil {
		if part == nil {
			// Nothing was answered: the stream is not one the library puts
			// into this type, which the request can still avoid.
			x.c.log.Warn("api: a video stream cannot be put into its media type; answered 406", "transfer_syntax", ts)
			return stream.end(&dicomweb.Error{Status: http.StatusNotAcceptable, Message: messageVideoNotConverted}, 0)
		}
		return stream.end(instanceFailure(cerr, pathOf(t.series)), 0)
	}
	if part == nil {
		// A stream of no bytes still has its part.
		if _, err := out.Write(nil); err != nil {
			return stream.end(err, 0)
		}
	}
	if err := mp.Close(); err != nil {
		return stream.end(err, 1)
	}
	return stream.end(nil, 1)
}

// verifyFile reads the whole instance and matches it with the checksum it
// was archived under, returning the data loss of a file that is not what was
// archived. An instance whose catalog row holds no checksum is not read.
func (x *webRequest) verifyFile(ctx context.Context, src instanceFile, in tenant.SeriesInstance) error {
	if in.ArchivedSHA256.IsZero() {
		return nil
	}
	sum := in.ArchivedSHA256
	body := &rangesReader{ctx: ctx, src: src, base: in.Offset, ranges: []sidecar.Range{{Offset: 0, Length: in.Length}}}
	defer func() { _ = body.Close() }() // Only read from.
	chunk := min(max(in.Length, 1), httpChunk)
	_, err := checkedread.CopyChecked(body, in.Length, &sum, [2][]byte{make([]byte, chunk), make([]byte, chunk)},
		func([]byte) error { return nil })
	if err != nil {
		x.c.mismatched(ctx, src.Mismatch, err)
	}
	return err
}

// writerFunc is a function that is an io.Writer.
type writerFunc func([]byte) (int, error)

// Write calls f.
func (f writerFunc) Write(b []byte) (int, error) { return f(b) }
