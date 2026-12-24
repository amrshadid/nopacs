// SPDX-License-Identifier: Apache-2.0

package testkit

import (
	"bytes"
	"context"
	"strconv"
	"testing"

	"github.com/amrshadid/go-dicom/compress"
	"github.com/amrshadid/go-dicom/filebase"
	"github.com/amrshadid/go-dicom/filereader"
	"github.com/amrshadid/go-dicom/filewriter"
	"github.com/amrshadid/go-dicom/tag"
)

// VideoFile returns file, a DICOM file of the public corpus, written again as
// a video instance of the transfer syntax syntax: its Pixel Data is stream,
// the bytes of one video bitstream, as one fragment behind an empty Basic
// Offset Table (PS3.5 8.2.5 to 8.2.11), and its Number of Frames is frames,
// the count the stream holds.
func VideoFile(tb testing.TB, file []byte, syntax string, stream []byte, frames int) []byte {
	tb.Helper()
	df, err := filereader.ReadDICOMFileWithOptions(filebase.NewFileReader(bytes.NewReader(file)), filereader.ReadOptions{})
	if err != nil {
		tb.Fatal(err)
	}
	value, err := compress.EncapsulateFrames([][]byte{stream}, 1, false)
	if err != nil {
		tb.Fatal(err)
	}
	return videoWith(tb, df, syntax, value, frames)
}

// VideoFileOfFragments is VideoFile whose Pixel Data is an empty Basic Offset
// Table and fragments empty fragments, a stream no player could use, for the
// bound on how many a server walks.
func VideoFileOfFragments(tb testing.TB, file []byte, syntax string, fragments int) []byte {
	tb.Helper()
	df, err := filereader.ReadDICOMFileWithOptions(filebase.NewFileReader(bytes.NewReader(file)), filereader.ReadOptions{})
	if err != nil {
		tb.Fatal(err)
	}
	item := []byte{0xFE, 0xFF, 0x00, 0xE0, 0, 0, 0, 0}
	value := bytes.Repeat(item, fragments+1) // The first item is the Basic Offset Table.
	value = append(value, 0xFE, 0xFF, 0xDD, 0xE0, 0, 0, 0, 0)
	return videoWith(tb, df, syntax, value, 1)
}

// videoWith writes df again with value as its encapsulated Pixel Data.
func videoWith(tb testing.TB, df *filereader.DICOMFile, syntax string, value []byte, frames int) []byte {
	tb.Helper()
	ds := df.GetDataset()
	if err := ds.SetValue(tag.New(0x7FE0, 0x0010), value); err != nil {
		tb.Fatal(err)
	}
	if err := ds.SetValue(tag.New(0x0028, 0x0008), []byte(evenText(strconv.Itoa(frames)))); err != nil {
		tb.Fatal(err)
	}
	ds.SetTransferSyntaxUID(syntax)
	var out bytes.Buffer
	if err := filewriter.Write(context.Background(), &out, nil, ds, filewriter.WriteOptions{}); err != nil {
		tb.Fatal(err)
	}
	return out.Bytes()
}

// evenText pads text with a space to an even length, as an IS value is
// written (PS3.5 6.2).
func evenText(text string) string {
	if len(text)%2 == 1 {
		return text + " "
	}
	return text
}
