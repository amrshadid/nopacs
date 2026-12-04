// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"testing"
	"time"

	connect "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/master"
)

// maskedDecision is the audit entry of a masked key refused a person's
// decision by the check: in the installation's log, refused, marked.
func maskedDecision(reason string) *wantAudit {
	return &wantAudit{outcome: master.OutcomeRefused, reason: reason, details: map[string]string{access.DetailMasked: "true"}}
}

// TestMaskedKeyMayNotLetIdentifiedDataIn guards that a masked key, even an
// admin's on the tenant or the installation, is refused what decides
// whether or how identified data enters the archive: a receiver added that
// keeps files as received, a receiver's profile cleared, a profile change
// forced past its trial, a rule set activated by force, a held file
// released through a profile it names, and the setting that lets a tenant
// keep files as received. The same requests by a key that is not masked
// get past the check.
func TestMaskedKeyMayNotLetIdentifiedDataIn(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	f.receiving(t)
	maskedLab, _ := f.maskedKey(f.onTenant("lab1", master.RoleAdmin))
	maskedInst, _ := f.maskedKey(onInstallation(master.RoleAdmin))
	updateReceiver := func(req *v1.UpdateReceiverRequest) func(clients) outcome {
		return func(c clients) outcome { req.Tenant = "lab1"; return call(c.receivers.UpdateReceiver, req) }
	}
	identified := maskedDecision("identified data")
	f.run(t, []tcase{
		{name: "a receiver added as received", as: maskedLab, call: createReceiver("lab1", dimseReceiver("scanner2", "main", 11120)),
			code: connect.CodePermissionDenied, msg: access.MessageMaskedIdentified, audit: identified},
		{name: "a receiver's profile cleared", as: maskedLab,
			call: updateReceiver(&v1.UpdateReceiverRequest{Receiver: &v1.Receiver{Name: "scanner1"}, UpdateMask: mask("deidentification")}),
			code: connect.CodePermissionDenied, msg: access.MessageMaskedIdentified, audit: identified},
		{name: "a receiver update as received", as: maskedLab,
			call: updateReceiver(&v1.UpdateReceiverRequest{Receiver: &v1.Receiver{Name: "scanner1", Deidentification: &v1.Receiver_AsReceived{AsReceived: &v1.AsReceived{}}},
				UpdateMask: mask("deidentification")}),
			code: connect.CodePermissionDenied, msg: access.MessageMaskedIdentified},
		{name: "a change forced past a trial", as: maskedLab,
			call: updateReceiver(&v1.UpdateReceiverRequest{Receiver: &v1.Receiver{Name: "scanner1", QuietPeriod: seconds(120)}, UpdateMask: mask("quiet_period"),
				Force: true, ForceReason: "no trial"}),
			code: connect.CodePermissionDenied, msg: access.MessageMaskedIdentified},
		{name: "a rule set activated by force", as: maskedLab, call: func(c clients) outcome {
			return call(c.routes.CreateRuleSet, &v1.CreateRuleSetRequest{Tenant: "lab1", Receiver: "scanner1", RuleSet: &v1.RuleSet{}, Activate: true, Force: true, ForceReason: "r"})
		}, code: connect.CodePermissionDenied, msg: access.MessageMaskedIdentified},
		{name: "a held file released through a profile", as: maskedLab, call: func(c clients) outcome {
			return call(c.quarantine.ReleaseQuarantinedFile, &v1.ReleaseQuarantinedFileRequest{Tenant: "lab1", Id: "q-0001", Mode: v1.ReleaseMode_RELEASE_MODE_AS_IS,
				Profile: &v1.ProfileVersionRef{Name: "basic", Version: 1}})
		}, code: connect.CodePermissionDenied, msg: access.MessageMaskedIdentified},
		{name: "receiver.allow-as-received by a masked installation admin", as: maskedInst, call: func(c clients) outcome {
			return call(c.settings.SetSetting, &v1.SetSettingRequest{Setting: &v1.Setting{Name: "receiver.allow-as-received", Scope: tenantScope("lab1"), Value: "true"}})
		}, code: connect.CodePermissionDenied, msg: access.MessageMaskedIdentified},
		// A key that is not masked passes the check with the same requests.
		{name: "a receiver's quiet period, not forced, by the masked key", as: maskedLab,
			call: updateReceiver(&v1.UpdateReceiverRequest{Receiver: &v1.Receiver{Name: "scanner1", QuietPeriod: seconds(120)}, UpdateMask: mask("quiet_period")})},
		{name: "a receiver added as received by a person", as: f.lab1Admin, call: createReceiver("lab1", dimseReceiver("scanner2", "main", 11120))},
	})
}

// TestMaskedKeyMayNotRemoveATenant guards that removing a tenant, a loss
// only the host's operator can take back, is refused to a masked key that
// is admin on the installation.
func TestMaskedKeyMayNotRemoveATenant(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.tenant("lab2")
	masked, _ := f.maskedKey(onInstallation(master.RoleAdmin))
	f.run(t, []tcase{
		{name: "a masked installation admin", as: masked, call: func(c clients) outcome {
			return call(c.tenants.DeleteTenant, &v1.DeleteTenantRequest{Name: "lab2", ConfirmName: "lab2"})
		}, code: connect.CodePermissionDenied, msg: access.MessageMaskedDecision, audit: maskedDecision("only a person")},
	})
}

// TestMaskedKeyActsOnlyOnMaskedKeys guards a masked key's power over keys
// and grants: it may change another masked key's grants (never to admin),
// rules, expiry and revocation, and revoke itself; it is refused a key that
// is not masked, its own grants, rules and expiry, and giving admin. This
// holds for a masked installation admin and a masked tenant admin alike,
// and each refusal is recorded.
func TestMaskedKeyActsOnlyOnMaskedKeys(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	maskedInst, maskedInstID := f.maskedKey(onInstallation(master.RoleAdmin))
	maskedLab, _ := f.maskedKey(f.onTenant("lab1", master.RoleAdmin))
	_, otherMaskedID := f.maskedKey()
	_, plainID := f.key()
	grant := func(id string, s *v1.Scope, r v1.Role) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.access.SetGrant, &v1.SetGrantRequest{KeyId: id, Scope: s, Role: r})
		}
	}
	ungrant := func(id string, s *v1.Scope) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.access.UnsetGrant, &v1.UnsetGrantRequest{KeyId: id, Scope: s})
		}
	}
	rules := func(id string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.access.SetKeyRules, &v1.SetKeyRulesRequest{Id: id, Networks: []string{"10.0.0.0/8"}})
		}
	}
	extend := func(id string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.access.ExtendKey, &v1.ExtendKeyRequest{Id: id, ExpireTime: timestamppb.New(time.Now().Add(48 * time.Hour))})
		}
	}
	revoke := func(id string) func(clients) outcome {
		return func(c clients) outcome { return call(c.access.RevokeKey, &v1.RevokeKeyRequest{Id: id}) }
	}
	keys := maskedDecision("not masked")
	denied := func(name string, as caller, fn func(clients) outcome) tcase {
		return tcase{name: name, as: as, call: fn, code: connect.CodePermissionDenied, msg: access.MessageMaskedKeys}
	}
	f.run(t, []tcase{
		{name: "a person's key given a grant", as: maskedInst, call: grant(plainID, tenantScope("lab1"), v1.Role_ROLE_READER),
			code: connect.CodePermissionDenied, msg: access.MessageMaskedKeys, audit: keys},
		denied("admin given to a masked key", maskedInst, grant(otherMaskedID, tenantScope("lab1"), v1.Role_ROLE_ADMIN)),
		denied("its own grant", maskedInst, grant(maskedInstID, tenantScope("lab1"), v1.Role_ROLE_READER)),
		denied("a person's grant removed", maskedInst, ungrant(plainID, tenantScope("lab1"))),
		denied("a person's key's rules", maskedInst, rules(plainID)),
		denied("its own rules", maskedInst, rules(maskedInstID)),
		denied("a person's key extended", maskedInst, extend(plainID)),
		denied("a person's key revoked", maskedInst, revoke(plainID)),
		denied("a tenant admin: a person's key given a grant", maskedLab, grant(plainID, tenantScope("lab1"), v1.Role_ROLE_READER)),
		denied("a tenant admin: a person's grant removed", maskedLab, ungrant(plainID, tenantScope("lab1"))),
		// What a masked key may do.
		{name: "a masked key given reader", as: maskedInst, call: grant(otherMaskedID, tenantScope("lab1"), v1.Role_ROLE_READER)},
		{name: "a tenant admin: a masked key given operator", as: maskedLab, call: grant(otherMaskedID, tenantScope("lab1"), v1.Role_ROLE_OPERATOR)},
		{name: "a masked key's grant removed", as: maskedInst, call: ungrant(otherMaskedID, tenantScope("lab1"))},
		{name: "a masked key's rules", as: maskedInst, call: rules(otherMaskedID)},
		{name: "a masked key revoked", as: maskedInst, call: revoke(otherMaskedID)},
		{name: "a masked key revokes itself", as: maskedInst, call: revoke(maskedInstID)},
	})
	// The person's key is untouched.
	if k, err := f.master.Key(ctx, plainID); err != nil || !k.Revoked.IsZero() || len(k.Rules.Networks) > 0 {
		t.Errorf("the person's key changed: %+v %v", k, err)
	}
}
