// SPDX-License-Identifier: Apache-2.0

package header

import (
	"bytes"
	"errors"
	"io"
	"slices"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/filebase"
	"github.com/amrshadid/go-dicom/filereader"
	"github.com/amrshadid/go-dicom/tag"
)

// DataSetOffset returns where the data set starts in the file: the first
// byte after the File Meta Information (PS3.10 7.1), so a comparison of
// two files' content can leave out group 0002, which a receiver writes
// for itself (Source, Sending and Receiving AE Title) and which is not
// part of the instance.
func (h *Header) DataSetOffset() int64 { return h.file.DataSetOffset }

// Content is a file read whole (Whole): every element with its value as the
// file holds it, the pixel data among them.
type Content struct {
	file *filereader.DICOMFile
}

// Whole reads the file r holds, size bytes long, with every value held in
// memory. The library counts every value held against bound
// (filereader.ReadOptions.MaxHeaderBytes), so a file larger than bound is
// refused (*TooLargeError) before its values are allocated; a file that is
// not a whole DICOM file is a *NotDICOMError; any other error is a failure
// to read r. Nothing the library logs while reading reaches the server's
// log (discard).
func Whole(r io.ReaderAt, size, bound int64) (*Content, error) {
	if bound <= 0 {
		bound = MaxHeader
	}
	cr := &countingReader{r: io.NewSectionReader(r, 0, size)}
	df, err := filereader.ReadDICOMFileWithOptions(filebase.NewFileReader(cr), filereader.ReadOptions{
		MaxValueLength: valueLimit(bound),
		MaxHeaderBytes: bound,
		Logger:         discard,
	})
	if err != nil {
		if errors.Is(err, filereader.ErrValueTooLong) || errors.Is(err, filereader.ErrHeaderTooLarge) {
			return nil, &TooLargeError{Limit: bound}
		}
		if cr.err != nil {
			return nil, cr.err
		}
		return nil, &NotDICOMError{Offset: cr.pos, Why: filereader.ErrorKind(err).String()}
	}
	if _, err := build(df, size); err != nil {
		return nil, err
	}
	return &Content{file: df}, nil
}

// Dataset returns the file's data set with every value in memory, the pixel
// data among them, for a writer that changes the pixels and writes the file
// again without the file it came from (filewriter needs no value source).
// Each call makes its own data set.
func (c *Content) Dataset() *dataset.Dataset { return c.file.GetDataset() }

// tagPixelData is Pixel Data (7FE0,0010), the element a compressed transfer
// syntax encodes (PS3.5 8.2), which SameElements leaves to DecodedPixels;
// tagTrailingPadding is Data Set Trailing Padding (FFFC,FFFC), which a
// writer may add and which has no meaning (PS3.10 7.2).
var (
	tagPixelData       = tag.New(0x7FE0, 0x0010)
	tagTrailingPadding = tag.New(0xFFFC, 0xFFFC)
)

// SameElements reports whether c and o hold the same elements, Pixel Data
// (7FE0,0010) at the top level left out (samePixels in the caller judges
// it), with equal values: the same tags, in each sequence the same number
// of items, each holding the same elements, and every other value the same
// bytes. A value's bytes are the same in every little endian transfer
// syntax, explicit or implicit, so what is compared is the instance, not
// its encoding: the VR (which an implicit transfer syntax does not write,
// PS3.5 7.1.3), whether a length was defined, and group lengths
// (gggg,0000), which count the bytes of an encoding, are left out. Data Set
// Trailing Padding (FFFC,FFFC), which a writer may add or drop (PS3.10
// 7.2), is left out only when one of the two lacks it: held by both, its
// bytes must be equal, so no byte two files both hold differs unseen. A
// big endian file's binary values are in its own byte order, so it is not
// the same as a little endian one.
func (c *Content) SameElements(o *Content) bool {
	padding := c.top(tagTrailingPadding) != nil && o.top(tagTrailingPadding) != nil
	return sameElements(c.file.DataElements, o.file.DataElements, true, padding)
}

// top returns the data set's own element of tag t, or nil.
func (c *Content) top(t tag.Tag) *filereader.DataElementValue {
	for _, e := range c.file.DataElements {
		if e.Tag == t {
			return e
		}
	}
	return nil
}

// HasPixels reports whether the data set holds Pixel Data.
func (c *Content) HasPixels() bool { return c.top(tagPixelData) != nil }

// Encapsulated reports whether the Pixel Data is encapsulated (PS3.5 A.4):
// written with an undefined length, as items, as a compressed transfer
// syntax writes it.
func (c *Content) Encapsulated() bool {
	e := c.top(tagPixelData)
	return e != nil && e.UndefinedLength
}

// PixelValue returns the Pixel Data's value as the file holds it, every
// byte: the native samples with any padding byte, or the encapsulation
// item by item, the Basic Offset Table first; nil without Pixel Data.
func (c *Content) PixelValue() []byte {
	if e := c.top(tagPixelData); e != nil {
		return e.Value
	}
	return nil
}

// sameElements compares two lists of elements; top says they are a data
// set's own, where Pixel Data is left out, and Data Set Trailing Padding
// unless padding says both hold it.
func sameElements(a, b []*filereader.DataElementValue, top, padding bool) bool {
	a, b = compared(a, top, padding), compared(b, top, padding)
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		x, y := a[i], b[i]
		if x.Tag != y.Tag || x.ValueSkipped || y.ValueSkipped || (x.Items == nil) != (y.Items == nil) || len(x.Items) != len(y.Items) {
			return false
		}
		if x.Items == nil {
			if !bytes.Equal(x.Value, y.Value) {
				return false
			}
			continue
		}
		for j := range x.Items {
			if !sameElements(x.Items[j].Elements, y.Items[j].Elements, false, false) {
				return false
			}
		}
	}
	return true
}

// compared returns the elements sameElements compares, in order of tag.
func compared(list []*filereader.DataElementValue, top, padding bool) []*filereader.DataElementValue {
	out := make([]*filereader.DataElementValue, 0, len(list))
	for _, e := range list {
		if e.Tag.IsGroupLength() || (top && (e.Tag == tagPixelData || (e.Tag == tagTrailingPadding && !padding))) {
			continue
		}
		out = append(out, e)
	}
	slices.SortStableFunc(out, func(x, y *filereader.DataElementValue) int {
		switch {
		case x.Tag < y.Tag:
			return -1
		case x.Tag > y.Tag:
			return 1
		}
		return 0
	})
	return out
}

// DecodedPixels returns the file's Pixel Data decoded to native samples by
// the DICOM library, pixel-interleaved and little endian whatever the
// transfer syntax, and true; nil and true for a file without Pixel Data;
// false when it does not decode, or would decode to more than bound bytes.
func (c *Content) DecodedPixels(bound int64) ([]byte, bool) {
	ds := c.file.GetDataset()
	if !ds.Contains(tagPixelData) {
		return nil, true
	}
	if n, err := dataset.DecodedPixelSize(ds); err != nil || n > bound {
		return nil, false
	}
	px, err := ds.DecodedPixelData()
	if err != nil {
		return nil, false
	}
	return px, true
}
