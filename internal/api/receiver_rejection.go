// SPDX-License-Identifier: Apache-2.0

package api

import (
	"google.golang.org/protobuf/types/known/durationpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// rejectionPolicyValues returns the rejection policy a request's DIMSE or
// stow receiver gives (receiver.proto, RejectionPolicy), nil for none; the
// rules of the policy as a whole are tenant.Receiver.Validate's. at names
// the block in a refusal ("receiver.dimse.rejections").
func rejectionPolicyValues(at string, pm *v1.RejectionPolicy) (*tenant.RejectionPolicy, error) {
	if pm == nil {
		return nil, nil
	}
	if len(pm.GetCallers()) > tenant.MaxRejectionCallers {
		return nil, invalid(at+".callers", "holds at most 64 callers")
	}
	p := &tenant.RejectionPolicy{Callers: append([]string{}, pm.GetCallers()...), Scope: tenant.ScopeReceiver,
		BeforeStorage: tenant.DefaultBeforeStorage}
	if len(pm.GetTitles()) > len(rejectionTitles) {
		return nil, invalid(at+".titles", "names each title at most once")
	}
	for _, t := range pm.GetTitles() {
		title, ok := mapKey(rejectionTitles, t)
		if !ok {
			return nil, invalid(at+".titles", "names titles the contract defines")
		}
		p.Titles = append(p.Titles, title)
	}
	switch pm.GetScope() {
	case v1.RejectionScope_REJECTION_SCOPE_UNSPECIFIED, v1.RejectionScope_REJECTION_SCOPE_RECEIVER:
	case v1.RejectionScope_REJECTION_SCOPE_TENANT:
		p.Scope = tenant.ScopeTenant
	default:
		return nil, invalid(at+".scope", "is a scope the contract defines")
	}
	if b := pm.GetBeforeStorage(); b != nil {
		if b.CheckValid() != nil || b.GetNanos() != 0 || b.AsDuration() < 0 || b.AsDuration() > tenant.MaxBeforeStorage {
			return nil, invalid(at+".before_storage", "is a whole number of seconds from 0 to 24 hours")
		}
		p.BeforeStorage = b.AsDuration()
	}
	return p, nil
}

// rejectionPolicyMessage returns a receiver's rejection policy as the
// contract answers it; nil for none.
func rejectionPolicyMessage(p *tenant.RejectionPolicy) *v1.RejectionPolicy {
	if p == nil {
		return nil
	}
	m := &v1.RejectionPolicy{Callers: append([]string{}, p.Callers...), Scope: rejectionScopes[p.ScopeOrDefault()],
		BeforeStorage: durationpb.New(p.BeforeStorage)}
	for _, t := range p.Titles {
		m.Titles = append(m.Titles, rejectionTitles[t])
	}
	return m
}

// maskedRejections refuses a masked key a receiver whose rejection policy
// it would set or change: a note that hides data is a delete, and a key
// that may not see every row may not let a peer delete them.
func maskedRejections(d access.Decision, stored *tenant.Receiver, result tenant.Receiver) error {
	if !d.Masked() {
		return nil
	}
	var before *tenant.RejectionPolicy
	if stored != nil {
		before = stored.RejectionsOf()
	}
	if before.Equal(result.RejectionsOf()) {
		return nil
	}
	return fault.New(fault.Denied, "a masked key may not set a receiver's rejection policy")
}
