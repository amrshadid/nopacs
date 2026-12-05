// SPDX-License-Identifier: Apache-2.0

package stow

import (
	"bytes"
	"encoding/binary"
	"net/http"
	"testing"

	"github.com/amrshadid/nopacs/internal/receive/header"
)

// longTextAfterTheUIDs returns MR_small.dcm with a private UT (0029,1000) of
// n bytes put before its pixel data, after its UIDs: a header whose text
// value is longer than the prefix read to identify the part.
func longTextAfterTheUIDs(t *testing.T, n int) []byte {
	t.Helper()
	b := corpus(t, "MR_small.dcm")
	h, err := header.Read(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	// UT, explicit VR little endian, with a four-byte length (PS3.5 7.1.2).
	el := []byte{0x29, 0x00, 0x00, 0x10, 'U', 'T', 0, 0, 0, 0, 0, 0}
	binary.LittleEndian.PutUint32(el[8:], uint32(n)) // #nosec G115 -- a test's size.
	out := append(append([]byte{}, b[:h.PixelData.Offset]...), el...)
	out = append(out, bytes.Repeat([]byte{' '}, n)...)
	return append(out, b[h.PixelData.Offset:]...)
}

// TestServeAPartWithATextValueLongerThanThePrefix guards a part whose header
// holds a text value longer than the prefix read to identify it (a private UT
// of 1.5 MiB after the UIDs, before the pixel data): it is not refused as
// something that cannot be understood but handed to the pipeline, which
// holds a header past its bound, with the UIDs the prefix gave and every
// byte sent, as a C-STORE of the same file is.
func TestServeAPartWithATextValueLongerThanThePrefix(t *testing.T) {
	r := newRig(t, 1<<30, 1<<30, nil)
	file := longTextAfterTheUIDs(t, 3<<19)
	if len(file) <= maxPrefix {
		t.Fatalf("the part of %d bytes is not longer than the prefix of %d", len(file), maxPrefix)
	}
	body, ct := multipartBody(t, dicomParts(file))
	w, res := r.serve("", body, ct)
	if w.Code != http.StatusOK || res.Stored != 1 || res.Refused != 0 {
		t.Fatalf("answer %d %+v: %s", w.Code, res, w.Body)
	}
	got := r.sink.stored()
	if len(got) != 1 || !bytes.Equal(got[0], file) {
		t.Fatalf("the pipeline was handed %d files, want the one sent, byte for byte", len(got))
	}
	mr := corpus(t, "MR_small.dcm")
	class, instance, seriesUID := uidsOf(t, mr)
	h, err := header.Read(bytes.NewReader(mr), int64(len(mr)))
	if err != nil {
		t.Fatal(err)
	}
	studyUID, _ := h.UID(header.StudyUID)
	told := r.sink.told[0]
	if told.SOPClassUID != class || told.SOPInstanceUID != instance || told.SeriesUID != seriesUID ||
		told.StudyUID != studyUID || told.TransferSyntaxUID == "" {
		t.Errorf("the part was told as %+v", told)
	}
}
