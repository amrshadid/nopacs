// SPDX-License-Identifier: Apache-2.0

package scrub

import (
	"bytes"
	"io"
	"slices"
	"testing"

	"github.com/amrshadid/nopacs/internal/core/layout"
)

// TestScrubChecksThePrimarysMetadataFileWhole guards the check of the
// primary's metadata file against the checksum the catalog keeps of it: a
// file whose lines still agree with the catalog's rows by key, size and
// checksum, but with another byte changed that a read trusts (the checksum of an
// instance's first frame), is found disagreeing on the file's key;
// once the file is the one written again, a scrub clears the finding.
func TestScrubChecksThePrimarysMetadataFileWhole(t *testing.T) {
	r := newCorrRig(t)
	r.scrubClean("before the file is changed")
	s := r.seriesList()[0]
	if sc, err := r.p.CatalogSeries(r.ctx, pathOf(s)); err != nil || sc.SidecarSHA256.IsZero() {
		t.Fatalf("the catalog keeps no checksum of the series' metadata file: %+v, %v", sc, err)
	}
	sk, _ := layout.MetadataKey(pathOf(s))
	rc, err := r.store.Read(r.ctx, sk, 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	written, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil {
		t.Fatal(err)
	}
	at := bytes.Index(written, []byte(`"frame_sha256":["`))
	if at < 0 {
		t.Fatalf("the metadata file holds no frame checksum: %s", written)
	}
	at += len(`"frame_sha256":["`)
	changed := slices.Clone(written)
	changed[at] = map[bool]byte{true: '2', false: '1'}[changed[at] == '1']
	if _, err := r.store.Put(r.ctx, sk, bytes.NewReader(changed)); err != nil {
		t.Fatal(err)
	}
	r.scrubNow()
	if got := r.findings(false); !slices.Equal(got, []string{"disagreeing " + sk}) {
		t.Errorf("the scrub holds %v, want the metadata file disagreeing", got)
	}
	if _, err := r.store.Put(r.ctx, sk, bytes.NewReader(written)); err != nil {
		t.Fatal(err)
	}
	r.scrubClean("once the file is the one written again")
}
