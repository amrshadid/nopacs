// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/master"
)

// TestMaskedInstallationAdminChangesNoTrustOrTransportSetting guards that a
// masked key, even an admin's on the installation, may neither set nor
// unset a setting that decides who may reach the server (networks, trusted
// proxies, failure limits, browser origins, key and link lifetimes, import
// roots, receivers' addresses and ports, Query/Retrieve callers' limits),
// where data and events go and how (destinations, plain HTTP, storage roots
// and S3 endpoints, direct downloads), what the archive keeps to answer for
// itself (audit retention and sealing, the grace of a delete, the events),
// or what guards a change and finds damage (retention's notice and bounds,
// the size of a profile's trial, scrubs, repair, free space). With any of
// them an outside service could lock people out, have a host it controls
// believed as a proxy, or let data leave in clear text. Each value is one
// the setting accepts, so only the refusal stops it, and the setting keeps
// its value. A tenant's network rule is refused to a masked tenant admin
// too, and a setting outside these classes stays the key's to change.
func TestMaskedInstallationAdminChangesNoTrustOrTransportSetting(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	masked, _ := f.maskedKey(onInstallation(master.RoleAdmin))
	maskedLab, _ := f.maskedKey(f.onTenant("lab1", master.RoleAdmin))
	set := func(scope *v1.Scope, name, value string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.settings.SetSetting, &v1.SetSettingRequest{Setting: &v1.Setting{Name: name, Scope: scope, Value: value}})
		}
	}
	unset := func(scope *v1.Scope, name string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.settings.UnsetSetting, &v1.UnsetSettingRequest{Name: name, Scope: scope})
		}
	}
	trust := "who may reach the server"
	record := "how long the audit, deleted files and the tenant's events are kept"
	safeguard := "the safeguards before a change takes effect"
	cases := []struct{ name, value, msg string }{
		{"access.trusted-proxies", "203.0.113.7", trust},
		{"access.forwarded-header", "forwarded", trust},
		{"access.allowed-networks", "198.51.100.0/24", trust},
		{"access.denied-networks", "0.0.0.0/0,::/0", trust},
		{"access.tenant-networks", "198.51.100.0/24", trust},
		{"access.failure-limit", "10000", trust},
		{"access.failure-window", "1s", trust},
		{"access.block-time", "1s", trust},
		{"api.cors-origins", "*", trust},
		{"key.max-lifetime", "3650d", trust},
		{"download.link-lifetime", "15m", trust},
		{"study-link.enabled", "true", trust},
		{"study-link.lifetime", "30d", trust},
		{"study-link.per-key", "10000", trust},
		{"import.roots", "", trust},
		{"sender.destinations", "agent.example", access.MessageMaskedDestination},
		{"sender.allow-plain-http", "true", access.MessageMaskedDestination},
		{"webhook.destinations", "agent.example", access.MessageMaskedDestination},
		{"webhook.allow-plain-http", "true", access.MessageMaskedDestination},
		{"storage.directory-roots", "", access.MessageMaskedDestination},
		{"download.direct", "true", access.MessageMaskedDestination},
		{"audit.retention", "90d", record},
		{"audit.seal-interval", "1d", record},
		{"audit.reads", "counted", record},
		{"delete.grace", "0d", record},
		{"events.retention", "1d", record},
		{"key.default-lifetime", "3650d", trust},
		{"receiver.bind-addresses", "0.0.0.0", trust},
		{"qr.caller-associations", "64", trust},
		{"qr.caller-finds-per-minute", "10000", trust},
		{"storage.s3-endpoints", "https://agent.example", access.MessageMaskedDestination},
		{"retention.shorten-notice", "1d", safeguard},
		{"retention.max-per-pass", "100000", safeguard},
		{"retention.max-clock-step", "30d", safeguard},
		{"deid.change-trial-studies", "1", safeguard},
		{"scrub.interval", "0", safeguard},
		{"scrub.archive-sample", "0%", safeguard},
		{"replica.repair", "manual", safeguard},
		{"storage.reserve", "0", safeguard},
		{"backup.interval", "0", safeguard},
		{"backup.time", "03:00", safeguard},
		{"backup.zone", "UTC", safeguard},
		{"backup.keep", "1", safeguard},
		{"backup.directory", "", access.MessageMaskedDestination},
	}
	var tcs []tcase
	for _, s := range cases {
		tcs = append(tcs,
			tcase{name: "set " + s.name, as: masked, call: set(installation(), s.name, s.value), code: connect.CodePermissionDenied, msg: s.msg},
			tcase{name: "unset " + s.name, as: masked, call: unset(installation(), s.name), code: connect.CodePermissionDenied, msg: s.msg})
	}
	tcs = append(tcs,
		tcase{name: "a tenant's networks by a masked tenant admin", as: maskedLab, call: set(tenantScope("lab1"), "access.tenant-networks", "198.51.100.0/24"),
			code: connect.CodePermissionDenied, msg: trust},
		tcase{name: "a tenant's import roots by a masked installation admin", as: masked, call: set(tenantScope("lab1"), "import.allowed-roots", ""),
			code: connect.CodePermissionDenied, msg: trust},
		tcase{name: "a tenant's receiver ports by a masked installation admin", as: masked, call: set(tenantScope("lab1"), "receiver.ports", "104"),
			code: connect.CodePermissionDenied, msg: trust},
		tcase{name: "a limit of work stays the key's", as: masked, call: set(installation(), "job.failures-kept", "500")},
	)
	f.run(t, tcs)
	for _, name := range []string{"access.trusted-proxies", "access.denied-networks", "sender.allow-plain-http", "key.max-lifetime"} {
		got := mustCall[*v1.GetSettingResponse](t, "get "+name, call(f.as(local).settings.GetSetting,
			&v1.GetSettingRequest{Name: name, Scope: installation()}))
		if got.GetSetting().GetSource() != v1.SettingSource_SETTING_SOURCE_BUILT_IN {
			t.Errorf("%s holds a value after the masked key's refused change: %v", name, got.GetSetting())
		}
	}
}
