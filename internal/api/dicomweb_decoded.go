// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"io"
	"net/http"

	"github.com/amrshadid/go-dicom/compress"
	gdweb "github.com/amrshadid/go-dicom/dicomweb"

	"github.com/amrshadid/nopacs/internal/dicomweb"
)

// decodable reports whether a request for frames held in the transfer
// syntax ts, which accepts none of the forms they are stored in, accepts
// them decoded: compressed frames sent as application/octet-stream in
// Explicit VR Little Endian (PS3.18 8.7.3.3.1, 8.7.3.5.2). Each media
// range the request lists is put to gdweb.ChooseFrames alone, in the
// client's order: asked about the whole list it answers the first form it
// can meet, which for a list that names another compressed type first
// (image/jxl, image/jpx) is that type encoded, which is never done here,
// and the decoded form the client also accepts would be lost to a 406.
// Native frames are sent as stored or not at all.
func decodable(r *http.Request, ts string) bool {
	if !compress.IsEncapsulated(ts) {
		return false
	}
	for _, media := range dicomweb.AcceptRanges(r) {
		one := r.Clone(r.Context())
		u := *r.URL
		q := u.Query()
		q.Del("accept")
		u.RawQuery = q.Encode()
		one.URL = &u
		one.Header.Set("Accept", media)
		// lossy only matters for a frame to be encoded again, which is
		// never done here.
		if form, err := gdweb.ChooseFrames(one, ts, false); err == nil && form.Decode {
			return true
		}
	}
	return false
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
func (x *webRequest) decodedFrames(ctx context.Context, t target, sl *seriesLines, count int) error {
	src, err := x.openPixels(ctx, sl, t.series, *t.instance)
	if perr, ok := asWebError(err); ok {
		return x.refuse(perr)
	}
	if err != nil {
		return x.fail(err)
	}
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
		out, err := src.attrs.DecodeFrame(stored)
		if err != nil {
			return nil, pixelFailure(src, err)
		}
		return out, nil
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
	mp = dicomweb.NewMultipart(stream, dicomweb.MediaOctetStream)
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
		if part, err = mp.Part(dicomweb.MediaOctetStream, dicomweb.ExplicitLittle); err == nil {
			_, err = part.Write(data)
		}
		if err != nil {
			return stream.end(err, i)
		}
	}
	if err := mp.Close(); err != nil {
		return stream.end(err, len(numbers))
	}
	return stream.end(nil, len(numbers))
}
