// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/amrshadid/go-dicom/compress"
	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	gdweb "github.com/amrshadid/go-dicom/dicomweb"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/dicomweb"
)

// convertedFrames answers a request for frames held in the transfer syntax
// ts that accepts none of the forms they are stored in (PS3.18 8.7.3.3):
// decoded, as application/octet-stream in Explicit VR Little Endian, or
// encoded into the compressed type the request names. The form is chosen by
// gdweb.ChooseFrames, which takes each media range in the client's order and
// encodes without loss unless the request names a lossy syntax and the
// frames are not already lossy. The refusal perr is the answer when no form
// can be made: 406.
func (x *webRequest) convertedFrames(ctx context.Context, t target, sl *seriesLines, count int, ts string, perr *dicomweb.Error) error {
	src, err := x.openPixels(ctx, sl, t.series, *t.instance)
	if werr, ok := asWebError(err); ok {
		return x.refuse(werr)
	}
	if err != nil {
		return x.fail(err)
	}
	lossy := strings.TrimSpace(textOf(src.attrs, tagLossyImageCompression)) == "01"
	form, ferr := gdweb.ChooseFrames(x.r, ts, lossy)
	if ferr != nil || (!form.Decode && form.Syntax == ts) {
		return x.refuse(perr)
	}
	encode := ""
	if !form.Decode {
		encode = form.Syntax
	}
	return x.decodedFrames(ctx, src, count, form.Media, form.Syntax, encode)
}

// decodedFrames answers frames of an instance decoded (PS3.18
// 10.4.1.1.4, 8.7.3.3.1): each frame read by range and checked as a frame
// sent as stored is, decoded by go-dicom's decoder of its syntax into its
// samples, pixel after pixel, little endian, and sent as one part of
// application/octet-stream in Explicit VR Little Endian. The work is
// bounded before the first frame is decoded (pictureBudget), and the first
// frame is decoded before anything is written, so a frame whose syntax
// is not decoded here (406) or that cannot be decoded is answered with its
// status. count is how many frames the request names.
func (x *webRequest) decodedFrames(ctx context.Context, src *pixelSource, count int, media, syntax, encode string) error {
	maxBytes, _ := x.c.reads.DecodeBounds()
	if src.frameBytes > maxBytes {
		return x.refuse(pictureTooLarge("a frame of the instance is larger decoded than the server converts (transcode.max-bytes)"))
	}
	give, err := x.takeDecode(ctx)
	if perr, ok := asWebError(err); ok {
		return x.refuse(perr)
	}
	if err != nil {
		return x.fail(err)
	}
	defer give()
	var budget pictureBudget
	if perr := budget.add(src, count); perr != nil {
		return x.refuse(perr)
	}
	numbers := x.res.FrameNumbers
	decode := func(n int) ([]byte, error) {
		stored, err := src.ReadFrame(n - 1)
		if err != nil {
			return nil, err
		}
		// A native frame is its samples already, and go-dicom decodes
		// only compressed ones: it is encoded as it was read.
		out := stored
		if compress.IsEncapsulated(src.frames.transferSyntax) {
			if out, err = src.attrs.DecodeFrame(stored); err != nil {
				return nil, pixelFailure(src, err)
			}
		}
		if encode == "" {
			return out, nil
		}
		enc, err := encodeFrame(src.attrs, out, encode)
		if err != nil {
			return nil, &dicomweb.Error{Status: http.StatusNotAcceptable, Message: "a frame cannot be encoded as " + encode}
		}
		return enc, nil
	}
	first, err := decode(numbers[0])
	if perr, ok := asWebError(err); ok {
		return x.refuse(perr)
	}
	if err != nil {
		return x.fail(err)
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
	// The frames after the first are read under the recheck of the key.
	src.ctx = stream.ctx
	mp = dicomweb.NewMultipart(stream, media)
	if x.r.Method == http.MethodHead {
		return stream.end(nil, 0)
	}
	for i, n := range numbers {
		data := first
		if i > 0 {
			if err := stream.ctx.Err(); err != nil {
				return stream.end(context.Cause(stream.ctx), i)
			}
			if data, err = decode(n); err != nil {
				return stream.end(err, i)
			}
		}
		var part io.Writer
		if part, err = mp.Part(media, syntax); err == nil {
			_, err = part.Write(data)
		}
		if err != nil {
			return stream.end(err, i)
		}
	}
	if encode != "" {
		x.transcoded = map[string]int{encode: len(numbers)}
	}
	if err := mp.Close(); err != nil {
		return stream.end(err, len(numbers))
	}
	return stream.end(nil, len(numbers))
}

// tagLossyImageCompression is Lossy Image Compression (0028,2110), "01" when
// the pixels have been through a lossy coding (PS3.3 C.7.6.1.1.5).
var tagLossyImageCompression = tag.New(0x0028, 0x2110)

// textOf returns the text value of a tag, empty when it is absent.
func textOf(ds *dataset.Dataset, t tag.Tag) string {
	v, err := ds.GetTextValue(t)
	if err != nil {
		return ""
	}
	return v
}

// frameEncoding is how much a frame encoded into a lossy syntax loses: the
// request names the syntax, PS3.18 gives it no way to say how much.
var frameEncoding = gdweb.DefaultFrameEncoding

// encodeFrame encodes one decoded frame, its samples native little endian,
// into syntax: the frame alone in a data set that holds the attributes, given
// to the syntax's coder, and its one fragment taken out (PS3.18 8.7.3.3.2).
func encodeFrame(attrs *dataset.Dataset, samples []byte, syntax string) ([]byte, error) {
	encoder, ok := dataset.PixelEncoderFor(syntax)
	if !ok {
		return nil, errors.New("api: no coder for the syntax")
	}
	ds := attrs.Clone()
	vr := dataelem.OB
	if info, err := ds.GetPixelDataInfo(); err == nil && info.BitsAllocated > 8 {
		vr = dataelem.OW
	}
	ds.Remove(tagPixelData)
	ds.Remove(tagNumberOfFrames)
	ds.Remove(tagPerFrameGroups)
	if err := ds.Add(dataelem.NewDataElement(tagPixelData, vr, samples)); err != nil {
		return nil, err
	}
	if err := ds.Add(dataelem.NewDataElement(tagNumberOfFrames, dataelem.IS, "1")); err != nil {
		return nil, err
	}
	ds.SetTransferSyntaxUID(dicomweb.ExplicitLittle)
	params := dataset.EncoderParams{JPEGQuality: frameEncoding.JPEGQuality, JPEGLSNear: frameEncoding.JPEGLSNear, JPEG2000Rate: frameEncoding.JPEG2000Rate}
	if err := encoder.EncodeInPlace(ds, params); err != nil {
		return nil, err
	}
	return ds.GetEncapsulatedFrame(0)
}

var (
	tagNumberOfFrames = tag.New(0x0028, 0x0008)
	tagPerFrameGroups = tag.New(0x5200, 0x9230)
)
