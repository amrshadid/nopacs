// SPDX-License-Identifier: Apache-2.0

package rebuild

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/receive/sidecar"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// bigFile is a storage of one object, a long header followed by nothing, that
// says it is size bytes long: a multi-frame file whose pixels are read by no
// one here.
type bigFile struct {
	Storage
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

// TestLongInstancesAreChargedByTheirHeaders guards the instance rows of
// instances whose files are far larger than the bound on a series' header
// reads (a 300 MiB multi-frame file with a 1.3 MB header): each is charged by
// the header bytes it gave, not by its size, so every instance of the series
// has its row from its header.
func TestLongInstancesAreChargedByTheirHeaders(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(corpusDir, "MR_small.dcm"))
	if err != nil {
		t.Fatal(err)
	}
	head := testkit.LongHeader(t, b, 6000)
	// The pixel data element says it holds the rest of a 300 MiB file.
	const size = 300 << 20
	at := bytes.LastIndex(head, []byte{0xE0, 0x7F, 0x10, 0x00, 'O', 'W', 0, 0})
	if at < 0 {
		t.Fatal("no pixel data in the file")
	}
	binary.LittleEndian.PutUint32(head[at+8:], uint32(size-at-12)) // #nosec G115 -- the file's size, well inside 32 bits.
	head = head[:at+12]
	st := bigFile{head: head, size: size}
	instances := make([]tenant.RebuiltInstance, 2)
	omitted := []omittedLine{{at: 0, line: sidecar.Instance{Key: "a", Size: st.size}}, {at: 1, line: sidecar.Instance{Key: "b", Size: st.size}}}
	if err := longInstances(t.Context(), st, instances, omitted, 0); err != nil {
		t.Fatal(err)
	}
	for i, in := range instances {
		if len(in.Search.Cells) == 0 {
			t.Errorf("instance %d has no values, want those of its header", i)
		}
	}
}
