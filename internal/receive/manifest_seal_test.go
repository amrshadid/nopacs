// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"bytes"
	"context"
	"crypto/sha256"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/manifest"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/registry"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/tenantkey"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// TestArchivedManifestIsSealed guards the seal of every series' manifest the
// archive step writes: a rebuild from the storages alone (the database
// lost, or a restore's) takes a series only when its manifest verifies for
// the tenant under its manifest key, so each manifest a reception
// writes verifies so, for that tenant alone and beside its metadata file, and the catalog's digest of it
// is that of the sealed bytes.
func TestArchivedManifestIsSealed(t *testing.T) {
	keys := testkit.InstallationKeys(t)
	e := newEnv(t, envOptions{keys: keys})
	key, err := tenantkey.Manifest(e.ctx, e.store, keys, sealTenant)
	if err != nil {
		t.Fatal(err)
	}
	e.send(studyFiles...)
	rs := e.settle(1)
	for _, r := range rs {
		if !done(r) {
			t.Fatalf("reception %+v", r)
		}
		seriesList, _, err := e.store.ReceptionSeries(e.ctx, r.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, sc := range seriesList {
			path := label.Path{Patient: r.PatientLabel, Study: r.StudyLabel, Series: sc.Label}
			mk, _ := layout.ManifestKey(path)
			raw := readObject(t, e.storage, mk)
			m, err := manifest.Decode(bytes.NewReader(raw))
			if err != nil {
				t.Fatal(err)
			}
			sk, _ := layout.MetadataKey(path)
			meta := sha256.Sum256(readObject(t, e.storage, sk))
			if err := record.VerifyManifest(m, sealTenant, key, meta); err != nil {
				t.Errorf("series %s: the archived manifest does not verify for the tenant beside its metadata file: %v", sc.Label, err)
			}
			if err := record.VerifyManifest(m, "T0000000000000000000000000000002", key, meta); err == nil {
				t.Errorf("series %s: the manifest verifies for another tenant", sc.Label)
			}
			if err := record.VerifyManifest(m, sealTenant, key, record.NoMetadata); err == nil {
				t.Errorf("series %s: the manifest verifies beside no metadata file", sc.Label)
			}
			cs, err := e.store.CatalogSeries(e.ctx, path)
			if err != nil {
				t.Fatal(err)
			}
			if cs.ManifestSHA256 != sha256.Sum256(raw) {
				t.Errorf("series %s: the catalog's manifest digest is not that of the sealed bytes", sc.Label)
			}
		}
	}
}

// keepUIDKey gives the tenant whose id is tenantID, in its database st, a
// UID key sealed under keys as the registry keeps one
// (registry.SecretContext): the key a manifest's seal is derived from
// (tenantkey.Manifest).
func keepUIDKey(t testing.TB, st tenant.Pipeline, keys record.Keyring, tenantID string) {
	t.Helper()
	sealer, ok := keys.(*secret.Keys)
	if !ok {
		t.Fatal("the keys cannot seal a tenant's UID key")
	}
	sealed, err := sealer.Seal(registry.SecretContext(tenantID, tenant.SecretUID), bytes.Repeat([]byte{0x42}, 32))
	if err != nil {
		t.Fatal(err)
	}
	ks, ok := st.(tenant.Secrets)
	if !ok {
		t.Fatal("the tenant's database keeps no secrets")
	}
	if _, err := ks.KeepTenantSecret(context.Background(), tenant.SecretUID, sealed, time.Now()); err != nil {
		t.Fatal(err)
	}
}
