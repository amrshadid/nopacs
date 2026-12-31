// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// checkRuleSetLabels judges the naming rule of each archive rule of rs as
// the receiver's own rule is judged when it changes: a study an archive
// rule chooses is labeled by that rule (tenant.Receiver.NamingRuleFor), so
// a rule set is another way into the labels. A masked key is refused any
// plain placeholder (maskedPlainNaming), and a rule that puts a value
// identifying a person into labels as received is refused unless allow
// says a person meant it (checkIdentifyingLabels). It returns the
// placeholders allow let through, each as "RULE: PLACEHOLDER", for the
// audit entry.
func checkRuleSetLabels(d access.Decision, rcv tenant.Receiver, rs tenant.RuleSet, allow bool) ([]string, error) {
	var out []string
	for _, a := range rs.Archive {
		if a.Naming == nil {
			continue
		}
		// The archive rule's naming read as the receiver reads its own: with
		// its import's parts, under its namespace.
		withRule := rcv
		withRule.Naming = a.Naming
		// As at the receiver's own rule: at a receiver that de-identifies a
		// plain placeholder is refused to every key alike, by the rule set's
		// own check (tenant.Receiver.CheckRuleSet), so a masked key learns
		// no more than an admin does there.
		if !rcv.Deidentifies() {
			if err := maskedPlainNaming(d, withRule); err != nil {
				return nil, err
			}
		}
		names := withRule.IdentifyingLabels()
		if len(names) == 0 {
			continue
		}
		if !allow {
			return nil, identifyingRefusal("rule_set: archive rule "+a.Name+": the naming rule", names)
		}
		for _, n := range names {
			out = append(out, a.Name+": "+n)
		}
	}
	return out, nil
}

// ruleSetNames says whether any archive rule of rs carries a naming rule of
// its own, the only case checkRuleSetLabels needs the receiver for.
func ruleSetNames(rs tenant.RuleSet) bool {
	for _, a := range rs.Archive {
		if a.Naming != nil {
			return true
		}
	}
	return false
}
