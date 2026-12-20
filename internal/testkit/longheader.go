// SPDX-License-Identifier: Apache-2.0

package testkit

import (
	"bytes"
	"encoding/binary"
	"testing"
)

// LongHeader returns file, an Explicit VR Little Endian DICOM file whose
// Pixel Data is OW, with a Per-frame Functional Groups Sequence (5200,9230,
// PS3.3 C.7.6.16) of n items before its pixel data, as an enhanced
// multi-frame object of n frames holds it: each item an Image Comments
// (0020,4000) of 200 bytes. About 270 bytes of DICOM JSON an item, so 6,000
// items make a data set longer than a series' metadata file keeps.
func LongHeader(t testing.TB, file []byte, n int) []byte {
	t.Helper()
	at := bytes.LastIndex(file, []byte{0xE0, 0x7F, 0x10, 0x00, 'O', 'W', 0, 0})
	if at < 0 {
		t.Fatal("the file has no OW Pixel Data in Explicit VR Little Endian")
	}
	comment := append([]byte{0x20, 0x00, 0x00, 0x40, 'L', 'T', 200, 0}, bytes.Repeat([]byte{'a'}, 200)...)
	item := binary.LittleEndian.AppendUint32([]byte{0xFE, 0xFF, 0x00, 0xE0}, uint32(len(comment))) // #nosec G115 -- a fixed small length.
	item = append(item, comment...)
	items := bytes.Repeat(item, n)
	out := append(bytes.Clone(file[:at]), 0x00, 0x52, 0x30, 0x92, 'S', 'Q', 0, 0)
	out = binary.LittleEndian.AppendUint32(out, uint32(len(items))) // #nosec G115 -- a test's size.
	return append(append(out, items...), file[at:]...)
}
