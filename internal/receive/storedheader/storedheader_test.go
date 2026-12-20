// SPDX-License-Identifier: Apache-2.0

package storedheader_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"testing"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/blob/dir"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/receive/sidecar"
	"github.com/amrshadid/nopacs/internal/receive/storedheader"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// failing is a storage whose reads fail with err.
type failing struct {
	blob.Store
	err error
}

// Read fails.
func (f failing) Read(context.Context, string, int64, int64) (io.ReadCloser, error) {
	return nil, f.err
}

// TestDataset guards the data set read from an instance's file: it is the
// text the archive makes of the same header, longer than a metadata file's
// line keeps; and a file that will never give it (missing, of another size,
// not DICOM, of a header past the bound, held in a cold tier) is told from
// a storage that does not answer now, which is tried again.
func TestDataset(t *testing.T) {
	ctx := context.Background()
	small, err := os.ReadFile("../testdata/MR_small.dcm")
	if err != nil {
		t.Fatal(err)
	}
	file := testkit.LongHeader(t, small, 6000)
	size := int64(len(file))
	store, err := dir.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	for key, b := range map[string][]byte{"long.dcm": file, "bad.dcm": bytes.Repeat([]byte{1}, len(file))} {
		if _, err := store.Put(ctx, key, bytes.NewReader(b)); err != nil {
			t.Fatal(err)
		}
	}
	h, err := header.Read(bytes.NewReader(file), size)
	if err != nil {
		t.Fatal(err)
	}
	want, err := h.DICOMJSON()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := storedheader.Dataset(ctx, store, "long.dcm", size, 0); err != nil || !bytes.Equal(got, want) || len(got) <= sidecar.MaxDataset {
		t.Fatalf("%d bytes (%v), want the header's %d, past a line's %d", len(got), err, len(want), sidecar.MaxDataset)
	}
	cold := fault.Wrap(fault.Unavailable, blob.ErrNotOnline, "the object is not online")
	for _, c := range []struct {
		name        string
		st          storedheader.Store
		key         string
		size, bound int64
		unreadable  bool
	}{
		{"missing", store, "none.dcm", size, 0, true},
		{"another size", store, "long.dcm", size - 1, 0, true},
		{"not DICOM", store, "bad.dcm", size, 0, true},
		{"past the bound", store, "long.dcm", size, 1 << 20, true},
		{"not online", failing{store, cold}, "long.dcm", size, 0, true},
		{"no answer", failing{store, fault.New(fault.Unavailable, "no answer")}, "long.dcm", size, 0, false},
	} {
		got, err := storedheader.Dataset(ctx, c.st, c.key, c.size, c.bound)
		if err == nil || got != nil || storedheader.Unreadable(err) != c.unreadable {
			t.Errorf("%s: %d bytes, %v, unreadable %v; want an error, unreadable %v", c.name, len(got), err, storedheader.Unreadable(err), c.unreadable)
		}
		if c.name == "not online" && !errors.Is(err, blob.ErrNotOnline) {
			t.Errorf("not online: %v does not say so", err)
		}
	}
}
