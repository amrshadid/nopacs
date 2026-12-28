// SPDX-License-Identifier: Apache-2.0

package api

import (
	"bytes"
	"errors"
	"testing"
)

// TestAFrameDrawnOverItsValuesIsReadOnce guards the reader of a frame
// drawn over its own values: the range and the picture read it a band at a
// time, and the frame is read from its storage once for all of them, never
// once a band (a 27 MiB frame read in 1 MiB bands was read 27 times); a
// part asked past the frame's end is refused, never cut short; and a read
// that failed is kept, so the picture answers it without a second read.
func TestAFrameDrawnOverItsValuesIsReadOnce(t *testing.T) {
	frame := bytes.Repeat([]byte{1, 2, 3, 4}, 1<<10)
	reads := 0
	f := &oneFrame{index: -1, read: func(int) ([]byte, error) {
		reads++
		return frame, nil
	}}
	band := make([]byte, 256)
	for off := int64(0); off < int64(len(frame)); off += int64(len(band)) {
		if err := f.ReadFrameBytes(0, off, band); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(band, frame[off:off+int64(len(band))]) {
			t.Fatalf("the band at %d is not the frame's", off)
		}
	}
	if whole, err := f.ReadFrame(0); err != nil || !bytes.Equal(whole, frame) {
		t.Fatalf("the whole frame: %v", err)
	}
	if reads != 1 {
		t.Errorf("the frame was read %d times for 16 bands and the picture, want once", reads)
	}
	if err := f.ReadFrameBytes(0, int64(len(frame))-10, band); err == nil {
		t.Error("a part past the frame's end was given")
	}
	damaged := errors.New("the stored frame does not match its checksum")
	bad := &oneFrame{index: -1, read: func(int) ([]byte, error) { return nil, damaged }}
	if err := bad.ReadFrameBytes(0, 0, band); !errors.Is(err, damaged) || !errors.Is(bad.failed, damaged) {
		t.Errorf("a failed read: %v, kept %v; want the read's error, kept", err, bad.failed)
	}
}
