// SPDX-License-Identifier: Apache-2.0

package record

import (
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"fmt"

	"github.com/amrshadid/nopacs/internal/core/manifest"
)

// A series' manifest is sealed when the archive commits it: a rebuild
// trusts a manifest to say which instances a series holds and which bytes
// each is, and with no catalog to compare with (the database lost, or a
// restore's) it could not otherwise tell a manifest the archive wrote from
// one changed by anyone who can write to the storage. The seal is
//
//	message = len(tenant) || tenant || len("manifest") || "manifest" || body || metadata
//	mac     = HMAC-SHA-256(the tenant's manifest key, message)
//
// as a correction record's (auth.go), where each len is 4 bytes,
// big-endian, body is the manifest in the one form manifest.Encode writes,
// unsealed, and metadata is the 32-byte SHA-256 of the series' metadata
// file written with it (32 zero bytes for a series with none). The
// metadata file names the series' study, its ids, routing and header
// values, which a rebuild catalogs the series by: bound to the manifest's
// seal, a metadata file changed on the storage leaves the series out of a
// rebuild as a changed manifest does, and every writer of the file writes
// the manifest again with it. The key is the tenant's own, derived from its UID key
// (package tenantkey), not the installation's: a manifest stays on the
// storage when its tenant is exported to another installation, which
// holds the tenant's UID key but not the first installation's key file, so
// the manifest verifies there as it did where it was written. The
// manifest's key version names the derivation (ManifestKeyVersion). The
// tenant binds a manifest to its tenant beside its key; the body binds
// every file's key (and so the series' labels), length and SHA-256; the
// metadata digest binds the series' metadata file.

// ManifestKeyVersion is the key version a sealed manifest carries: the
// derivation of the tenant's manifest key (tenantkey.ManifestSalt and
// tenantkey.ManifestInfo). A new derivation takes a new version.
const ManifestKeyVersion = 1

// manifestID is the id a manifest's MAC message carries in place of a
// record's operation id.
const manifestID = "manifest"

// manifestMAC returns the MAC function of the tenant's manifest key: the
// HMAC-SHA-256 of a message under key, for ManifestKeyVersion alone.
func manifestMAC(key []byte) macFunc {
	return func(version uint32, message []byte) ([]byte, error) {
		if version != ManifestKeyVersion {
			return nil, fmt.Errorf("no manifest key of version %d", version)
		}
		h := hmac.New(sha256.New, key)
		h.Write(message)
		return h.Sum(nil), nil
	}
}

// checkManifestKey returns an error unless a manifest can be sealed or
// verified: a tenant id and a key of the length a derivation gives.
func checkManifestKey(tenantID string, key []byte) error {
	if len(key) != sha256.Size {
		return errors.New("record: no tenant manifest key to seal or verify a manifest with")
	}
	if tenantID == "" {
		return errors.New("record: no tenant to seal or verify a manifest for")
	}
	return nil
}

// NoMetadata is the metadata digest of a series with no metadata file.
var NoMetadata [sha256.Size]byte

// SealManifest returns m's bytes, sealed for the tenant whose id is
// tenantID under its manifest key (tenantkey.Manifest) with metadata, the
// SHA-256 of the series' metadata file written with it (NoMetadata for
// none), in the form manifest.EncodeSealed writes; m's own KeyVersion and
// MAC are replaced. An invalid manifest is manifest's error; no key, or no
// tenant id, is an error: a manifest is never sealed with nothing.
func SealManifest(m manifest.Manifest, tenantID string, key []byte, metadata [sha256.Size]byte) ([]byte, error) {
	if err := checkManifestKey(tenantID, key); err != nil {
		return nil, err
	}
	body, err := manifest.Encode(manifest.Manifest{Files: m.Files})
	if err != nil {
		return nil, err
	}
	mac, err := sealBody(manifestMAC(key), ManifestKeyVersion, tenantID, manifestID, append(body, metadata[:]...))
	if err != nil {
		return nil, fmt.Errorf("record: the manifest cannot be sealed: %w", err)
	}
	return manifest.EncodeSealed(manifest.Manifest{Files: m.Files, KeyVersion: ManifestKeyVersion, MAC: mac})
}

// VerifyManifest returns an error wrapping ErrUnauthenticated unless m, as
// manifest.Decode returned it, carries the seal the tenant's manifest key
// makes for its files, the tenant whose id is tenantID and metadata, the
// SHA-256 of the series' metadata file as it is now (NoMetadata for none):
// a manifest with no seal, sealed for another tenant, under a key version
// no derivation has, changed since it was sealed, or beside a metadata file
// other than the one it was sealed with. No key, or no tenant id, is an
// error of another kind: verification is never skipped.
func VerifyManifest(m manifest.Manifest, tenantID string, key []byte, metadata [sha256.Size]byte) error {
	if err := checkManifestKey(tenantID, key); err != nil {
		return err
	}
	body, err := manifest.Encode(manifest.Manifest{Files: m.Files})
	if err != nil {
		return fmt.Errorf("%w: the manifest is not valid: %w", ErrUnauthenticated, err)
	}
	return checkSeal(manifestMAC(key), m.KeyVersion, m.MAC, tenantID, manifestID, append(body, metadata[:]...))
}

// ErrMetadataUnvouched is a series' metadata file read from a storage that
// neither the catalog nor the series' manifest vouches for (VouchMetadata):
// a writer that merges such a file into the one it puts, and seals the
// manifest beside the result, would make an edit anyone with write access
// to the storage made the archive's own.
var ErrMetadataUnvouched = errors.New("record: the series' metadata file on the storage is neither the one the catalog keeps nor the one its manifest is sealed beside")

// VouchMetadata returns nil when the metadata file of digest got, read from
// a storage, may be merged into the file a writer puts and sealed beside:
// it is the file the catalog keeps the digest of (kept, when not zero), or
// the manifest m read beside it is sealed for the tenant beside it under
// key. A nil key, a writer given no keys (a test's own store), checks the
// catalog's digest alone, and takes the file when the catalog keeps none.
// Otherwise it returns an error wrapping ErrMetadataUnvouched; an error of
// another kind is a key or tenant id that is not valid.
func VouchMetadata(got, kept [sha256.Size]byte, m manifest.Manifest, tenantID string, key []byte) error {
	if kept != NoMetadata && got == kept {
		return nil
	}
	if key == nil {
		if kept == NoMetadata {
			return nil
		}
		return ErrMetadataUnvouched
	}
	err := VerifyManifest(m, tenantID, key, got)
	if errors.Is(err, ErrUnauthenticated) {
		return fmt.Errorf("%w: %w", ErrMetadataUnvouched, err)
	}
	return err
}
