// SPDX-License-Identifier: Apache-2.0

package tenantkey_test

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/tenantkey"
	"github.com/amrshadid/nopacs/internal/worklist"
)

// TestEachUseDerivesAKeyOfItsOwn guards the separation of the keys made
// from a tenant's UID key: the manifest and study identity derivations give
// different keys, and neither equals anything else made under the UID key
// itself (a remapped UID's HMAC, a worklist join key, a de-identifying
// receiver's keyed checksum) for the inputs nearest to it, the salts and
// infos: HKDF keys an HMAC with the salt and takes the UID key as its
// message, so no HMAC under the UID key of a value a file may carry can
// give a derived key.
func TestEachUseDerivesAKeyOfItsOwn(t *testing.T) {
	uid := bytes.Repeat([]byte{0x42}, 32)
	manifest, err := tenantkey.Derive(uid, tenantkey.ManifestSalt, tenantkey.ManifestInfo)
	if err != nil {
		t.Fatal(err)
	}
	study, err := tenantkey.Derive(uid, tenantkey.StudySalt, tenantkey.StudyInfo)
	if err != nil {
		t.Fatal(err)
	}
	if len(manifest) != 32 || len(study) != 32 {
		t.Fatalf("the derived keys are %d and %d bytes, want 32", len(manifest), len(study))
	}
	if bytes.Equal(manifest, study) {
		t.Fatal("the manifest and study identity keys are the same")
	}
	other, err := tenantkey.Derive(bytes.Repeat([]byte{0x43}, 32), tenantkey.ManifestSalt, tenantkey.ManifestInfo)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(manifest, other) {
		t.Fatal("two UID keys derive one manifest key")
	}
	hmacOf := func(prefix, v string) []byte {
		m := hmac.New(sha256.New, uid)
		m.Write([]byte(prefix))
		m.Write([]byte(v))
		return m.Sum(nil)
	}
	for _, v := range []string{"", tenantkey.ManifestSalt, tenantkey.ManifestInfo, tenantkey.StudySalt, tenantkey.StudyInfo} {
		join, err := hex.DecodeString(worklist.JoinKey(uid, v))
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256([]byte(v))
		made := map[string][]byte{
			"a remapped UID's HMAC": hmacOf("", v),
			"a worklist join key":   join,
			"a keyed checksum":      hmacOf("received-file\x00", string(sum[:])),
		}
		for name, b := range made {
			if bytes.Equal(b, manifest) || bytes.Equal(b, study) {
				t.Errorf("%s of %q equals a derived key", name, v)
			}
		}
		if r := engine.RemapUID(uid, v); r == hex.EncodeToString(manifest) || r == hex.EncodeToString(study) {
			t.Errorf("the remapped UID of %q equals a derived key", v)
		}
	}
}
