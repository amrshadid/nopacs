// SPDX-License-Identifier: Apache-2.0

package correct

import (
	"bytes"
	"crypto/sha256"
	"io"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/manifest"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/tenantkey"
)

// TestAReplaceWritesTheManifestFromTheCatalog guards the manifest a
// correction seals: a series' manifest edited on the storage by anyone who
// can write there (an entry naming other bytes, its seal dropped) is not
// carried into the manifest a replace writes and seals, which would make a
// rebuild take the edit as the archive's. The manifest written lists every
// other instance as the catalog holds it, sealed beside the metadata file
// the replace wrote.
func TestAReplaceWritesTheManifestFromTheCatalog(t *testing.T) {
	r := newRig(t, false)
	r.archive(studyFiles[:7]...)
	e := r.engine()
	s := r.seriesWith(2)
	path := pathOf(s)
	held := r.held(path)
	in, other := held[0], held[1]
	mk, err := layout.ManifestKey(path)
	if err != nil {
		t.Fatal(err)
	}
	m, err := manifest.Decode(bytes.NewReader(readKey(t, r.storage, mk)))
	if err != nil {
		t.Fatal(err)
	}
	forged := strings.Repeat("f", 64)
	for i := range m.Files {
		if m.Files[i].SOPInstanceUID == other.SOPInstanceUID {
			m.Files[i].SHA256 = forged
		}
	}
	edited, err := manifest.Encode(manifest.Manifest{Files: m.Files})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.storage.Put(r.ctx, mk, bytes.NewReader(edited)); err != nil {
		t.Fatal(err)
	}

	old := readKey(t, r.storage, in.Key)
	corrected := append(append([]byte(nil), old...), 0)
	q := r.holdDifferent(s, in, corrected)
	c, err := e.Replace(r.ctx, ReplaceRequest{Quarantine: q, Storage: "main", Path: path, UID: in.SOPInstanceUID,
		Open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(corrected)), nil }, Line: r.lineFor(path, in.SOPInstanceUID),
		Reason: "corrected re-send", Audit: r.audit()})
	if err != nil {
		t.Fatalf("Replace = %v, %v", c.State, err)
	}
	written, err := manifest.Decode(bytes.NewReader(readKey(t, r.storage, mk)))
	if err != nil {
		t.Fatal(err)
	}
	key, err := tenantkey.Manifest(r.ctx, r.p, r.keys, rigTenantID)
	if err != nil {
		t.Fatal(err)
	}
	sk, err := layout.MetadataKey(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := record.VerifyManifest(written, rigTenantID, key, sha256.Sum256(readKey(t, r.storage, sk))); err != nil {
		t.Fatalf("the manifest the replace wrote is not sealed beside its metadata file: %v", err)
	}
	var listed bool
	for _, f := range written.Files {
		if f.SOPInstanceUID == other.SOPInstanceUID {
			listed = true
			if f.SHA256 != other.ArchivedSHA256.String() {
				t.Errorf("the replace sealed the other instance with SHA-256 %s, the catalog holds %s", f.SHA256, other.ArchivedSHA256)
			}
		}
	}
	if !listed {
		t.Error("the manifest the replace wrote does not list the other instance")
	}
}
