// SPDX-License-Identifier: Apache-2.0

package secret

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
)

// webhookPythonEnv names the interpreter of the outside check of webhook
// signatures (make check-webhook-signature).
const webhookPythonEnv = "NOPACS_CHECK_WEBHOOK_PYTHON"

// The example of the Standard Webhooks reference libraries' own tests
// (standard-webhooks, libraries/python/tests/test_webhooks.py): a secret, an
// id, a timestamp, a body and the signature every library computes for them.
const (
	exampleSecret    = "whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw" //nolint:gosec // G101: the scheme's published test secret, which guards nothing.
	exampleID        = "msg_p5jXN8AQM9LWM0D4loKWxJek"
	exampleTimestamp = 1614265330
	exampleBody      = `{"test": 2432232314}`
	exampleSignature = "v1,g0hM9SsE+OTPJTGt/tmIKtSyZlE3uFJELVlNIOLJ1OE="
)

// TestWebhookSignatureExample guards the signature against the scheme's
// own example: the secret's text is read back to its bytes, and Sign gives
// the signature the reference libraries give.
func TestWebhookSignatureExample(t *testing.T) {
	s, err := ParseWebhookSecret(exampleSecret)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Sign(exampleID, exampleTimestamp, []byte(exampleBody)); got != exampleSignature {
		t.Errorf("Sign = %s, want %s", got, exampleSignature)
	}
	if s.Text() != exampleSecret {
		t.Errorf("Text = %s, want the text it was read from", s.Text())
	}
}

// TestWebhookSecretMade guards a secret the server makes: 32 bytes, two
// never the same, its text "whsec_" and base64 read back to the same bytes,
// and SignWebhook joining one signature per secret by one space.
func TestWebhookSecretMade(t *testing.T) {
	a, err := MakeWebhookSecret()
	if err != nil {
		t.Fatal(err)
	}
	b, err := MakeWebhookSecret()
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Bytes()) != WebhookSecretSize || bytes.Equal(a.Bytes(), b.Bytes()) {
		t.Fatalf("two secrets made: %d bytes, equal %v", len(a.Bytes()), bytes.Equal(a.Bytes(), b.Bytes()))
	}
	back, err := ParseWebhookSecret(a.Text())
	if err != nil || !bytes.Equal(back.Bytes(), a.Bytes()) {
		t.Fatalf("the text read back: %v", err)
	}
	sig := SignWebhook([]WebhookSecret{a, b}, "evt_x", 1, []byte("{}"))
	parts := strings.Split(sig, " ")
	if len(parts) != 2 || parts[0] != a.Sign("evt_x", 1, []byte("{}")) || parts[1] != b.Sign("evt_x", 1, []byte("{}")) {
		t.Errorf("SignWebhook = %q", sig)
	}
	for _, bad := range []string{"", "whsec_", "secret_" + base64.StdEncoding.EncodeToString(a.Bytes()), "whsec_!!!",
		"whsec_" + base64.StdEncoding.EncodeToString(make([]byte, 23)), "whsec_" + base64.StdEncoding.EncodeToString(make([]byte, 65))} {
		if _, err := ParseWebhookSecret(bad); fault.KindOf(err) != fault.Invalid {
			t.Errorf("ParseWebhookSecret(%q) = %v, want Invalid", bad, err)
		}
	}
	var zero WebhookSecret
	if zero.Text() != "" || zero.Sign("a", 1, nil) != "" || zero.Bytes() != nil {
		t.Error("the zero secret answers something")
	}
}

// TestWebhookSecretNotPrinted guards against a secret reaching a log or an
// answer by accident: fmt with every verb, log/slog and encoding/json show
// none of its bytes or its text, also as a field of another value.
func TestWebhookSecretNotPrinted(t *testing.T) {
	s, err := ParseWebhookSecret(exampleSecret)
	if err != nil {
		t.Fatal(err)
	}
	b64 := strings.TrimPrefix(exampleSecret, WebhookSecretPrefix)
	holder := struct {
		Name   string
		Secret WebhookSecret
		inner  WebhookSecret
	}{"hook", s, s}
	var outs []string
	for _, v := range []any{s, &s, holder, &holder} {
		for _, out := range printedForms(t, v) {
			outs = append(outs, out)
		}
	}
	var logged bytes.Buffer
	slog.New(slog.NewJSONHandler(&logged, nil)).Info("made", "secret", s, "holder", holder)
	outs = append(outs, logged.String())
	raw := string(s.Bytes())
	for _, out := range outs {
		if strings.Contains(out, b64) || strings.Contains(out, raw) || strings.Contains(out, fmt.Sprintf("%x", s.Bytes())) {
			t.Errorf("printed the secret: %s", out)
		}
	}
}

// TestWebhookSignatureInPython guards the signature against another
// implementation: scripts/check/webhook-signature.py signs the scheme's
// example with the Standard Webhooks reference library and finds Go's
// signature, then verifies, with that library, a delivery Go signed a
// moment ago under two secrets (a rotation's overlap) with each secret
// alone, and refuses it changed or under a third secret. It runs when
// NOPACS_CHECK_WEBHOOK_PYTHON names an interpreter that has the
// standardwebhooks package (make check-webhook-signature).
func TestWebhookSignatureInPython(t *testing.T) {
	python, asked := os.LookupEnv(webhookPythonEnv)
	if !asked {
		t.Skip(webhookPythonEnv + " is not set; run make check-webhook-signature")
	}
	if python == "" {
		t.Fatal(webhookPythonEnv + " is set but empty: name a Python interpreter that has the standardwebhooks package")
	}
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "check", "webhook-signature.py"))
	if err != nil {
		t.Fatal(err)
	}
	fixedSecret, err := MakeWebhookSecret()
	if err != nil {
		t.Fatal(err)
	}
	fixedBody := []byte(`{"type":"nopacs.study_settled","timestamp":"2026-11-29T10:00:00Z","data":{"tenant":"lab"}}`)
	fixedID := "evt_" + strings.Repeat("a", 26)
	newer, err := MakeWebhookSecret()
	if err != nil {
		t.Fatal(err)
	}
	older, err := MakeWebhookSecret()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	liveBody := []byte(`{"type":"nopacs.webhook_health","timestamp":"now","data":{"tenant":"lab","event":{"webhook":"hook"}}}`)
	liveID := "evt_" + strings.Repeat("b", 26)
	type fixedCase struct {
		Secret    string `json:"secret"`
		ID        string `json:"id"`
		Timestamp int64  `json:"timestamp"`
		BodyB64   string `json:"body_b64"`
		Signature string `json:"signature"`
	}
	type liveCase struct {
		Secrets []string          `json:"secrets"`
		BodyB64 string            `json:"body_b64"`
		Headers map[string]string `json:"headers"`
	}
	c := struct {
		Fixed fixedCase `json:"fixed"`
		Live  liveCase  `json:"live"`
	}{
		Fixed: fixedCase{Secret: fixedSecret.Text(), ID: fixedID, Timestamp: exampleTimestamp,
			BodyB64: base64.StdEncoding.EncodeToString(fixedBody), Signature: fixedSecret.Sign(fixedID, exampleTimestamp, fixedBody)},
		Live: liveCase{Secrets: []string{newer.Text(), older.Text()}, BodyB64: base64.StdEncoding.EncodeToString(liveBody),
			Headers: map[string]string{"webhook-id": liveID, "webhook-timestamp": strconv.FormatInt(now, 10),
				"webhook-signature": SignWebhook([]WebhookSecret{newer, older}, liveID, now, liveBody)}},
	}
	data, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	caseFile := filepath.Join(t.TempDir(), "case.json")
	if err := os.WriteFile(caseFile, data, 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(python, "-I", script, caseFile) //nolint:gosec // G702: the interpreter is the one the person running the test named.
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		t.Logf("python: %s", line)
	}
	if err != nil {
		t.Fatalf("webhook-signature.py: %v\n%s", err, stderr.String())
	}
	if want := "fixed " + c.Fixed.Signature + "\nverified 2\n"; string(out) != want {
		t.Fatalf("Python answered %q, want %q", out, want)
	}
	t.Logf("go: the fixed delivery's signature %s equals the reference library's, and both secrets verify the live one", c.Fixed.Signature)
}
