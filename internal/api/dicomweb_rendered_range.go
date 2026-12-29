// SPDX-License-Identifier: Apache-2.0

package api

import (
	"fmt"
	"strconv"

	"github.com/amrshadid/go-dicom/dataset"
	gdweb "github.com/amrshadid/go-dicom/dicomweb"

	"github.com/amrshadid/nopacs/internal/dicomweb"
)

// spannedRender returns the Render that draws src and the frames it draws
// them from: want and src, or, for a
// grayscale image of one frame that has no window and no VOI LUT and is
// asked for none, a Render of the same request with a LINEAR_EXACT window
// (PS3.3 C.11.2.1.3.2) from the frame's lowest value to its highest, in
// the units its Modality LUT produces (Dataset.ValueRange, its padding
// values left out).
//
// The renderer's own default for such an image is the identity VOI LUT
// (PS3.3 C.11.2.1.2.2): the whole range its stored bits can hold, as
// dcmtk's dcmj2pnm draws it. A CT of 12 bits stored in 16 then holds its
// values in a few gray levels of 256 and reads as a flat gray square, in a
// viewer, a thumbnail or an assistant alike. Spanning the frame's own
// values is dcmj2pnm's --min-max-window, which viewers use. An image of
// several frames keeps the stored range: one scale for every frame needs
// the range of all of them, which drawing one frame would decode all the
// frames to find.
//
// The window is given as the request's window parameter (PS3.18
// 8.3.5.1.4), the one way the renderer takes a window from its caller. A
// request that names annotations or asks for the instance's ICC profile
// is drawn as asked, since those add warnings to the Render that draws the
// picture, and the response's Warning header is read from want. Anything
// that keeps the range from being found or the window from being taken (a
// span below 1, which a small rescale slope gives) draws the image as
// before, but a frame whose stored bytes could not be read: that failure
// is returned, so the frame is not read and reported a second time.
//
// The frame is read once (oneFrame) for the range and the picture; a
// compressed one is decoded twice, once for each, which the picture's
// budget does not count: at most one more decode for each picture drawn.
func (x *webRequest) spannedRender(want *gdweb.Render, src *pixelSource) (*gdweb.Render, gdweb.FrameReader, error) {
	if !spansItsValues(x, want, src.attrs) {
		return want, src, nil
	}
	frames := &oneFrame{read: src.ReadFrame, index: -1}
	low, high, err := src.attrs.ValueRange(src.ctx, frames)
	if err != nil && frames.failed != nil {
		return nil, nil, err
	}
	if err != nil || !(high > low) {
		return want, src, nil
	}
	q := x.r.URL.Query()
	q.Set("window", spanWindow(low, high))
	r := x.r.Clone(src.ctx)
	u := *x.r.URL
	u.RawQuery = q.Encode()
	r.URL = &u
	spanned, err := gdweb.ParseRender(r, x.res.Kind == dicomweb.Thumbnail)
	if err != nil {
		return want, src, nil
	}
	spanned.SetOverlays(want.Overlays())
	return spanned, frames, nil
}

// spanWindow is the window parameter that maps low to black and high to
// white: center (low+high)/2, width high-low, LINEAR_EXACT, which the
// renderer's own documentation names for spanning a range.
func spanWindow(low, high float64) string {
	f := func(v float64) string { return strconv.FormatFloat(v, 'g', -1, 64) }
	return fmt.Sprintf("%s,%s,linear-exact", f((low+high)/2), f(high-low))
}

// spansItsValues reports whether a picture of attrs is drawn over its own
// values (spannedRender): the request names no window, no annotation and
// no ICC profile, and the image is grayscale, of integers, of one frame,
// with no window and no VOI LUT of its own, in the data set or in an
// enhanced image's functional groups (Dataset.VOIChoices).
func spansItsValues(x *webRequest, want *gdweb.Render, attrs *dataset.Dataset) bool {
	if _, asked := x.r.URL.Query()["window"]; asked || want.Annotation() != 0 || want.ICCProfile() {
		return false
	}
	info, err := attrs.GetPixelDataInfo()
	if err != nil || info.SamplesPerPixel != 1 || info.NumberOfFrames > 1 || attrs.FloatPixelBits() != 0 {
		return false
	}
	if info.PhotometricInterpretation != "MONOCHROME1" && info.PhotometricInterpretation != "MONOCHROME2" {
		return false
	}
	choices, err := attrs.VOIChoices(0)
	return err == nil && len(choices) == 0
}

// oneFrame is a pixelSource as the reader of frames Dataset.ValueRange
// and the renderer take, which read part of a native frame too, a band at
// a time: the frame is read from its storage and checked once, kept for
// the picture's length, and each part cut from it. Without it every band
// read the whole frame again.
type oneFrame struct {
	// read reads a frame whole from its storage (pixelSource.ReadFrame).
	read  func(i int) ([]byte, error)
	index int
	data  []byte
	// failed is the error of a read of the stored frame that failed.
	failed error
}

// ReadFrame reads frame i, from its storage the first time.
func (f *oneFrame) ReadFrame(i int) ([]byte, error) {
	if f.index == i && f.data != nil {
		return f.data, nil
	}
	data, err := f.read(i)
	if err != nil {
		f.failed = err
		return nil, err
	}
	f.index, f.data = i, data
	return data, nil
}

// ReadFrameBytes fills p from frame i at offset.
func (f *oneFrame) ReadFrameBytes(i int, offset int64, p []byte) error {
	data, err := f.ReadFrame(i)
	if err != nil {
		return err
	}
	if offset < 0 || offset > int64(len(data)) || int64(len(p)) > int64(len(data))-offset {
		return fmt.Errorf("frame %d holds %d bytes, not %d from %d", i+1, len(data), len(p), offset)
	}
	copy(p, data[offset:])
	return nil
}
