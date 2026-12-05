// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/master"
)

// testListSettingDefinitions guards ListSettingDefinitions: reader on the
// scope; every setting the server knows, ordered by name, with what it says
// of itself (form, range, choices, off value, meaning, who may set it,
// secret) from the one list; the installation's value and, on a tenant, the
// tenant's own, with the source that applies; the roots' paths shown to an
// installation admin only; the entry in the scope's log.
func testListSettingDefinitions(t *testing.T) {
	f := settingsFixture(t)
	call(f.as(f.instAdmin).settings.SetSetting, &v1.SetSettingRequest{Setting: &v1.Setting{Name: testRetention, Scope: installation(), Value: "100d"}})
	call(f.as(f.lab1Admin).settings.SetSetting, &v1.SetSettingRequest{Setting: &v1.Setting{Name: testRetention, Scope: tenantScope("lab1"), Value: "5d"}})
	list := func(s *v1.Scope) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.settings.ListSettingDefinitions, &v1.ListSettingDefinitionsRequest{Scope: s})
		}
	}
	byName := func(o outcome) map[string]*v1.SettingDefinition {
		out := map[string]*v1.SettingDefinition{}
		prev := ""
		for _, d := range o.res.(*v1.ListSettingDefinitionsResponse).GetDefinitions() {
			if d.GetName() <= prev {
				t.Errorf("%s after %s: not ordered by name", d.GetName(), prev)
			}
			prev = d.GetName()
			out[d.GetName()] = d
		}
		return out
	}
	f.run(t, []tcase{
		{name: "no key", as: nobody, call: list(installation()), code: connect.CodeUnauthenticated},
		{name: "installation, just below the role", as: f.noGrant, call: list(installation()), code: connect.CodePermissionDenied},
		{name: "installation, at the role", as: f.instReader, call: list(installation()),
			audit: &wantAudit{outcome: master.OutcomeDone, details: map[string]string{"scope": "installation"}},
			check: func(t *testing.T, o outcome) {
				defs := byName(o)
				if len(defs) != len(settings.Builtin())+4 {
					t.Errorf("%d definitions, want every setting the server knows", len(defs))
				}
				lt := defs[settings.KeyDefaultLifetime]
				if lt.GetForm() != v1.SettingForm_SETTING_FORM_DURATION || lt.GetMinimum() != "1h" || lt.GetMaximum() != "3650d" || lt.GetDefaultValue() != "90d" ||
					lt.GetMeaning() == "" || lt.GetTenantOverride() || lt.GetSource() != builtIn || lt.GetInstallationValueSet() {
					t.Errorf("key.default-lifetime: %v", lt)
				}
				if r := defs["replica.repair"]; r.GetForm() != v1.SettingForm_SETTING_FORM_CHOICE || len(r.GetChoices()) != 2 {
					t.Errorf("replica.repair: %v", r)
				}
				if r := defs["scrub.interval"]; !r.GetHasOffValue() || r.GetOffValue() != "0" || r.GetOffMeaning() != "never" {
					t.Errorf("scrub.interval: %v", r)
				}
				// The settings a masked key is refused say so, from the
				// registry's one list; the others do not.
				for name, d := range defs {
					if want := settings.MaskedRefusal(name) != settings.MaskedNone; d.GetRefusedToMasked() != want {
						t.Errorf("%s: refused_to_masked %v, want %v", name, d.GetRefusedToMasked(), want)
					}
				}
				for _, name := range []string{settings.QuotaBytes, settings.QuotaInstances, settings.DeidBaseProfile, settings.WorklistKeep,
					settings.WorklistExpire, settings.ReceiverAllowAsReceived} {
					if !defs[name].GetRefusedToMasked() {
						t.Errorf("%s is not refused to a masked key", name)
					}
				}
				if defs[settings.QuotaWarn].GetRefusedToMasked() {
					t.Error("quota.warn is refused to a masked key")
				}
				if r := defs[settings.StorageDirectoryRoots]; !r.GetSecret() {
					t.Errorf("the directory roots are not marked secret: %v", r)
				}
				if r := defs[testRetention]; r.GetInstallationValue() != "100d" || !r.GetInstallationValueSet() || r.GetSource() != fromInst || r.GetTenantValueSet() {
					t.Errorf("test.retention on the installation: %v", r)
				}
			}},
		{name: "tenant, at the role", as: f.lab1Reader, call: list(tenantScope("lab1")),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, details: map[string]string{"scope": "tenant/lab1"}},
			check: func(t *testing.T, o outcome) {
				defs := byName(o)
				if r := defs[testRetention]; r.GetTenantValue() != "5d" || !r.GetTenantValueSet() || r.GetInstallationValue() != "100d" || r.GetSource() != fromTen || !r.GetTenantOverride() {
					t.Errorf("test.retention on the tenant: %v", r)
				}
				if r := defs[settings.ReceiverPorts]; !r.GetSetByInstallation() || !r.GetTenantOnly() {
					t.Errorf("receiver.ports: %v", r)
				}
			}},
		{name: "tenant, just below the role", as: f.noGrant, call: list(tenantScope("lab1")), code: connect.CodePermissionDenied},
		{name: "no scope", as: f.instReader, call: list(nil), code: connect.CodeInvalidArgument, msg: "scope"},
		{name: "a tenant that is not ready", as: local, call: list(tenantScope("down")), code: connect.CodeUnavailable, audit: inMasterRerouted("down")},
	})
}
