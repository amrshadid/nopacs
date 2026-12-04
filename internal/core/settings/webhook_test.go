// SPDX-License-Identifier: Apache-2.0

package settings

import "testing"

// TestWebhookSettings guards the two webhook settings: installation-only,
// webhook.destinations read with sender.destinations' rule (so a refused
// line is refused here too), and webhook.allow-plain-http "true" or "false"
// and nothing else.
func TestWebhookSettings(t *testing.T) {
	tab := MustBuiltin()
	for name, values := range map[string]struct{ accept, refuse []string }{
		WebhookDestinations: {
			accept: []string{"", "hooks.example", "hooks.example ports=443 private-address\n203.0.113.0/24", "lab.example link-local\n"},
			refuse: []string{"169.254.169.254", "0.0.0.0/0", "hooks.example ports=0", "hooks.example\nhooks.example", "10.0.0.0/8 private-address", "a..b"},
		},
		WebhookAllowPlainHTTP: {accept: []string{"true", "false"}, refuse: []string{"", "True", "1", "yes"}},
	} {
		d, ok := tab.Lookup(name)
		if !ok {
			t.Fatalf("%s is not built in", name)
		}
		if d.Kind() != InstallationOnly {
			t.Errorf("%s is %v, want installation-only", name, d.Kind())
		}
		for _, v := range values.accept {
			if err := d.Validate(v); err != nil {
				t.Errorf("%s %q: %v", name, v, err)
			}
		}
		for _, v := range values.refuse {
			if err := d.Validate(v); err == nil {
				t.Errorf("%s %q accepted", name, v)
			}
		}
	}
}
