// SPDX-License-Identifier: Apache-2.0

package api

import (
	"bytes"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/dicomweb"
	"github.com/amrshadid/nopacs/internal/fault"
)

// TestAFrameTheDecoderCannotReadIsNotDataLoss guards what a frame whose
// stored bytes were read whole, but which the library's decoder cannot
// turn into samples (a progressive JPEG frame, which the decoder refuses
// by its marker, for one), is answered: 406 with a message that says the bytes are whole
// and points to the frames as stored, logged at WARN with the transfer
// syntax and never at ERROR; while a failure to read the stored bytes
// (a checksum that does not match) stays data loss.
func TestAFrameTheDecoderCannotReadIsNotDataLoss(t *testing.T) {
	t.Parallel()
	var logged bytes.Buffer
	x := &webRequest{c: &core{log: slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug}))}}
	src := &pixelSource{x: x, frames: storedFrames{transferSyntax: "1.2.840.10008.1.2.4.51"}}
	err := pixelFailure(src, errors.New("jpeg: unsupported precision"))
	var perr *dicomweb.Error
	if !errors.As(err, &perr) || perr.Status != http.StatusNotAcceptable || !strings.Contains(perr.Message, "retrieve the instance or its frames as stored") {
		t.Fatalf("a frame the decoder cannot read: %v, want 406 pointing to the frames as stored", err)
	}
	if fault.KindOf(err) == fault.DataLoss {
		t.Error("a frame the decoder cannot read is data loss")
	}
	if line := logged.String(); !strings.Contains(line, "level=WARN") || !strings.Contains(line, "transfer_syntax=1.2.840.10008.1.2.4.51") ||
		strings.Contains(line, "unsupported precision") {
		t.Errorf("logged %q, want one WARN line naming the transfer syntax and not the decoder's text", line)
	}
	src.readErr = fault.New(fault.DataLoss, messageBadSidecar)
	if err := pixelFailure(src, errors.New("jpeg: short data")); fault.KindOf(err) != fault.DataLoss {
		t.Errorf("a frame whose stored bytes do not match: %v, want data loss", err)
	}
}

// TestPictureBudgetRefusesPastEachBound guards the bounds of the work one
// request for pictures or decoded frames makes, which a header that lies
// about an image's size, or a request for every frame of a large
// instance, would otherwise turn into gigabytes of samples: a frame past
// MaxDecodedFrame decoded, more than MaxPictureFrames frames, and more
// than MaxPictureBytes of samples in all are each refused with 413, and
// what stays within them is counted and allowed.
func TestPictureBudgetRefusesPastEachBound(t *testing.T) {
	t.Parallel()
	small := &pixelSource{frameBytes: 512 * 512 * 2}
	var b pictureBudget
	if err := b.add(small, MaxPictureFrames); err != nil {
		t.Fatalf("%d frames of a 512x512 CT: %v", MaxPictureFrames, err)
	}
	if err := b.add(small, 1); err == nil || err.Status != http.StatusRequestEntityTooLarge {
		t.Errorf("frame %d: %v, want 413", MaxPictureFrames+1, err)
	}
	lying := &pixelSource{frameBytes: 65535 * 65535 * 3 * 2}
	if err := (&pictureBudget{}).add(lying, 1); err == nil || err.Status != http.StatusRequestEntityTooLarge {
		t.Errorf("one frame of 65535x65535 RGB at 16 bits: %v, want 413", err)
	}
	if err := (&pictureBudget{}).add(&pixelSource{frameBytes: MaxDecodedFrame + 1}, 1); err == nil || err.Status != http.StatusRequestEntityTooLarge {
		t.Errorf("one frame of %d bytes: %v, want 413", MaxDecodedFrame+1, err)
	}
	if err := (&pictureBudget{}).add(&pixelSource{frameBytes: MaxDecodedFrame}, 1); err != nil {
		t.Errorf("one frame of exactly %d bytes: %v", MaxDecodedFrame, err)
	}
	large := &pixelSource{frameBytes: 64 << 20}
	if err := (&pictureBudget{}).add(large, MaxPictureBytes/(64<<20)); err != nil {
		t.Errorf("%d frames of 64 MiB: %v", MaxPictureBytes/(64<<20), err)
	}
	if err := (&pictureBudget{}).add(large, MaxPictureBytes/(64<<20)+1); err == nil || err.Status != http.StatusRequestEntityTooLarge {
		t.Errorf("past %d bytes of samples: %v, want 413", MaxPictureBytes, err)
	}
}
