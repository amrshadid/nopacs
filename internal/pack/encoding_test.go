// SPDX-License-Identifier: Apache-2.0

package pack

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"strings"
	"testing"
)

// TestEncodingIsPinned guards EncodingVersion: the bytes of a small fixed
// archive in each format are pinned by their digest, so a change to what
// either container writes around its members (a header field, the padding,
// an end record, a ZIP64 rule) fails here, and the change also moves
// EncodingVersion, which every package's entity tag names, before a client
// resuming a download could join bytes of two encodings. The members cover
// a short ASCII path, a path past ustar's 100 bytes, a non-ASCII path, an
// empty member and contents of odd length.
func TestEncodingIsPinned(t *testing.T) {
	t.Parallel()
	members := []Member{
		BytesMember("pkg/a.dcm", []byte("the first member")),
		BytesMember("pkg/"+strings.Repeat("long-folder/", 9)+"b.dcm", []byte(strings.Repeat("x", 513))),
		BytesMember("pkg/Müller/c.dcm", []byte("é")),
		BytesMember("pkg/empty", nil),
	}
	want := map[Format]string{
		Tar: "71f0ddda31b89ac3353f3c3924e3194efc2c4e73e050b6f91c33113163ccdfe5",
		Zip: "04b98a265b1b25deafc29cc06dad5684eb79adf618abc49791ffe16c96e6e312",
	}
	for _, f := range []Format{Tar, Zip} {
		c, err := NewContainer(f, members, testTime)
		if err != nil {
			t.Fatal(err)
		}
		h := sha256.New()
		if _, err := io.Copy(h, c.NewReader(context.Background())); err != nil {
			t.Fatal(err)
		}
		if got := hex.EncodeToString(h.Sum(nil)); got != want[f] {
			t.Errorf("format %v: the archive's SHA-256 is %s, want %s: what the container writes changed; if that is meant, raise EncodingVersion (version %d now) and pin the new digest",
				f, got, want[f], EncodingVersion)
		}
	}
}

// TestMemBytesCountsWhatTheLayoutKeeps guards the estimate a cache of
// layouts bounds itself by: content held in memory (a computed file) counts
// whole, a member read from elsewhere counts only its entry and path, and
// more members cost more.
func TestMemBytesCountsWhatTheLayoutKeeps(t *testing.T) {
	t.Parallel()
	read := (&testFile{path: "pkg/a.dcm", size: 1 << 20, seed: 1}).member()
	small, err := NewContainer(Tar, []Member{read}, testTime)
	if err != nil {
		t.Fatal(err)
	}
	if n := small.MemBytes(); n <= 0 || n >= 1<<20 {
		t.Errorf("a layout of one member read from a storage: %d bytes, want its entry, not its content", n)
	}
	table := BytesMember("pkg/metadata.csv", make([]byte, 3<<20))
	withTable, err := NewContainer(Tar, []Member{read, table}, testTime)
	if err != nil {
		t.Fatal(err)
	}
	if n := withTable.MemBytes(); n < 3<<20 {
		t.Errorf("a layout that holds a 3 MiB computed file: %d bytes, want at least the file", n)
	}
	many := make([]Member, 1000)
	for i := range many {
		many[i] = (&testFile{path: fmt.Sprintf("pkg/%04d.dcm", i), size: 10}).member()
	}
	big, err := NewContainer(Zip, many, testTime)
	if err != nil {
		t.Fatal(err)
	}
	if big.MemBytes() < 1000*small.MemBytes()/4 {
		t.Errorf("a layout of 1000 members: %d bytes, one of a member %d", big.MemBytes(), small.MemBytes())
	}
}
