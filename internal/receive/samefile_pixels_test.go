// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"bytes"
	"crypto/sha256"
	"testing"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// The bytes a test looks for to find where to change a file: the tag of
// Data Set Trailing Padding (FFFC,FFFC), which follows MR_small's native
// Pixel Data, and the Sequence Delimitation Item (FFFE,E0DD), which closes
// MR_small_RLE's encapsulated Pixel Data (PS3.5 7.5, A.4).
var (
	paddingTag   = []byte{0xFC, 0xFF, 0xFC, 0xFF}
	delimiterTag = []byte{0xFE, 0xFF, 0xDD, 0xE0}
)

// changedAt returns a copy of b with one byte changed: the byte at the
// offset at returns, given where mark last occurs in b.
func changedAt(t *testing.T, b, mark []byte, at func(markAt int) int) []byte {
	t.Helper()
	i := bytes.LastIndex(b, mark)
	if i < 0 {
		t.Fatalf("the file holds no % X", mark)
	}
	out := bytes.Clone(b)
	out[at(i)] ^= 0x5A
	return out
}

// TestAChangedPixelIsNeverADuplicate guards the comparison of a file sent
// again against the worst answer it can give: a copy with one byte
// changed (in native Pixel Data at its last byte and in its middle, in an
// encapsulated fragment at its last byte and in its middle, in a byte of
// the encapsulation no decoder reads, and in Data Set Trailing Padding
// both files hold) is held as a different file, never
// counted duplicate, whether the copy came in the transfer syntax of the
// instance archived or in another.
func TestAChangedPixelIsNeverADuplicate(t *testing.T) {
	mr, rle := corpus(t, "MR_small.dcm"), corpus(t, "MR_small_RLE.dcm")
	lastNative := changedAt(t, mr, paddingTag, func(i int) int { return i - 1 })
	middleNative := changedAt(t, mr, paddingTag, func(i int) int { return i - 4096 })
	lastFragment := changedAt(t, rle, delimiterTag, func(i int) int { return i - 1 })
	middleFragment := changedAt(t, rle, delimiterTag, func(i int) int { return i - 3000 })
	padding := changedAt(t, mr, paddingTag, func(i int) int { return len(mr) - 7 })
	// Bytes of the encapsulation that change no sample decoded: an unused
	// segment offset of the RLE header (PS3.5 G.5) and a byte of the
	// JPEG-LS marker segments; a decoder alone would find them the same.
	rleHeader := changedAt(t, rle, delimiterTag, func(i int) int { return i - 6090 })
	jls := corpus(t, "MR_small_jpeg_ls_lossless.dcm")
	jlsHeader := changedAt(t, jls, delimiterTag, func(i int) int { return i - 4391 })
	for _, c := range []struct {
		name           string
		archived, sent []byte
	}{
		{"the last byte of native pixel data", mr, lastNative},
		{"a byte in the middle of native pixel data", mr, middleNative},
		{"the last byte of native pixel data, sent as RLE is archived", rle, lastNative},
		{"the last byte of an encapsulated fragment", rle, lastFragment},
		{"a byte in the middle of an encapsulated fragment", rle, middleFragment},
		{"a byte in the middle of an encapsulated fragment, the native file archived", mr, middleFragment},
		{"a byte of the trailing padding both files hold", mr, padding},
		{"an unused offset of the RLE header", rle, rleHeader},
		{"a byte of the JPEG-LS marker segments", jls, jlsHeader},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, envOptions{})
			e.sendBytes(c.archived, Received)
			e.settle(1)
			e.sendBytes(c.sent, Received)
			rs := e.settle(2)
			var dup int64
			for _, r := range rs {
				dup += r.Counts.FilesDuplicate
			}
			held := e.held()
			if dup != 0 || len(held) != 1 || held[0].Reason != tenant.QuarantineDifferentFile || held[0].SHA256 != tenant.SHA256(sha256.Sum256(c.sent)) {
				t.Fatalf("%d counted duplicate, held %+v; want the changed copy held as a different file", dup, held)
			}
		})
	}
}
