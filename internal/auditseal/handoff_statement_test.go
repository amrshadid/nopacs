// SPDX-License-Identifier: Apache-2.0

package auditseal

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"testing"

	"github.com/amrshadid/nopacs/internal/fault"
)

// TestStatementIsSignedWithTheNewestKey guards the key an export's
// statement is signed with after the installation key was rotated: the
// last checkpoint was signed by version 1, and the statement is signed by
// version 2, the newest, whose fingerprint `nopacs audit public-key` shows;
// it verifies under the HandOff, and a signature of the statement by the
// older key is refused.
func TestStatementIsSignedWithTheNewestKey(t *testing.T) {
	keys := keyFile(t, 2)
	v1, v2 := signerOf(t, keys, 1), signerOf(t, keys, 2)
	h := HandOff{Keys: []HandOffKey{
		{Version: 1, Key: base64.StdEncoding.EncodeToString(v1.Public())},
		{Version: 2, Key: base64.StdEncoding.EncodeToString(v2.Public())},
	}, Last: &HandOffCheckpoint{KeyVersion: 1}}
	text := []byte(`{"tenant":"lab"}`)
	sig, err := SignStatement(keys, h, text)
	if err != nil {
		t.Fatal(err)
	}
	if sig.KeyVersion != 2 {
		t.Fatalf("the statement is signed with key version %d; want the newest, 2", sig.KeyVersion)
	}
	if err := h.VerifyStatement(&sig, text); err != nil {
		t.Fatalf("the statement signed with the newest key does not verify: %v", err)
	}
	old, err := v1.Sign(append([]byte(statementDomain), text...))
	if err != nil {
		t.Fatal(err)
	}
	if len(old) != ed25519.SignatureSize {
		t.Fatalf("a signature of %d bytes", len(old))
	}
	byOld := StatementSignature{KeyVersion: 1, Signature: hex.EncodeToString(old)}
	if err := h.VerifyStatement(&byOld, text); fault.KindOf(err) != fault.Invalid {
		t.Fatalf("a statement signed with an older key: %v; want it refused", err)
	}
}
