// SPDX-License-Identifier: Apache-2.0

package place

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/secret"
)

// TestWebhookSecretSealedPerVersion guards where a webhook's secret is
// bound: its context names the tenant, the webhook and the version, so no
// two of them share one; it opens under the installation key with the same
// three, back to the same bytes, and under another version, webhook or
// tenant it does not open (Internal, with no reason).
func TestWebhookSecretSealedPerVersion(t *testing.T) {
	if got := WebhookSecretContext("t1", "hook", 2); got != "tenant/t1/webhook/hook/secret/2" {
		t.Errorf("context %q", got)
	}
	contexts := map[string]bool{}
	for _, c := range []string{WebhookSecretContext("t1", "hook", 1), WebhookSecretContext("t1", "hook", 2),
		WebhookSecretContext("t1", "other", 1), WebhookSecretContext("t2", "hook", 1)} {
		if contexts[c] {
			t.Errorf("two secrets share the context %s", c)
		}
		contexts[c] = true
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil { //nolint:gosec // G302: a directory needs its execute bit to be entered.
		t.Fatal(err)
	}
	path := filepath.Join(dir, "nopacs.key")
	if err := secret.CreateKeyFile(path); err != nil {
		t.Fatal(err)
	}
	keys, err := secret.LoadKeyFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s, err := secret.MakeWebhookSecret()
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := SealWebhookSecret(keys, "t1", "hook", 3, s)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, s.Bytes()) {
		t.Fatal("the sealed secret holds its plaintext")
	}
	back, err := OpenWebhookSecret(keys, "t1", "hook", 3, sealed)
	if err != nil || !bytes.Equal(back.Bytes(), s.Bytes()) {
		t.Fatalf("opened back: %v", err)
	}
	for name, open := range map[string]func() error{
		"another version": func() error { _, err := OpenWebhookSecret(keys, "t1", "hook", 2, sealed); return err },
		"another webhook": func() error { _, err := OpenWebhookSecret(keys, "t1", "other", 3, sealed); return err },
		"another tenant":  func() error { _, err := OpenWebhookSecret(keys, "t2", "hook", 3, sealed); return err },
	} {
		if err := open(); fault.KindOf(err) != fault.Internal {
			t.Errorf("opened under %s: %v, want Internal", name, err)
		}
	}
}
