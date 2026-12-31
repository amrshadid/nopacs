// SPDX-License-Identifier: Apache-2.0

// Package tenantkey derives the keys a tenant's own data is sealed with
// from the tenant's UID key, so a seal made on one installation still
// opens on any installation that holds the tenant.
//
// A tenant's UID key is one of the secrets its database keeps, sealed under
// the installation keys (tenant.Secrets, SecretContext). Unlike
// the installation keys, it moves with the tenant: an export carries it
// with the same value, opened and sealed again under the receiving
// installation's keys, and a backup restores it. A key derived from it
// therefore verifies on every installation that holds the tenant, and on
// none that does not. Each use derives its own key under a salt and an
// info of its own (Derive), so no seal shares a key with another seal or
// with the UID remapping the UID key itself is for.
//
// So the UID key is never destroyed alone, whatever is done with the
// tenant's other secrets: every series manifest on its storages and every
// study identity it sealed are verified or opened with keys derived from
// it, and with it gone a rebuild could trust no manifest and open no study
// identity, here or on any installation the tenant moves to. It goes only
// with the tenant's data itself.
package tenantkey

import (
	"context"
	"crypto/hkdf"
	"crypto/sha256"
	"errors"
	"sync"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The salt and the info the key a tenant's series manifests are sealed
// with is derived under (record.SealManifest). Neither is ever changed
// once a manifest was sealed under them: a new derivation takes new ones,
// and the manifest's key version tells the two apart.
const (
	ManifestSalt = "nopacs manifest seal salt"
	ManifestInfo = "nopacs manifest seal v1 hmac-sha256"
)

// The salt and the info the key a tenant's study identities are sealed
// with is derived under (AES-256-GCM, at a receiver that de-identifies).
// Neither is ever changed once an identity was sealed under them: the
// sealed identity's version tells a new derivation apart.
const (
	StudySalt = "nopacs study identity seal salt"
	StudyInfo = "nopacs study identity seal v1 aes-256-gcm"
)

// The salt and the info the key the digest of a prepared patient's identity
// is made with is derived under (HMAC-SHA256). Neither is ever changed once a
// digest was kept: the patient's later files would be another person's.
const (
	PatientSalt = "nopacs prepared patient identity salt"
	PatientInfo = "nopacs prepared patient identity v1 hmac-sha256"
)

// Derive returns the 32-byte key for the use named by salt and info made
// from secret, by HKDF-SHA256 (RFC 5869). The extract step keys an HMAC
// with the salt and takes the secret as its message, never the secret as
// the HMAC's key, so no keyed remapping of a UID (an HMAC under the UID key
// of a value a file may carry) can ever equal a derived key; two uses with
// different salts or infos never share a key.
func Derive(secret []byte, salt, info string) ([]byte, error) {
	return hkdf.Key(sha256.New, secret, []byte(salt), info, sha256.Size)
}

// SecretContext is what a tenant's secret is sealed under (package secret),
// which binds it to the tenant's id and to the secret's name: a sealed
// secret copied into another tenant's database, or under another name, does
// not open there. The registry, which makes the secrets, seals under it.
func SecretContext(id string, name tenant.SecretName) string {
	return "tenant/" + id + "/secret/" + string(name)
}

// Opener opens a value sealed under the installation keys for a context:
// secret.Keys is one.
type Opener interface {
	Open(context string, sealed []byte) ([]byte, error)
}

// errNoSecrets is a tenant database that keeps no secrets, or installation
// keys that cannot open one.
var errNoSecrets = errors.New("tenantkey: the tenant's database keeps no secrets, or the keys open none")

// UID returns the UID key of the tenant whose id is tenantID, read sealed
// from its database st and opened with keys. A database that keeps no
// secrets, or keys that cannot open sealed values, is Internal; a tenant
// with no UID key yet is st's NotFound; one whose key does not open with
// these keys is Internal. The key is never logged or put in an error.
func UID(ctx context.Context, st any, keys any, tenantID string) ([]byte, error) {
	secrets, ok := st.(tenant.Secrets)
	opener, ok2 := keys.(Opener)
	if !ok || !ok2 || tenantID == "" {
		return nil, fault.Wrap(fault.Internal, errNoSecrets, "the tenant's UID key cannot be read")
	}
	sealed, err := secrets.TenantSecret(ctx, tenant.SecretUID)
	if err != nil {
		return nil, err
	}
	key, err := opener.Open(SecretContext(tenantID, tenant.SecretUID), sealed)
	if err != nil {
		return nil, fault.Wrap(fault.Internal, err, "the tenant's UID key does not open with this key file")
	}
	return key, nil
}

// Manifest returns the key the manifests of the tenant whose id is
// tenantID are sealed with: derived under ManifestSalt and ManifestInfo
// from its UID key (UID).
func Manifest(ctx context.Context, st any, keys any, tenantID string) ([]byte, error) {
	uid, err := UID(ctx, st, keys, tenantID)
	if err != nil {
		return nil, err
	}
	defer clear(uid)
	key, err := Derive(uid, ManifestSalt, ManifestInfo)
	if err != nil {
		return nil, fault.Wrap(fault.Internal, err, "the tenant's manifest key cannot be derived")
	}
	return key, nil
}

// Cache keeps a tenant's manifest key once read: the UID key it is derived
// from is never replaced once kept (tenant.Secrets), so a writer that seals
// many manifests reads its database for it once. A failed read is not
// kept; the next asks again. The zero Cache is ready.
type Cache struct {
	mu  sync.Mutex
	key []byte
}

// Manifest returns the tenant's manifest key, as Manifest reads it, read
// once.
func (c *Cache) Manifest(ctx context.Context, st any, keys any, tenantID string) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.key != nil {
		return c.key, nil
	}
	key, err := Manifest(ctx, st, keys, tenantID)
	if err != nil {
		return nil, err
	}
	c.key = key
	return key, nil
}
