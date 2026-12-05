// SPDX-License-Identifier: Apache-2.0

package tenant_test

import (
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestParseWebhookURL guards what a webhook may point at before the
// installation's list judges it: an absolute https or http URL with a
// host, its port or the scheme's, an address in its one spelling, and never
// a user, a password or a fragment.
func TestParseWebhookURL(t *testing.T) {
	for raw, want := range map[string]tenant.WebhookEndpoint{
		"https://hooks.example/nopacs":         {Host: "hooks.example", Port: 443},
		"https://Hooks.Example:8443/a?b=c":     {Host: "hooks.example", Port: 8443},
		"http://203.0.113.9/in":                {Host: "203.0.113.9", Port: 80, Plain: true},
		"https://[2001:db8::1]:9000/":          {Host: "2001:db8::1", Port: 9000},
		"http://platform.lab.example:8080/x/y": {Host: "platform.lab.example", Port: 8080, Plain: true},
	} {
		got, err := tenant.ParseWebhookURL(raw)
		if err != nil || got != want {
			t.Errorf("%s: %+v, %v; want %+v", raw, got, err, want)
		}
	}
	for _, raw := range []string{"", "hooks.example/x", "ftp://hooks.example/", "https://user@hooks.example/",
		"https://u:p@hooks.example/", "https://hooks.example/#frag", "https://hooks.example:0/", "https://hooks.example:65536/",
		"https://hooks.example:080/", "https:///x", "https://hooks.example/ x", "https://[2001:db8:0::1]/", "https://[fe80::1%25en0]/",
		"https://hooks.example/" + strings.Repeat("a", tenant.MaxWebhookURLLength)} {
		if _, err := tenant.ParseWebhookURL(raw); fault.KindOf(err) != fault.Invalid {
			t.Errorf("%q: %v, want Invalid", raw, err)
		}
	}
}

// TestURLWithoutItsToken guards how a peer's URL is written where a token
// in its path or query must not reach: its origin keeps only the scheme,
// host and port, which is what a store's audit entry records; its rest is
// the path and query as sent, and a URL with neither has no rest to digest.
func TestURLWithoutItsToken(t *testing.T) {
	const raw = "https://hooks.example.org:8443/services/T000/B000/SECRETPATHTOKEN?token=SECRETQUERY"
	for _, got := range []string{tenant.URLOrigin(raw), tenant.WebhookAuditURL(raw)} {
		if got != "https://hooks.example.org:8443" {
			t.Errorf("origin: %q", got)
		}
	}
	if rest, ok := tenant.URLRest(raw); !ok || rest != "/services/T000/B000/SECRETPATHTOKEN?token=SECRETQUERY" {
		t.Errorf("rest: %q, %v", rest, ok)
	}
	for _, bare := range []string{"https://hooks.example.org", "https://hooks.example.org/"} {
		if rest, ok := tenant.URLRest(bare); ok {
			t.Errorf("%s has the rest %q", bare, rest)
		}
		if got := tenant.URLOrigin(bare); got != "https://hooks.example.org" {
			t.Errorf("%s: origin %q", bare, got)
		}
	}
}

// TestWebhookHealthEvent guards the webhook_health payload: it carries the
// webhook's name, state, reason, last status and failures only, a state and
// reason that do not pair are refused, and the stored form reads back.
func TestWebhookHealthEvent(t *testing.T) {
	now := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	w := tenant.Webhook{Name: "hook", URL: "https://hooks.example/secret-path", State: tenant.WebhookPaused,
		Reason: tenant.WebhookReasonAttemptsRanOut, LastCode: 503, ConsecutiveFailures: 10}
	e, err := tenant.WebhookHealthEvent(w, now)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(e.Payload(), "secret-path") {
		t.Errorf("the event carries the URL: %s", e.Payload())
	}
	p, ok := tenant.DecodeEvent(tenant.EventWebhookHealth, e.Payload())
	h, isHealth := p.(*tenant.WebhookHealthChanged)
	if !ok || !isHealth || h.Webhook != "hook" || h.State != tenant.WebhookPaused || h.LastCode != 503 || h.ConsecutiveFailures != 10 {
		t.Errorf("read back %+v, %v", p, ok)
	}
	for _, bad := range []tenant.Webhook{
		{Name: "hook", State: tenant.WebhookActive, Reason: tenant.WebhookReasonGone},
		{Name: "hook", State: tenant.WebhookPaused},
		{Name: "hook", State: tenant.WebhookDisabled, Reason: tenant.WebhookReasonRequested},
		{Name: "hook", State: "lost"},
		{Name: "Hook", State: tenant.WebhookActive},
	} {
		if _, err := tenant.WebhookHealthEvent(bad, now); fault.KindOf(err) != fault.Invalid {
			t.Errorf("%+v: %v, want Invalid", bad, err)
		}
	}
}
