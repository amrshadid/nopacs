// SPDX-License-Identifier: Apache-2.0

package secret

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"strings"

	"github.com/amrshadid/nopacs/internal/fault"
)

// A webhook's signing secret, by the Standard Webhooks scheme
// (standardwebhooks.com, its specification's "Signature scheme"): random bytes the server makes and shows once as
// "whsec_" and their standard base64, which a platform keeps to check that a
// delivery came from this server. A delivery's signature is
//
//	v1,<base64 of HMAC-SHA256(secret, id "." timestamp "." body)>
//
// the HMAC keyed with the secret's bytes (not its text), the timestamp the
// delivery's Unix seconds in decimal, and the signed content the body's
// exact bytes; several signatures (one per secret that signs, during a
// rotation) are separated by one space.

// The lengths and prefix of a webhook secret.
const (
	// WebhookSecretSize is the length of a secret the server makes, in
	// bytes: 32, inside the scheme's 24 to 64.
	WebhookSecretSize = 32
	// WebhookSecretPrefix starts a secret's text.
	WebhookSecretPrefix = "whsec_"
	// minWebhookSecret and maxWebhookSecret are the scheme's bounds of a
	// secret's bytes.
	minWebhookSecret = 24
	maxWebhookSecret = 64
)

// WebhookSecret is a webhook's signing secret in plaintext. Printed in any
// way (fmt with any verb, log/slog, encoding/json) it shows only that it is
// one; its text is read only through Text, so that showing it is a call
// someone wrote on purpose. The bytes are held behind a pointer, so even as
// an unexported field of another value, where fmt reads fields instead of
// calling methods, it prints as an address.
type WebhookSecret struct {
	key *[]byte
}

// webhookSecretText is what printing a secret shows.
const webhookSecretText = "secret.WebhookSecret{redacted}"

// Format prints no part of the secret, for every verb.
func (s WebhookSecret) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, webhookSecretText) }

// LogValue gives log/slog no part of the secret.
func (s WebhookSecret) LogValue() slog.Value { return slog.StringValue(webhookSecretText) }

// MarshalJSON writes no part of the secret.
func (s WebhookSecret) MarshalJSON() ([]byte, error) { return json.Marshal(webhookSecretText) }

// MakeWebhookSecret makes a secret of WebhookSecretSize bytes from the
// system's random source.
func MakeWebhookSecret() (WebhookSecret, error) {
	b := make([]byte, WebhookSecretSize)
	if _, err := rand.Read(b); err != nil {
		return WebhookSecret{}, fault.Wrap(fault.Internal, err, "secret: the system's random source failed")
	}
	return WebhookSecret{key: &b}, nil
}

// WebhookSecretFromBytes returns the secret of b, as a sealed secret opens:
// 24 to 64 bytes (Invalid otherwise). b is copied.
func WebhookSecretFromBytes(b []byte) (WebhookSecret, error) {
	if len(b) < minWebhookSecret || len(b) > maxWebhookSecret {
		return WebhookSecret{}, fault.New(fault.Invalid, "secret: a webhook secret is "+strconv.Itoa(minWebhookSecret)+" to "+
			strconv.Itoa(maxWebhookSecret)+" bytes")
	}
	c := append([]byte(nil), b...)
	return WebhookSecret{key: &c}, nil
}

// ParseWebhookSecret reads a secret's text, "whsec_" and the standard
// base64 of its bytes, as Text writes it (Invalid otherwise).
func ParseWebhookSecret(text string) (WebhookSecret, error) {
	b64, ok := strings.CutPrefix(text, WebhookSecretPrefix)
	if !ok {
		return WebhookSecret{}, fault.New(fault.Invalid, "secret: a webhook secret starts with "+WebhookSecretPrefix)
	}
	b, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return WebhookSecret{}, fault.New(fault.Invalid, "secret: a webhook secret is "+WebhookSecretPrefix+" and standard base64")
	}
	return WebhookSecretFromBytes(b)
}

// Bytes returns a copy of the secret's bytes, to be sealed; nil for the
// zero value.
func (s WebhookSecret) Bytes() []byte {
	if s.key == nil {
		return nil
	}
	return append([]byte(nil), *s.key...)
}

// Text returns the secret as a platform keeps it, "whsec_" and the
// standard base64 of its bytes, to be shown once; "" for the zero value.
func (s WebhookSecret) Text() string {
	if s.key == nil {
		return ""
	}
	return WebhookSecretPrefix + base64.StdEncoding.EncodeToString(*s.key)
}

// Sign returns the signature of one delivery under s, "v1," and the
// standard base64 of HMAC-SHA256 over id "." timestamp "." body; "" for the
// zero value.
func (s WebhookSecret) Sign(id string, timestamp int64, body []byte) string {
	if s.key == nil {
		return ""
	}
	mac := hmac.New(sha256.New, *s.key)
	_, _ = io.WriteString(mac, id+"."+strconv.FormatInt(timestamp, 10)+".")
	_, _ = mac.Write(body)
	return "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// SignWebhook returns the webhook-signature header of one delivery: the
// signature under each secret, in the order given, separated by one space.
func SignWebhook(secrets []WebhookSecret, id string, timestamp int64, body []byte) string {
	sigs := make([]string, 0, len(secrets))
	for _, s := range secrets {
		if sig := s.Sign(id, timestamp, body); sig != "" {
			sigs = append(sigs, sig)
		}
	}
	return strings.Join(sigs, " ")
}
