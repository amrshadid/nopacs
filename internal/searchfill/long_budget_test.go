// SPDX-License-Identifier: Apache-2.0

package searchfill

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/receive/sidecar"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// bigFile is a storage of one object, a long header and nothing after it,
// that says it is size bytes long.
type bigFile struct {
	blob.Store
	head []byte
	size int64
}

// Stat gives the declared size.
func (b bigFile) Stat(context.Context, string) (blob.Info, error) {
	return blob.Info{Size: b.size}, nil
}

// Read serves the header and zeros after it.
func (b bigFile) Read(_ context.Context, _ string, offset, length int64) (io.ReadCloser, error) {
	if length < 0 || offset+length > b.size {
		length = b.size - offset
	}
	out := make([]byte, length)
	if offset < int64(len(b.head)) {
		copy(out, b.head[offset:])
	}
	return io.NopCloser(bytes.NewReader(out)), nil
}

// TestLongInstanceRowsAreChargedByTheirHeaders guards the instance rows of a
// series whose files are far larger than the bound on its header reads (a
// 300 MiB multi-frame file with a 1.3 MB header): each read is charged by the
// header bytes it gave, not by the file's size, so every instance has its row.
func TestLongInstanceRowsAreChargedByTheirHeaders(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "receive", "testdata", "MR_small.dcm"))
	if err != nil {
		t.Fatal(err)
	}
	head := testkit.LongHeader(t, b, 6000)
	const size = 300 << 20
	at := bytes.LastIndex(head, []byte{0xE0, 0x7F, 0x10, 0x00, 'O', 'W', 0, 0})
	if at < 0 {
		t.Fatal("no pixel data in the file")
	}
	binary.LittleEndian.PutUint32(head[at+8:], uint32(size-at-12)) // #nosec G115 -- the file's size, well inside 32 bits.
	st := bigFile{head: head[:at+12], size: size}
	r := &Runner{}
	budget := int64(header.MaxHeader)
	for i := range 2 {
		row, err := r.longInstanceRow(t.Context(), st, sidecar.Instance{Key: "k", Size: size}, &budget)
		if err != nil {
			t.Fatal(err)
		}
		if len(row.Cells) == 0 {
			t.Errorf("instance %d has no values, want those of its header", i)
		}
	}
}
