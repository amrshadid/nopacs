// SPDX-License-Identifier: Apache-2.0

package frames

import (
	"bytes"
	"context"
	"crypto/sha256"
	"testing"

	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/manifest"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// resealTenant is the tenant the sealed series of these tests belong to.
const resealTenant = "tenant-reseal"

// sealSeries seals series A's manifest beside its metadata file as the
// storage holds it now, puts it, and answers its bytes.
func (a *archive) sealSeries(key []byte) []byte {
	a.t.Helper()
	mk, _ := layout.ManifestKey(seriesA)
	side, _, _ := a.sidecarOf(seriesA)
	var m manifest.Manifest
	for _, f := range filesA {
		k, _ := layout.InstanceKey(seriesA, f.uid)
		data := testdata(a.t, f.name)
		sum := sha256.Sum256(data)
		m.Files = append(m.Files, manifest.File{Key: k, Length: int64(len(data)), Size: int64(len(data)), SHA256: tenant.SHA256(sum).String(),
			SOPInstanceUID: f.uid})
	}
	b, err := record.SealManifest(m, resealTenant, key, sha256.Sum256(side))
	if err != nil {
		a.t.Fatal(err)
	}
	if _, err := a.store.Store.Put(a.ctx, mk, bytes.NewReader(b)); err != nil {
		a.t.Fatal(err)
	}
	return b
}

// TestPassReseals guards the pass over a series whose manifest is sealed
// beside its metadata file: when the catalog names that manifest, the file
// is given its tables and the manifest sealed again beside the new file,
// the catalog moved to it; when the catalog names another manifest (the
// storage rolled back to an older pair, each sealed beside the other), the
// pass rewrites nothing and seals nothing, so the older pair is not made
// the archive's again.
func TestPassReseals(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 32)
	for name, rolledBack := range map[string]bool{"the catalog names the manifest": false, "the catalog names a newer manifest": true} {
		t.Run(name, func(t *testing.T) {
			a := newArchive(t)
			a.series(seriesA, true, filesA...)
			sealed := a.sealSeries(key)
			want := tenant.SHA256(sha256.Sum256(sealed))
			if rolledBack {
				want = tenant.SHA256{9}
			}
			a.cat.seriesList[0].ManifestSHA256 = want
			before, _, _ := a.sidecarOf(seriesA)
			cfg := a.config()
			cfg.Sealer = &Sealer{TenantID: resealTenant, Key: func(context.Context) ([]byte, error) { return key, nil }}
			if _, err := Run(a.ctx, cfg); err != nil {
				t.Fatal(err)
			}
			after, version, _ := a.sidecarOf(seriesA)
			mk, _ := layout.ManifestKey(seriesA)
			rc, err := a.store.Store.Read(a.ctx, mk, 0, -1)
			if err != nil {
				t.Fatal(err)
			}
			var raw bytes.Buffer
			if _, err := raw.ReadFrom(rc); err != nil {
				t.Fatal(err)
			}
			_ = rc.Close()
			if rolledBack {
				if !bytes.Equal(before, after) || !bytes.Equal(raw.Bytes(), sealed) || len(a.cat.resealed) != 0 {
					t.Fatalf("the pass rewrote a series whose manifest the catalog does not name (version %d, resealed %v)", version, a.cat.resealed)
				}
				return
			}
			if bytes.Equal(before, after) {
				t.Fatal("the pass left a sealed series of the older version as it was")
			}
			m, err := manifest.Decode(bytes.NewReader(raw.Bytes()))
			if err != nil {
				t.Fatal(err)
			}
			if err := record.VerifyManifest(m, resealTenant, key, sha256.Sum256(after)); err != nil {
				t.Fatalf("the manifest is not sealed beside the rewritten file: %v", err)
			}
			if got := a.cat.seriesList[0].ManifestSHA256; got != tenant.SHA256(sha256.Sum256(raw.Bytes())) {
				t.Error("the catalog does not name the manifest sealed again")
			}
		})
	}
}
