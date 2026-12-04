// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"bytes"
	"context"
	"encoding/binary"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestAFileIdentifiedFromAPrefixWithALongTextValueIsHeld guards what a
// stream source (STOW-RS) hands the pipeline for a file whose header holds a
// text value longer than the prefix read to identify it (a private UT of
// 1.5 MiB after the UIDs, before the pixel data): the UIDs the prefix gave,
// and every byte. The file is held as header_too_large with its bytes kept,
// as the same file received over DIMSE is, not refused.
func TestAFileIdentifiedFromAPrefixWithALongTextValueIsHeld(t *testing.T) {
	e := newEnv(t, envOptions{headerLimit: func(context.Context) (int64, error) { return 1 << 20, nil }})
	b := corpus(t, "MR_small.dcm")
	h, err := header.Read(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	// UT, explicit VR little endian, with a four-byte length (PS3.5 7.1.2).
	el := []byte{0x29, 0x00, 0x00, 0x10, 'U', 'T', 0, 0, 0, 0, 0, 0}
	binary.LittleEndian.PutUint32(el[8:], 3<<19) // #nosec G115 -- a test's size.
	file := append(append([]byte{}, b[:h.PixelData.Offset]...), el...)
	file = append(file, bytes.Repeat([]byte{' '}, 3<<19)...)
	file = append(file, b[h.PixelData.Offset:]...)

	id, err := header.Identify(file[:1<<20], false)
	if err != nil || !id.Complete {
		t.Fatalf("identify: %+v, %v", id, err)
	}
	out := e.p.Accept(e.ctx, Arrival{Receiver: "dimse", Body: bytes.NewReader(file),
		SOPClassUID: id.SOPClassUID, SOPInstanceUID: id.SOPInstanceUID, TransferSyntaxUID: id.TransferSyntaxUID,
		StudyUID: id.StudyUID, SeriesUID: id.SeriesUID,
		Caller: tenant.Caller{CallingAETitle: "SCANNER", Address: "192.0.2.7:40000"}})
	if out.Status != Received {
		t.Fatalf("outcome %v (%s), want received", out.Status, out.Reason)
	}
	e.waitFor("the hold", time.Second, func() bool { return len(e.held()) == 1 && e.p.batch.idle() })
	q := e.held()[0]
	if q.Reason != tenant.QuarantineHeaderTooLarge || !q.ContentKept || q.Details["limit"] != "1048576" || q.Incoming == "" {
		t.Fatalf("held %+v, want header_too_large with its bytes kept and the limit", q)
	}
	if ok, _ := e.p.area.Exists(q.Incoming); !ok {
		t.Fatal("the bytes of a header too large are not kept")
	}
}
