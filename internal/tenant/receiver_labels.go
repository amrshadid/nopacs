// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/deid/profile"
)

// IdentifyingLabels returns the placeholders of r's naming rule that put a
// value identifying a person into its labels as received
// (naming.Rule.Identifying, judged by PS3.15 Table E.1-1 through
// profile.Identifies). None for a receiver that de-identifies, whose rule
// may hold no plain placeholder at all (Validate), nor for a rule that does
// not parse, which Validate refuses. The naming rule of an archive rule is
// judged by setting it as r.Naming first. It is what a change of a rule is
// refused for and what a restore's report lists, so the two never disagree.
func (r Receiver) IdentifyingLabels() []string {
	if r.Deidentifies() || r.Naming == nil {
		return nil
	}
	rule, err := r.NamingRule()
	if err != nil {
		return nil
	}
	return rule.Identifying(func(t naming.Tag) bool { return profile.Identifies(uint32(t)) })
}
