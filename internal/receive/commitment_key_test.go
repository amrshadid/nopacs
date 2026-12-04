// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/amrshadid/nopacs/internal/deid/engine"
)

// TestCommitmentKeyIsKeyed guards the digest a storage commitment row keeps
// of a Transaction UID: keyed by the tenant's UID key, so a plain SHA-256
// of the UID, which anyone could compute from a guess, is never it; one
// receiver's never another's; the same for the same UID, so a second
// request of it is found; and none without the tenant's keys.
func TestCommitmentKeyIsKeyed(t *testing.T) {
	p := &Pipeline{}
	p.cfg.DeidKeys = func(context.Context) (engine.Keys, error) { return testDeidKeys, nil }
	const uid = "2.25.123456789"
	a, err := p.CommitmentKey(context.Background(), "ct", uid)
	if err != nil {
		t.Fatal(err)
	}
	again, _ := p.CommitmentKey(context.Background(), "ct", uid)
	other, _ := p.CommitmentKey(context.Background(), "mr", uid)
	plain := sha256.Sum256([]byte(uid))
	switch {
	case a != again:
		t.Error("the same UID gave two digests")
	case a == other:
		t.Error("two receivers gave one digest")
	case a == hex.EncodeToString(plain[:]) || len(a) != 64:
		t.Errorf("the digest %q is not a keyed SHA-256 in hexadecimal", a)
	}
	if _, err := (&Pipeline{}).CommitmentKey(context.Background(), "ct", uid); err == nil {
		t.Error("a pipeline without the tenant's keys gave a digest")
	}
}
