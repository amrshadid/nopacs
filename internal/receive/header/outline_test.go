// SPDX-License-Identifier: Apache-2.0

package header

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"testing"

	"github.com/amrshadid/nopacs/internal/core/naming"
)

// perFrameFile returns MR_small.dcm with a Per-frame Functional Groups
// Sequence (5200,9230, PS3.3 C.7.6.16) of n items placed before its pixel
// data, as an enhanced multi-frame object of n frames holds it: each item a
// Frame Content Sequence (0020,9111) of one item holding a Frame Acquisition
// DateTime (0018,9074) that names the frame, and an Image Comments
// (0020,4000) of 200 bytes, 258 bytes an item in the file. Explicit VR
// little endian (PS3.5 7.1.2), every length defined.
func perFrameFile(t *testing.T, n int) (file []byte, whole *Header) {
	t.Helper()
	b, _, h := mrSmall(t)
	short := func(group, elem uint16, vr string, v []byte) []byte {
		e := binary.LittleEndian.AppendUint16(nil, group)
		e = binary.LittleEndian.AppendUint16(e, elem)
		e = append(e, vr...)
		e = binary.LittleEndian.AppendUint16(e, uint16(len(v))) // #nosec G115 -- a test's short value.
		return append(e, v...)
	}
	long := func(group, elem uint16, vr string, v []byte) []byte {
		e := binary.LittleEndian.AppendUint16(nil, group)
		e = binary.LittleEndian.AppendUint16(e, elem)
		e = append(e, vr...)
		e = append(e, 0, 0)
		e = binary.LittleEndian.AppendUint32(e, uint32(len(v))) // #nosec G115 -- a test's size.
		return append(e, v...)
	}
	item := func(v []byte) []byte {
		e := []byte{0xFE, 0xFF, 0x00, 0xE0}
		e = binary.LittleEndian.AppendUint32(e, uint32(len(v))) // #nosec G115 -- a test's size.
		return append(e, v...)
	}
	comments := bytes.Repeat([]byte{'a'}, 200)
	var items []byte
	for i := range n {
		when := short(0x0018, 0x9074, "DT", fmt.Appendf(nil, "2026010112%04d", i%10000))
		items = append(items, item(append(long(0x0020, 0x9111, "SQ", item(when)), short(0x0020, 0x4000, "LT", comments)...))...)
	}
	seq := long(0x5200, 0x9230, "SQ", items)
	at := h.PixelData.Offset
	file = append(append(append([]byte{}, b[:at]...), seq...), b[at:]...)
	whole, err := ReadWithin(bytes.NewReader(file), int64(len(file)), 64<<20)
	if err != nil {
		t.Fatalf("the file read whole within 64 MiB: %v", err)
	}
	return file, whole
}

// TestAHeaderPastTheBoundIsReadAsItsOutline guards ReadOutline: a header of
// 20,000 per-frame items (5 MB in the file), refused whole within a bound of
// 1 MiB, is read as its outline within it: the placing UIDs, the pixel
// data's place and a value through the first item of each sequence are
// those of the whole read, it says it is an outline, and every method that
// would give the data set (Dataset, DICOMJSON, DICOMJSONShort,
// DICOMJSONBulk) refuses with the bound rather than give one cut short.
func TestAHeaderPastTheBoundIsReadAsItsOutline(t *testing.T) {
	file, whole := perFrameFile(t, 20000)
	r, size := bytes.NewReader(file), int64(len(file))
	var tl *TooLargeError
	if _, err := ReadWithin(r, size, 1<<20); !errors.As(err, &tl) {
		t.Fatalf("read whole within 1 MiB: %v, want a TooLargeError", err)
	}
	h, err := ReadOutline(r, size, 1<<20)
	if err != nil {
		t.Fatalf("read as its outline within 1 MiB: %v", err)
	}
	if !h.Outline() || whole.Outline() {
		t.Fatalf("Outline: %v for the outline, %v for the whole read", h.Outline(), whole.Outline())
	}
	for _, a := range []Attribute{SOPClassUID, SOPInstanceUID, StudyUID, SeriesUID} {
		got, _ := h.UID(a)
		want, _ := whole.UID(a)
		if got != want || got == "" {
			t.Errorf("%s: %q, want %q", a, got, want)
		}
	}
	if h.PixelData != whole.PixelData || !h.HasPixelData || h.TransferSyntaxUID != whole.TransferSyntaxUID {
		t.Errorf("pixel data %+v (%v) in %s, want %+v in %s", h.PixelData, h.HasPixelData, h.TransferSyntaxUID, whole.PixelData, whole.TransferSyntaxUID)
	}
	path := []naming.Tag{naming.NewTag(0x5200, 0x9230), naming.NewTag(0x0020, 0x9111), naming.NewTag(0x0018, 0x9074)}
	if v, ok, err := h.Item(path); err != nil || !ok || v != "20260101120000" {
		t.Errorf("the first frame's date and time: %q %v %v", v, ok, err)
	}
	if _, _, _, err := h.Dataset(r); !errors.As(err, &tl) || tl.Limit != 1<<20 {
		t.Errorf("Dataset of an outline: %v, want a TooLargeError of 1 MiB", err)
	}
	for name, f := range map[string]func() ([]byte, error){
		"DICOMJSON":      h.DICOMJSON,
		"DICOMJSONShort": h.DICOMJSONShort,
		"DICOMJSONBulk":  func() ([]byte, error) { return h.DICOMJSONBulk(nil, true) },
	} {
		if js, err := f(); !errors.As(err, &tl) || tl.Limit != 1<<20 || js != nil {
			t.Errorf("%s of an outline: %d bytes, %v, want a TooLargeError of 1 MiB", name, len(js), err)
		}
	}
	h, err = ReadOutline(r, size, 64<<20)
	if err != nil || h.Outline() {
		t.Fatalf("within 64 MiB: outline %v, %v", h != nil && h.Outline(), err)
	}
	if _, err := h.DICOMJSON(); err != nil {
		t.Fatalf("DICOMJSON of a header read whole: %v", err)
	}
}

// TestAnOutlineStaysWithinTheBound guards that the outline read keeps the
// bound on what is held: a top-level text value past the bound, and 60,000
// empty items (which hold no element to give back), are refused by
// ReadOutline as by ReadWithin.
func TestAnOutlineStaysWithinTheBound(t *testing.T) {
	b, ds, _ := mrSmall(t)
	el := []byte{0x10, 0x00, 0x00, 0x40, 'U', 'T', 0, 0, 0, 0, 0, 0}
	binary.LittleEndian.PutUint32(el[8:], 2<<20)
	text := append(append(append([]byte{}, b[:ds]...), el...), bytes.Repeat([]byte{' '}, 2<<20)...)
	text = append(text, b[ds:]...)
	const items = 60000
	sq := []byte{0x08, 0x00, 0x40, 0x11, 'S', 'Q', 0, 0, 0, 0, 0, 0}
	binary.LittleEndian.PutUint32(sq[8:], items*8)
	for range items {
		sq = append(sq, 0xFE, 0xFF, 0x00, 0xE0, 0, 0, 0, 0)
	}
	empty := append(append(append([]byte{}, b[:ds]...), sq...), b[ds:]...)
	for name, file := range map[string][]byte{"a long value": text, "empty items": empty} {
		_, err := ReadOutline(bytes.NewReader(file), int64(len(file)), 1<<20)
		var tl *TooLargeError
		if !errors.As(err, &tl) || tl.Limit != 1<<20 {
			t.Errorf("%s: %v, want a TooLargeError of 1 MiB", name, err)
		}
	}
}
