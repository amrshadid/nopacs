// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"encoding/binary"
	"errors"
	"testing"

	"github.com/amrshadid/go-dicom/dataset"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/deid/profile"
)

// overlayBit is where the test's overlay is embedded: above the 12 bits
// stored, inside the 16 allocated.
const overlayBit = 12

// overlaid returns a native 16-bit CT of 8 by 10, 12 bits stored, whose
// samples are 1 to 4000 with bit 12 set in every third sample: an overlay
// embedded in the pixels, described by group 6000 with no Overlay Data
// (PS3.5 8.1.2, retired).
func overlaid(t testing.TB) *dataset.Dataset { return overlaidAt(t, 11, overlayBit) }

// overlaidAt is overlaid with the image's High Bit and the overlay's bit
// given, and the elements extra added: the image's 12 bits end at high, and
// bit position is set in every third sample.
func overlaidAt(t testing.TB, high, position uint16, extra ...el) *dataset.Dataset {
	t.Helper()
	const rows, cols = 8, 10
	px := make([]byte, 0, rows*cols*2)
	for i := range rows * cols {
		v := uint16(1+i*50%4000) << (high - 11)
		if i%3 == 0 {
			v |= 1 << position
		}
		px = binary.LittleEndian.AppendUint16(px, v)
	}
	els := []el{
		{0x00080016, "UI", "1.2.840.10008.5.1.4.1.1.2"}, {0x00080018, "UI", "1.2.3.4.5.6"}, {0x00080060, "CS", "CT"},
		{0x00100020, "LO", "PID-4711"}, {0x0020000D, "UI", "1.2.3.4.5"}, {0x0020000E, "UI", "1.2.3.4.5.1"},
		{0x00280002, "US", us(1)}, {0x00280004, "CS", "MONOCHROME2"},
		{0x00280010, "US", us(rows)}, {0x00280011, "US", us(cols)},
		{0x00280100, "US", us(16)}, {0x00280101, "US", us(12)}, {0x00280102, "US", us(high)}, {0x00280103, "US", us(0)},
		{0x00280301, "CS", "NO"},
		{0x60000010, "US", us(rows)}, {0x60000011, "US", us(cols)}, {0x60000040, "CS", "G"},
		{0x60000050, "SS", append(us(1), us(1)...)},
		{0x60000100, "US", us(16)}, {0x60000102, "US", us(position)},
		{0x7FE00010, "OW", px},
	}
	ds := build(t, append(els, extra...)...)
	ds.SetTransferSyntaxUID("1.2.840.10008.1.2.1")
	return ds
}

// samples returns the 16-bit samples of a Part 10 file's Pixel Data.
func samples(t testing.TB, file []byte) []uint16 {
	t.Helper()
	b := pixels(t, readFile(t, file))
	out := make([]uint16, len(b)/2)
	for i := range out {
		out[i] = binary.LittleEndian.Uint16(b[2*i:])
	}
	return out
}

// TestAnEmbeddedOverlayIsClearedWithItsData guards that an overlay held in
// the unused high bits of native pixels follows the profile's decision for
// its group's Overlay Data: the basic profile removes Overlay Data, so the
// bit is cleared in every sample of the file written, the 12 bits of the
// image are as received, and the record says so; a profile that keeps
// Overlay Data keeps the bit; one that holds it holds the file. Without
// this the basic profile finds no Overlay Data to remove and the text the
// overlay drew stays in the archived pixels.
func TestAnEmbeddedOverlayIsClearedWithItsData(t *testing.T) {
	before := samples(t, writeFile(t, overlaid(t)))

	ds := overlaid(t)
	rec := apply(t, pixelEngine(t, nil), ds)
	if rec.Pixels == nil || len(rec.Pixels.OverlayBits) != 1 || rec.Pixels.OverlayBits[0] != overlayBit {
		t.Fatalf("pixel work %+v, want bit %d cleared", rec.Pixels, overlayBit)
	}
	if got := rec.Pixels.OverlaysCleared; len(got) != 1 || got[0] != (OverlayCleared{Group: 0x6000, Bit: overlayBit}) {
		t.Errorf("overlays cleared %+v, want group 6000 at bit %d", got, overlayBit)
	}
	after := samples(t, writeFile(t, ds))
	for i, v := range after {
		if v&(1<<overlayBit) != 0 {
			t.Fatalf("sample %d is %#x: the overlay's bit is still set", i, v)
		}
		if v != before[i]&^(1<<overlayBit) {
			t.Fatalf("sample %d is %#x, want %#x: the image's own bits changed", i, v, before[i]&^(1<<overlayBit))
		}
	}
	found := false
	for _, e := range rec.Entries {
		if e.Tag == tagPixelData && e.Action == "clean" && e.Changed {
			found = true
		}
	}
	if !found {
		t.Errorf("the record has no entry for the cleared bit: %+v", rec.Entries)
	}

	keep := newDocEngine(t, testKeys, Options{}, &v1.ProfileDocument{
		Bases: []string{profile.AnnexE("basic")},
		Rules: []*v1.ProfileRule{rule("keep-overlays", pathSel("60003000"), aKeep)},
	})
	ds = overlaid(t)
	if rec := apply(t, keep, ds); rec.Pixels != nil && len(rec.Pixels.OverlayBits) != 0 {
		t.Fatalf("a profile that keeps Overlay Data cleared bits %v", rec.Pixels.OverlayBits)
	}
	if got := samples(t, writeFile(t, ds)); got[0] != before[0] || got[0]&(1<<overlayBit) == 0 {
		t.Fatalf("a profile that keeps Overlay Data changed the overlay's bit: %#x, want %#x", got[0], before[0])
	}

	hold := newDocEngine(t, testKeys, Options{}, &v1.ProfileDocument{
		Bases: []string{profile.AnnexE("basic")},
		Rules: []*v1.ProfileRule{rule("hold-overlays", pathSel("60003000"), aQuarantine)},
	})
	_, err := hold.Apply(context.Background(), overlaid(t), Reception{})
	var f *Failure
	if !errors.As(err, &f) || f.Cause != CauseRuleQuarantine {
		t.Fatalf("a profile that holds Overlay Data: %v, want the file held by its rule", err)
	}
}

// TestAFillAlsoClearsAnEmbeddedOverlay guards that a pixel rule's fill and
// an embedded overlay's clearing both reach the file: the rectangle is
// black and every sample outside it has the overlay's bit cleared.
func TestAFillAlsoClearsAnEmbeddedOverlay(t *testing.T) {
	en := pixelEngine(t, nil, redactRule("top", "CT", &v1.PixelRectangle{X: 0, Y: 0, Width: 10, Height: 2}))
	before := samples(t, writeFile(t, overlaid(t)))
	ds := overlaid(t)
	rec := apply(t, en, ds)
	if rec.Pixels == nil || len(rec.Pixels.Regions) != 1 || len(rec.Pixels.OverlayBits) != 1 {
		t.Fatalf("pixel work %+v, want one rectangle and one bit", rec.Pixels)
	}
	after := samples(t, writeFile(t, ds))
	for i, v := range after {
		want := before[i] &^ (1 << overlayBit)
		if i < 2*10 {
			want = 0
		}
		if v != want {
			t.Fatalf("sample %d is %#x, want %#x", i, v, want)
		}
	}
}

// TestEveryEmbeddedLayoutIsJudgedByItsStoredBits guards the edges of
// which bit is an overlay's: an empty Overlay Data does not make the bit
// the image's (a renderer still draws the overlay from the bit); with High
// Bit 15 the unused bits are the low ones, so an overlay at bit 0 is
// cleared and one at bit 12, which is the image's, leaves every sample as
// received; two groups at one bit clear it once.
func TestEveryEmbeddedLayoutIsJudgedByItsStoredBits(t *testing.T) {
	en := pixelEngine(t, nil)
	cases := []struct {
		name           string
		high, position uint16
		extra          []el
		cleared        bool
	}{
		{"empty overlay data", 11, overlayBit, []el{{0x60003000, "OW", []byte{}}}, true},
		{"high bit 15, overlay below", 15, 0, nil, true},
		{"high bit 15, bit inside the image", 15, 12, nil, false},
		{"two groups at one bit", 11, overlayBit, []el{{0x60020100, "US", us(16)}, {0x60020102, "US", us(overlayBit)}}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			before := samples(t, writeFile(t, overlaidAt(t, c.high, c.position, c.extra...)))
			ds := overlaidAt(t, c.high, c.position, c.extra...)
			rec := apply(t, en, ds)
			after := samples(t, writeFile(t, ds))
			var got []int
			if rec.Pixels != nil {
				got = rec.Pixels.OverlayBits
			}
			if !c.cleared {
				if len(got) != 0 {
					t.Fatalf("bits %v cleared, want none: bit %d is the image's", got, c.position)
				}
				for i := range after {
					if after[i] != before[i] {
						t.Fatalf("sample %d is %#x, want %#x as received", i, after[i], before[i])
					}
				}
				return
			}
			if len(got) != 1 || got[0] != int(c.position) {
				t.Fatalf("bits %v cleared, want [%d]", got, c.position)
			}
			for i := range after {
				if want := before[i] &^ (1 << c.position); after[i] != want {
					t.Fatalf("sample %d is %#x, want %#x", i, after[i], want)
				}
			}
		})
	}
}
