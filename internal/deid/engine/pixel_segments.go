// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"errors"
	"fmt"

	"github.com/amrshadid/go-dicom/anonymize"
	"github.com/amrshadid/go-dicom/compress"
	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/tag"
)

// jpegTextFactor is how many times the compressed pixels' length the
// removal of JPEG segments allocates: the value read, the frames it is
// divided into, each frame cleaned, the frames encapsulated again, the
// division again for the check of what is left, with the slack of growing
// slices (measured: a frame of 32 MiB took 253 MiB, 7.9 times).
const jpegTextFactor = 8

// segmentsWithinLimit refuses compressed pixels whose segment removal would
// hold more than Image.Limit (jpegTextFactor times their length), or whose
// image is not described: its decoded size, which the limit is first held
// to, is then not known.
func (r *run) segmentsWithinLimit(elem *dataelem.DataElement, img Image) error {
	if _, err := r.top.GetPixelDataInfo(); err != nil || r.record.Pixels.DecodedBytes <= 0 {
		return &Failure{Cause: CausePixelsUnsupported, Path: formatTag(tagPixelData)}
	}
	var length int64
	switch v := elem.GetValue().(type) {
	case dataelem.ValueInFile:
		length = v.Length
	default:
		b, _ := elem.Bytes()
		length = int64(len(b))
	}
	if img.Limit > 0 && length > img.Limit/jpegTextFactor {
		return &Failure{Cause: CausePixelsTooLarge, Path: formatTag(tagPixelData)}
	}
	return nil
}

// planSegments removes the comment and application segments of pixels left
// compressed in the JPEG family, and the comment segments of JPEG 2000
// (pixel_j2k.go), or refuses an image whose compressed segments are not
// searched when the profile holds such images: the other encapsulated
// syntaxes but RLE (JPEG 2000 Part 2, the video syntaxes, JPEG XL, Deflated
// Image Frame Compression, any added later). Pixel Data left in the file is
// read into memory for it, within Image.Limit.
func (r *run) planSegments(w *PixelWork, elem *dataelem.DataElement, img Image) error {
	ref, inFile := elem.GetValue().(dataelem.ValueInFile)
	syntax := r.top.TransferSyntaxUID()
	if !compress.IsEncapsulated(syntax) || syntax == compress.RLELossless {
		// Native pixels have no segments; RLE's are packed samples, which
		// hold no text (PS3.5 G.3).
		return nil
	}
	j2k := j2kSyntax(syntax)
	// The engine walks the segments of the JPEG family and of JPEG 2000
	// Part 1 and HTJ2K itself (onlyDefinedSegments, removeJ2KText); any
	// other syntax is unsearched, whatever the library can read of it, and
	// the profile says whether it is held. Chosen by syntax, not by the
	// library's answer, so a library that comes to search more syntaxes
	// never sends one into a walk that does not know its markers.
	if !j2k && !jpegSyntax(syntax) {
		return r.unsearched()
	}
	if !j2k {
		_, err := anonymize.JPEGSegmentText(imageScratch(r.top))
		switch {
		case errors.Is(err, anonymize.ErrJPEGSegmentsNotSearched):
			return r.unsearched()
		case err != nil && !inFile:
			return &Failure{Cause: CausePixelsUndecodable, Path: formatTag(tagPixelData)}
		}
	}
	if err := r.withinLimit(w, img, ""); err != nil {
		return err
	}
	if err := r.segmentsWithinLimit(elem, img); err != nil {
		return err
	}
	scratch := imageScratch(r.top)
	if inFile {
		if img.Source == nil || ref.Length < 0 {
			return &Failure{Cause: CausePixelsUndecodable, Path: formatTag(tagPixelData)}
		}
		b := make([]byte, ref.Length)
		if _, err := img.Source.ReadAt(b, ref.Offset); err != nil {
			return fmt.Errorf("engine: reading the compressed pixels: %w", err)
		}
		held, _ := scratch.Get(tag.Tag(tagPixelData))
		held.SetValue(b)
	}
	if j2k {
		removed, err := removeJ2KText(scratch)
		if err != nil || len(removed) == 0 {
			return err
		}
		w.SegmentsRemoved = append(w.SegmentsRemoved, removed...)
		w.pixel, _ = scratch.Get(tag.Tag(tagPixelData))
		w.syntax = syntax
		return nil
	}
	before, _ := scratch.Get(tag.Tag(tagPixelData))
	held := before.GetValue()
	removed, err := anonymize.RemoveJPEGText(scratch)
	if err != nil {
		// A segment longer than its contents (anonymize.ErrJPEGSegmentOverlong,
		// a JPEG-LS extension segment of a layout the library does not know)
		// is room for text no decoder reads and that cannot be cut out
		// without rewriting the header: the image is held, never archived.
		return &Failure{Cause: CausePixelsUndecodable, Path: formatTag(tagPixelData)}
	}
	for _, s := range removed {
		if !s.Kept {
			w.SegmentsRemoved = append(w.SegmentsRemoved, s.Name())
		}
	}
	if err := onlyDefinedSegments(scratch); err != nil {
		return err
	}
	after, _ := scratch.Get(tag.Tag(tagPixelData))
	if rewritten(held, after.GetValue()) && len(w.SegmentsRemoved) == 0 {
		// The library cut text from a segment it keeps for the decoder (the
		// JPEG-LS color transform's, to its defined bytes): the frames are
		// rewritten, and are put in the data set though no segment is gone.
		w.SegmentsRemoved = append(w.SegmentsRemoved, "segment text")
	}
	if len(w.SegmentsRemoved) == 0 {
		return nil
	}
	w.pixel, _ = scratch.Get(tag.Tag(tagPixelData))
	w.syntax = syntax
	return nil
}

// unsearched is the answer for compressed pixels whose segments are not
// searched: a Failure (CausePixelTextUnsearched) when the profile holds
// them, as it does unless it says keep.
func (r *run) unsearched() error {
	if r.en.pixels == nil || r.en.pixels.HoldsUnsearchedSegments() {
		return &Failure{Cause: CausePixelTextUnsearched, Path: formatTag(tagPixelData)}
	}
	return nil
}

// jpegSyntax reports whether ts is of the JPEG family whose markers
// onlyDefinedSegments walks (ISO/IEC 10918-1, ISO/IEC 14495-1).
func jpegSyntax(ts string) bool {
	switch ts {
	case compress.JPEGBaseline, compress.JPEGExtended, compress.JPEGLosslessNonHierarch,
		compress.JPEGLossless, compress.JPEGLSLossless, compress.JPEGLSNearLossless:
		return true
	}
	return false
}
