// SPDX-License-Identifier: Apache-2.0

package header

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"
)

// explicitElement writes a data element in Explicit VR Little Endian with a
// two-byte length (PS3.5 7.1.2): the short value representations only.
func explicitElement(group, element uint16, vr string, value []byte) []byte {
	if len(value)%2 == 1 {
		value = append(value, ' ')
	}
	b := binary.LittleEndian.AppendUint16(nil, group)
	b = binary.LittleEndian.AppendUint16(b, element)
	b = append(b, vr...)
	b = binary.LittleEndian.AppendUint16(b, uint16(len(value))) // #nosec G115 -- the test's values are a few bytes.
	return append(b, value...)
}

// explicitSequence writes a sequence of defined length holding the items,
// each of defined length (PS3.5 7.5.1).
func explicitSequence(group, element uint16, items ...[]byte) []byte {
	var body []byte
	for _, it := range items {
		body = append(body, 0xFE, 0xFF, 0x00, 0xE0)
		body = binary.LittleEndian.AppendUint32(body, uint32(len(it))) // #nosec G115 -- an item is a few hundred bytes.
		body = append(body, it...)
	}
	b := binary.LittleEndian.AppendUint16(nil, group)
	b = binary.LittleEndian.AppendUint16(b, element)
	b = append(b, 'S', 'Q', 0, 0)
	b = binary.LittleEndian.AppendUint32(b, uint32(len(body))) // #nosec G115 -- a sequence of the test is under 4 GiB.
	return append(b, body...)
}

// withElement returns MR_small.dcm with the bytes of one element put before
// its data set, so the header holds it.
func withElement(t *testing.T, el []byte) []byte {
	t.Helper()
	b, ds, _ := mrSmall(t)
	return append(append(append([]byte{}, b[:ds]...), el...), b[ds:]...)
}

// srContent is a Content Sequence (PS3.3 C.17.3) of n text items, each with
// a value type, a relationship type, a concept name code and a text value:
// the density of a structured report, many short elements and small items.
func srContent(n int) []byte {
	code := explicitSequence(0x0040, 0xA043, bytes.Join([][]byte{
		explicitElement(0x0008, 0x0100, "SH", []byte("121071")),
		explicitElement(0x0008, 0x0102, "SH", []byte("DCM")),
		explicitElement(0x0008, 0x0104, "LO", []byte("Finding")),
	}, nil))
	item := bytes.Join([][]byte{
		explicitElement(0x0040, 0xA010, "CS", []byte("CONTAINS")),
		explicitElement(0x0040, 0xA040, "CS", []byte("TEXT")),
		code,
		explicitElement(0x0040, 0xA160, "LT", []byte("lesion")),
	}, nil)
	items := make([][]byte, n)
	for i := range items {
		items[i] = item
	}
	return explicitSequence(0x0040, 0xA730, items...)
}

// perFrameGroups is a Per-Frame Functional Groups Sequence (PS3.3 C.7.6.16)
// of n frames, each item holding the frame's content, plane position and
// plane orientation: the density of an enhanced multi-frame image.
func perFrameGroups(n int) []byte {
	frame := bytes.Join([][]byte{
		explicitSequence(0x0020, 0x9111, bytes.Join([][]byte{
			explicitElement(0x0020, 0x9157, "UL", []byte{1, 0, 0, 0, 2, 0, 0, 0}),
			explicitElement(0x0020, 0x9056, "SH", []byte("1")),
			explicitElement(0x0020, 0x9057, "UL", []byte{3, 0, 0, 0}),
		}, nil)),
		explicitSequence(0x0020, 0x9113, explicitElement(0x0020, 0x0032, "DS", []byte(`-100.5\-100.5\12.25`))),
		explicitSequence(0x0020, 0x9116, explicitElement(0x0020, 0x0037, "DS", []byte(`1\0\0\0\1\0`))),
		explicitSequence(0x0020, 0x9071, bytes.Join([][]byte{
			explicitElement(0x0018, 0x9087, "FD", make([]byte, 8)),
			explicitElement(0x0018, 0x9089, "FD", make([]byte, 24)),
		}, nil)),
	}, nil)
	items := make([][]byte, n)
	for i := range items {
		items[i] = frame
	}
	return explicitSequence(0x5200, 0x9230, items...)
}

// TestADenseHeaderIsReadUnderTheDefault guards the default bound against the
// memory the library charges for a header (a fixed cost for each element and
// item beside the values): a structured report of 50,000 text items, about
// 5 MiB of file bytes and 400,000 short elements, is read under the default
// bound, and an enhanced multi-frame header of 10,000 frames is as well; a
// report of 190,000 items, about 20 MiB in the file and some 900 MB parsed,
// is refused under the default and read once the bound is raised to 1 GiB.
func TestADenseHeaderIsReadUnderTheDefault(t *testing.T) {
	for _, c := range []struct {
		name string
		el   []byte
		min  int
	}{
		{"a structured report of 50,000 items", srContent(50000), 5 << 20},
		{"10,000 frames of functional groups", perFrameGroups(10000), 1 << 20},
	} {
		file := withElement(t, c.el)
		if len(file) < c.min {
			t.Fatalf("%s: the file is %d bytes", c.name, len(file))
		}
		h, err := Read(bytes.NewReader(file), int64(len(file)))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if _, ok := h.UID(SOPInstanceUID); !ok {
			t.Errorf("%s: no SOP Instance UID", c.name)
		}
	}
	file := withElement(t, srContent(190000))
	if len(file) < 20<<20 {
		t.Fatalf("the dense report is %d bytes", len(file))
	}
	_, err := Read(bytes.NewReader(file), int64(len(file)))
	var tl *TooLargeError
	if !errors.As(err, &tl) || tl.Limit != MaxHeader {
		t.Fatalf("a report of 190,000 items under the default: %v, want a TooLargeError of the default", err)
	}
	if _, err := ReadWithin(bytes.NewReader(file), int64(len(file)), 1<<30); err != nil {
		t.Fatalf("a report of 190,000 items within 1 GiB: %v", err)
	}
}
