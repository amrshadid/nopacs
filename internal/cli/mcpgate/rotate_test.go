// SPDX-License-Identifier: Apache-2.0

package mcpgate_test

import (
	"encoding/base64"
	"net/http"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/cli/mcpgate"
	"github.com/amrshadid/nopacs/internal/secret"
)

// sealedUnder is the key version a token's seal names.
func sealedUnder(t *testing.T, token string) uint32 {
	t.Helper()
	_, enc, _ := strings.Cut(token, ".")
	sealed, err := base64.RawURLEncoding.DecodeString(enc)
	if err != nil {
		t.Fatalf("a token that is not base64: %v", err)
	}
	v, ok := secret.SealedVersion(sealed)
	if !ok {
		t.Fatal("a token that is not a sealed value")
	}
	return v
}

// TestRotatedKeyFileKeepsItsAssistants guards a rotation of the gateway's
// key file: it adds version 2 and seals the table of approvals again under
// it; started again on the rotated file, the gateway still answers the
// access token and the refresh token issued before, and issues new ones
// sealed under version 2. A rotation stopped after the file took a new
// version is finished by the next run, which adds no version.
func TestRotatedKeyFileKeepsItsAssistants(t *testing.T) {
	store := &memStore{}
	r := newRig(t, func(c *mcpgate.Config) { c.Store = store })
	id, c := r.codeFor(maskedKey)
	_, tok := r.exchange(id, c, verifier)
	at, rt := tok["access_token"].(string), tok["refresh_token"].(string)
	if v := sealedUnder(t, at); v != 1 {
		t.Fatalf("the first token is sealed under version %d", v)
	}

	rot, err := mcpgate.RotateKeyFile(r.path, store)
	if err != nil {
		t.Fatal(err)
	}
	if rot != (mcpgate.Rotation{Version: 2, Added: true, Resealed: true}) {
		t.Errorf("the rotation did %+v", rot)
	}
	if v, _ := secret.SealedVersion(store.doc); v != 2 {
		t.Errorf("the table of approvals is sealed under version %d, want 2", v)
	}
	keys, err := secret.LoadKeyFile(r.path)
	if err != nil {
		t.Fatal(err)
	}
	again := r.restart(func(c *mcpgate.Config) { c.Store, c.Keys = store, keys })
	if res, body := again.mcpPost(at, echoCall, nil); res.StatusCode != http.StatusOK || !strings.Contains(body, `"text":"hello"`) {
		t.Errorf("the access token of before, after the rotation: %d %s", res.StatusCode, body)
	}
	res, tok2 := again.refresh(id, rt)
	at2, _ := tok2["access_token"].(string)
	if res.StatusCode != http.StatusOK || at2 == "" {
		t.Fatalf("the refresh token of before, after the rotation: %d %v", res.StatusCode, tok2)
	}
	if v := sealedUnder(t, at2); v != 2 {
		t.Errorf("a token issued after the rotation is sealed under version %d, want 2", v)
	}
	if res, _ := again.mcpPost(at2, echoCall, nil); res.StatusCode != http.StatusOK {
		t.Errorf("a token issued after the rotation: %d", res.StatusCode)
	}

	// A rotation that stopped once the file held version 3, before the
	// table was sealed again.
	if _, err := secret.AddKeyVersion(r.path); err != nil {
		t.Fatal(err)
	}
	rot, err = mcpgate.RotateKeyFile(r.path, store)
	if err != nil {
		t.Fatal(err)
	}
	if rot != (mcpgate.Rotation{Version: 3, Added: false, Resealed: true}) {
		t.Errorf("the rotation run again did %+v, want version 3 finished, none added", rot)
	}
	if keys, err = secret.LoadKeyFile(r.path); err != nil || len(keys.VersionNumbers()) != 3 {
		t.Errorf("the key file holds versions %v (%v), want 1 to 3", keys.VersionNumbers(), err)
	}
	if v, _ := secret.SealedVersion(store.doc); v != 3 {
		t.Errorf("the table of approvals is sealed under version %d, want 3", v)
	}
}

// TestRotationWithNoApprovalsAddsAVersion guards a gateway that has saved
// no approval yet: the rotation adds the version and seals nothing.
func TestRotationWithNoApprovalsAddsAVersion(t *testing.T) {
	r := newRig(t, nil)
	rot, err := mcpgate.RotateKeyFile(r.path, &memStore{})
	if err != nil || rot != (mcpgate.Rotation{Version: 2, Added: true}) {
		t.Errorf("the rotation did %+v (%v)", rot, err)
	}
}
