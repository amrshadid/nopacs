// SPDX-License-Identifier: Apache-2.0

package header

import (
	"bytes"
	"encoding/binary"
	"errors"
	"path/filepath"
	"runtime"
	"testing"
)

// TestIdentifyFromAPrefix guards what a stream source reads before it
// decides where a file goes: for every corpus file, the whole file gives
// the same four UIDs and transfer syntax as Read, and complete; every
// prefix cut at any of a spread of points gives each UID either as Read
// gives it or empty, never a value cut short, and calls itself complete
// only once its data set was read past (0020,000E), when all four are
// there.
func TestIdentifyFromAPrefix(t *testing.T) {
	names, _ := filepath.Glob(filepath.Join("..", "testdata", "*.dcm"))
	for _, p := range names {
		name := filepath.Base(p)
		if name == "MR_truncated.dcm" {
			continue
		}
		h, data := read(t, name)
		want := Identity{TransferSyntaxUID: h.TransferSyntaxUID, Complete: true}
		want.SOPClassUID, _ = h.UID(SOPClassUID)
		want.SOPInstanceUID, _ = h.UID(SOPInstanceUID)
		want.StudyUID, _ = h.UID(StudyUID)
		want.SeriesUID, _ = h.UID(SeriesUID)
		got, err := Identify(data, true)
		if err != nil || got != want {
			t.Errorf("%s whole: %+v, %v; want %+v", name, got, err, want)
		}
		for cut := 132; cut < len(data); cut += 1 + cut/3 {
			got, err := Identify(data[:cut], false)
			if err != nil {
				// A cut inside the file meta information leaves no transfer
				// syntax to read the data set by.
				if !errors.Is(err, ErrNotDICOM) {
					t.Errorf("%s cut at %d: %v", name, cut, err)
				}
				continue
			}
			for _, c := range []struct{ got, want string }{
				{got.SOPClassUID, want.SOPClassUID}, {got.SOPInstanceUID, want.SOPInstanceUID},
				{got.StudyUID, want.StudyUID}, {got.SeriesUID, want.SeriesUID},
			} {
				if c.got != "" && c.got != c.want {
					t.Errorf("%s cut at %d: a UID read as %q, want %q or nothing", name, cut, c.got, c.want)
				}
			}
			if got.Complete && got != want {
				t.Errorf("%s cut at %d: complete with %+v, want %+v", name, cut, got, want)
			}
		}
	}
}

// longTextAfterTheUIDs returns MR_small.dcm with a private UT (0029,1000) of
// declared bytes put before its pixel data, after its UIDs, holding the first
// n of them (the file ends there when n is less than declared, the way a
// prefix of the file does), and the file's own UIDs.
func longTextAfterTheUIDs(t *testing.T, declared uint32, n int) ([]byte, Identity) {
	t.Helper()
	h, data := read(t, "MR_small.dcm")
	want := Identity{TransferSyntaxUID: h.TransferSyntaxUID, Complete: true}
	want.SOPClassUID, _ = h.UID(SOPClassUID)
	want.SOPInstanceUID, _ = h.UID(SOPInstanceUID)
	want.StudyUID, _ = h.UID(StudyUID)
	want.SeriesUID, _ = h.UID(SeriesUID)
	// UT, explicit VR little endian, with a four-byte length (PS3.5 7.1.2).
	el := []byte{0x29, 0x00, 0x00, 0x10, 'U', 'T', 0, 0, 0, 0, 0, 0}
	binary.LittleEndian.PutUint32(el[8:], declared)
	out := append(append([]byte{}, data[:h.PixelData.Offset]...), el...)
	out = append(out, bytes.Repeat([]byte{' '}, n)...)
	if n >= int(declared) {
		out = append(out, data[h.PixelData.Offset:]...)
	}
	return out, want
}

// TestIdentifyAValueLongerThanThePrefix guards the identification of a file
// whose header holds a text value longer than the prefix read to identify it
// (a private UT of 1.5 MiB after the UIDs, before the pixel data): the
// prefix ends inside the value, and the UIDs read before it are answered,
// complete, never refused as not DICOM; and a value that declares 4 GiB in a
// prefix of 64 KiB is not allocated.
func TestIdentifyAValueLongerThanThePrefix(t *testing.T) {
	const declared = 3 << 19 // 1.5 MiB
	file, want := longTextAfterTheUIDs(t, declared, declared)
	for _, n := range []int{64 << 10, 1 << 20} {
		got, err := Identify(file[:n], false)
		if err != nil || got != want {
			t.Errorf("a prefix of %d bytes: %+v, %v; want %+v", n, got, err, want)
		}
	}
	if got, err := Identify(file, true); err != nil || got != want {
		t.Errorf("the whole file: %+v, %v; want %+v", got, err, want)
	}
	huge, _ := longTextAfterTheUIDs(t, 0xFFFFFFFE, 64<<10)
	huge = huge[:64<<10]
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	got, err := Identify(huge, false)
	runtime.ReadMemStats(&after)
	if err != nil || got != want {
		t.Errorf("a value declared 4 GiB: %+v, %v; want %+v", got, err, want)
	}
	if grown := after.TotalAlloc - before.TotalAlloc; grown > 8<<20 {
		t.Errorf("Identify of 64 KiB allocated %d bytes for a value declared 4 GiB", grown)
	}
}

// TestIdentifyRefusesWhatIsNotDICOM guards that bytes without the preamble
// and DICM prefix are refused as not DICOM, whether whole or cut.
func TestIdentifyRefusesWhatIsNotDICOM(t *testing.T) {
	for _, b := range [][]byte{nil, []byte("not a DICOM file at all"), make([]byte, 4096)} {
		for _, whole := range []bool{true, false} {
			if _, err := Identify(b, whole); !errors.Is(err, ErrNotDICOM) {
				t.Errorf("Identify(%d bytes, whole %v) = %v, want ErrNotDICOM", len(b), whole, err)
			}
		}
	}
}
