// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"

	"github.com/amrshadid/go-dicom/compress"
	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/encaps"
	"github.com/amrshadid/go-dicom/tag"
)

// Reblanked says what BlankStored did to an archived image.
type Reblanked struct {
	// Kept reports that the pixels were left exactly as they were because
	// the image's transfer syntax cannot be written back: no coder writes it
	// (JPEG XL lossy and JPEG recompression, the video syntaxes) or the
	// library does not decode it. The image still holds whatever was in
	// the regions, and the caller says so.
	Kept bool
	// Unchanged reports that the regions already held the filling (an image
	// blanked there before), so nothing was coded and the data set was left
	// as it was: no new revision is due. For an image coded with loss again
	// it means every sample of the regions is within the coding's noise of
	// the filling (codingNoise).
	Unchanged bool
	// Reversible reports an image whose syntax allows loss but whose
	// pixels were stored without it (reversibleTwin), coded again without
	// loss and kept under its syntax.
	Reversible bool
	// Syntax is the image's transfer syntax, which BlankStored leaves as it
	// found it.
	Syntax string
}

// reversibleTwin maps a syntax that holds a lossy or a lossless codestream
// to its lossless-only twin, whose coder writes the reversible codestream
// the first allows too: JPEG 2000 (PS3.5 A.4.4) and HTJ2K (PS3.5 A.4.10)
// take the 5-3 wavelet under the lossy syntax, the codestream being the same
// as the lossless twin's. An image stored so is coded again without loss and
// keeps its syntax, so a lossless archive is never made lossy by blanking.
var reversibleTwin = map[string]string{
	compress.JPEG2000Lossy: compress.JPEG2000Lossless,
	compress.HTJ2K:         compress.HTJ2KLossless,
}

// j2kWavelet97 is SPcod's and SPcoc's transformation for the irreversible
// 9-7 wavelet; 1 is the reversible 5-3 (T.800 Table A.20).
const j2kWavelet97 = 0

// BlankStored fills regions of every frame of the image in ds with black and
// codes the result in the transfer syntax the image was stored in, so an
// archived image is blanked without growing into uncompressed pixels. ds
// holds its Pixel Data in memory. A lossless syntax comes back lossless, bit
// for bit outside the regions, and so does an image stored without loss in a
// syntax that allows loss (reversibleTwin). Any other image in a lossy
// syntax is coded again with params (its loss is taken a second time, and
// Lossy Image Compression says so). Native pixels are filled in a copy and
// put back.
//
// The image is decoded once, whole, and filled in a copy of its samples: the
// two are compared, and an image whose regions already hold the filling is
// reported Unchanged and not coded again. An image coded with loss never
// decodes to the filling exactly, so for it "already filled" is every sample
// of the regions within codingNoise of the filling: a second run, or a run
// tried again after a crash, writes no further degraded revision. It holds
// twice the decoded image beside the stored pixels while it works.
//
// An image in a syntax that cannot be written back (dataset.ErrNoEncoder) or
// read (dataset.ErrUndecodedSyntax) is left untouched and reported as Kept,
// never written native: the caller keeps it and tells the person. Any other
// failure is returned with ds unchanged, for the caller to stop and report.
// Every new element is made before the first is put in ds, and the elements
// it takes out are put back should a put fail, so ds is never left half
// changed.
func BlankStored(ds *dataset.Dataset, regions []dataset.PixelRegion, params dataset.EncoderParams) (Reblanked, error) {
	stored := ds.TransferSyntaxUID()
	out := Reblanked{Syntax: stored}
	encapsulated := compress.IsEncapsulated(stored)
	enc, coded := dataset.PixelEncoderFor(stored)
	if encapsulated && !coded {
		// Known before a frame is decoded: the image could be filled but
		// never written back in its own syntax.
		out.Kept = true
		return out, nil
	}
	if twin, ok := reversibleTwin[stored]; ok && storedLossless(ds) {
		enc, _ = dataset.PixelEncoderFor(twin)
		out.Reversible = true
	}
	// JPEG-LS near-lossless is coded at the NEAR params give, 0 here, which
	// loses nothing: its filling decodes exactly.
	lossy := encapsulated && enc.Lossy && (enc.UID != compress.JPEGLSNearLossless || params.JPEGLSNear != 0)
	scratch := imageScratch(ds)
	if err := scratch.DecompressInPlace(); err != nil {
		if errors.Is(err, dataset.ErrUndecodedSyntax) {
			out.Kept = true
			return out, nil
		}
		return out, fmt.Errorf("engine: decoding the stored pixels: %w", err)
	}
	before, ok := pixelBytes(scratch)
	if !ok {
		return out, errors.New("engine: the image's pixel data is not held in memory")
	}
	// The scratch is native by now, so the fill is in place and its syntax is
	// kept (the answer is always true): the coder below writes it back.
	if _, err := scratch.RecompressRedactingRegionsWith(dataset.RedactOptions{}, regions...); err != nil {
		return out, fmt.Errorf("engine: blanking the stored pixels: %w", err)
	}
	after, ok := pixelBytes(scratch)
	if !ok {
		return out, errors.New("engine: the blanked pixel data is not held in memory")
	}
	if bytes.Equal(before, after) || lossy && withinCodingNoise(scratch, before, after) {
		out.Unchanged = true
		return out, nil
	}
	if encapsulated {
		// Blanking a lossy image codes it again in its own syntax, a second
		// loss taken on purpose: without it the burned-in text stays (PS3.15
		// E.1, Clean Pixel Data). The coder keeps Lossy Image Compression 01
		// and appends this coding's ratio and method (PS3.3 C.7.6.1.1.5).
		params.AllowFurtherLoss = true
		if err := enc.EncodeInPlace(scratch, params); err != nil {
			if errors.Is(err, dataset.ErrNoEncoder) {
				out.Kept = true
				return out, nil
			}
			return out, fmt.Errorf("engine: coding the blanked pixels in %s: %w", stored, err)
		}
		// The twin's codestream under the image's own syntax, which allows
		// it (reversibleTwin); the description the twin's coder wrote (a
		// YBR_RCT color image) holds under both.
		scratch.SetTransferSyntaxUID(stored)
	}
	// What coding and decoding rewrote is the image's own description and
	// its pixels: take both back, and leave every other element as it was.
	next := make([]*dataelem.DataElement, 0, len(scratch.Tags()))
	for _, t := range scratch.Tags() {
		e, _ := scratch.Get(t)
		if e == nil {
			return out, errors.New("engine: the blanked image lost an element")
		}
		next = append(next, dataelem.NewDataElement(t, e.GetVR(), e.GetValue()))
	}
	return out, swapImage(ds, next, scratch.TransferSyntaxUID())
}

// storedLossless reports whether the image in ds, in a syntax that holds
// either, was stored without loss: Lossy Image Compression (0028,2110) is
// absent or 00 (PS3.3 C.7.6.1.1.5), or every frame is a codestream whose
// every COD and COC names the reversible wavelet. Coding such an image again
// without loss never loses more than it held, so either sign is enough.
func storedLossless(ds *dataset.Dataset) bool {
	if v, ok := topText(ds, tagLossyCompression); !ok || v == "00" {
		return true
	}
	return j2kReversible(ds)
}

// j2kReversible reports whether every frame of the JPEG 2000 Pixel Data of
// ds is a codestream the walk vouches for (pixel_j2k.go) that names only
// the reversible 5-3 wavelet. A frame it cannot walk counts as irreversible.
func j2kReversible(ds *dataset.Dataset) bool {
	enc, err := ds.ExtractEncapsulatedFrames()
	if err != nil {
		return false
	}
	n := 0
	if info, err := ds.GetPixelDataInfo(); err == nil {
		n = info.NumberOfFrames
	}
	frames, err := encaps.Frames(enc, n)
	if err != nil || len(frames) == 0 {
		return false
	}
	for _, f := range frames {
		w := &j2kWalk{f: f, main: newJ2KCoding(), tiles: map[int]*j2kCoding{}}
		if !w.walk() || w.irreversible {
			return false
		}
	}
	return true
}

// codingNoise is how far a decoded sample of a region filled before may
// lie from the filling and still be taken for the filling, for samples of
// bitsStored bits: one thirty-second of their range, at least 16. Coding
// the filling again next to the brightest samples leaves ringing at the
// region's edges; measured beside a full-range pattern, JPEG at quality 95
// leaves at most 7 of 255 at 8 bits and 5 of 4095 at 12, JPEG 2000 and
// HTJ2K at 50 dB at most 3 of 255, 41 of 4095 and 775 of 65535, under
// half the bound at every depth. Burned-in text is drawn to be read, far
// from the darkest value the filling holds, so a region that still holds
// it lies well past the bound.
func codingNoise(bitsStored int) int64 {
	return max(16, int64(1)<<bitsStored>>5)
}

// withinCodingNoise reports whether every sample of after, the decoded
// image of scratch with its regions filled, lies within codingNoise of the
// same sample of before, the image as decoded: outside the regions the two
// are equal, so this asks whether the regions held the filling already, as
// near as lossy coding gives it back. Samples of 8 or 16 bits are compared,
// signed as Pixel Representation says; any other layout is never within.
func withinCodingNoise(scratch *dataset.Dataset, before, after []byte) bool {
	info, err := scratch.GetPixelDataInfo()
	if err != nil || len(before) != len(after) {
		return false
	}
	bits := info.BitsStored
	if bits <= 0 || bits > info.BitsAllocated {
		bits = info.BitsAllocated
	}
	bound := codingNoise(bits)
	signed := info.PixelRepresentation == 1
	sample := func(b []byte, i int) int64 {
		var v int64
		if info.BitsAllocated == 8 {
			v = int64(b[i])
		} else {
			v = int64(binary.LittleEndian.Uint16(b[2*i:]))
		}
		v &= 1<<bits - 1
		if signed && v&(1<<(bits-1)) != 0 {
			v -= 1 << bits
		}
		return v
	}
	var n int
	switch info.BitsAllocated {
	case 8:
		n = len(before)
	case 16:
		n = len(before) / 2
	default:
		return false
	}
	for i := 0; i < n; i++ {
		d := sample(before, i) - sample(after, i)
		if d > bound || -d > bound {
			return false
		}
	}
	return true
}

// swapImage replaces the top-level elements of groups 0028 and 7FE0 of ds
// with next and sets its transfer syntax, or, should a put fail, puts back
// every element it took out and leaves ds as it found it.
func swapImage(ds *dataset.Dataset, next []*dataelem.DataElement, syntax string) error {
	var oldTags []tag.Tag
	var old []*dataelem.DataElement
	for _, t := range ds.Tags() {
		if g := uint16(uint32(t) >> 16); g == groupImagePixel || g == groupPixelData {
			e, _ := ds.Get(t)
			oldTags, old = append(oldTags, t), append(old, e)
		}
	}
	for _, t := range oldTags {
		ds.Remove(t)
	}
	for i, e := range next {
		if err := ds.Add(e); err != nil {
			for _, put := range next[:i] {
				if t, ok := put.GetTag().(tag.Tag); ok {
					ds.Remove(t)
				}
			}
			for _, e := range old {
				_ = ds.Add(e) // An element the data set held a moment ago, which Add takes.
			}
			return fmt.Errorf("engine: putting the blanked pixels back: %w", err)
		}
	}
	ds.SetTransferSyntaxUID(syntax)
	return nil
}

// pixelBytes returns the Pixel Data of ds when it is held in memory.
func pixelBytes(ds *dataset.Dataset) ([]byte, bool) {
	e, ok := ds.Get(tag.Tag(tagPixelData))
	if !ok {
		return nil, false
	}
	return e.Bytes()
}
