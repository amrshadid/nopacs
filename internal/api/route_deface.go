// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// messageRuleDefaceBelowNotAdmin answers a rule set whose archive rule sets
// defacing below what its tenant requires, from a caller who is not the
// installation's admin.
const messageRuleDefaceBelowNotAdmin = "archive rule deface: the tenant's setting deface is required; only an admin on the installation, " +
	"or the local operator, turns defacing down for a rule, as only they set the tenant's setting"

// messageRuleDefaceMasked answers a rule set that changes an archive rule's
// defacing, from a masked key.
const messageRuleDefaceMasked = "a masked key may not set an archive rule's defacing"

// checkRuleSetDeface judges the defacing of the archive rules of a rule set
// the receiver is to run, as checkDeface judges a receiver's: each rule is
// compared with the rule of the same name in the version the receiver runs
// now (a rule with no such rule was DefaceFollow). A masked key may not
// change a rule's mode, since what a series keeps of a face is a
// de-identification choice; a changed mode below the tenant's required (off
// or on) is the installation admin's to set. A mode left as it was is never
// refused, so a rule set may be copied after the tenant came to require
// defacing. It reports whether the rule set is written under the guard that
// checks the installation's admin again (markGuard).
//
// When mark is set (a rule set being created), each rule's mark of who set
// its mode (tenant.ArchiveRule.DefaceByInstallation) is set too: a rule
// whose mode is the running rule's keeps that rule's mark, and a rule whose
// mode changed is marked when the caller is an admin of the installation, so
// an off or on a tenant's admin chose gives way to the tenant's required
// (tenant.EffectiveDeface). A version activated keeps the marks it was made
// with.
func (c *core) checkRuleSetDeface(ctx context.Context, d access.Decision, p tenant.Pipeline, rs *tenant.RuleSet, mark bool) (bool, error) {
	before, err := c.runningRuleDefaces(ctx, p, rs.Receiver)
	if err != nil {
		return false, err
	}
	byInstallation := byInstallationAdmin(d)
	changed := make([]tenant.DefaceMode, 0, len(rs.Archive))
	marks := false
	for i, a := range rs.Archive {
		was := before[a.Name]
		if mark {
			rs.Archive[i].DefaceByInstallation = was.ByInstallation
		}
		if was.Mode != a.Deface {
			changed = append(changed, a.Deface)
			if mark {
				rs.Archive[i].DefaceByInstallation = byInstallation && a.Deface != tenant.DefaceFollow
				marks = marks || rs.Archive[i].DefaceByInstallation
			}
		}
	}
	if len(changed) == 0 {
		return false, nil
	}
	if d.Masked() {
		return false, fault.New(fault.Denied, messageRuleDefaceMasked)
	}
	mode, err := c.values().OnTenant(p).Deface(ctx)
	if err != nil {
		return false, err
	}
	below := false
	for _, m := range changed {
		below = below || m.Below(tenant.DefaceMode(mode))
	}
	if !below {
		return marks, nil
	}
	if err := mayMark(d, messageRuleDefaceBelowNotAdmin); err != nil {
		return false, err
	}
	return true, nil
}

// runningRuleDefaces returns the defacing choice of each archive rule, by
// name, of the rule set the receiver runs; empty when it runs none or is not
// there (a receiver removed keeps its versions, and its next version has
// nothing to be compared with).
func (c *core) runningRuleDefaces(ctx context.Context, p tenant.Pipeline, receiver string) (map[string]tenant.DefaceLevel, error) {
	out := map[string]tenant.DefaceLevel{}
	rcv, err := p.Receiver(ctx, receiver)
	if fault.KindOf(err) == fault.NotFound || (err == nil && rcv.Routing.Version == 0) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	running, err := p.RuleSet(ctx, receiver, rcv.Routing.Version)
	if fault.KindOf(err) == fault.NotFound {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	for _, a := range running.Archive {
		out[a.Name] = tenant.DefaceLevel{Mode: a.Deface, ByInstallation: a.DefaceByInstallation}
	}
	return out, nil
}

// ruleDefaceGuard is the guard a rule set's write is made under: the
// installation admin's too when the rule set sets defacing below the tenant's
// requirement.
func (c *core) ruleDefaceGuard(d access.Decision, marks bool) tenant.Guard {
	if marks {
		return c.markGuard(d)
	}
	return c.adminGuard(d)
}
