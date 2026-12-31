// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"context"
	"fmt"
	"strings"

	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// A naming rule that puts a value identifying a person into labels is
// refused when it is set, unless a person allows it. A restore brings the
// rules back as rows and judges none, so a rule allowed then, or stored
// before the refusal existed, is back with nobody told. The report lists
// them. Nothing is changed: a rule may be meant.

// IdentifyingRule is one naming rule of a receiver whose labels hold values
// that identify a person.
type IdentifyingRule struct {
	// Receiver is the receiver's name.
	Receiver string
	// ArchiveRule names the archive rule, of the rule set the receiver
	// runs, whose naming rule this is; empty for the receiver's own.
	ArchiveRule string
	// Placeholders are those that identify, as naming.Rule.Identifying
	// names them: never a value. Empty when Unread says why.
	Placeholders []string
	// Unread says why the receiver's rule set could not be read, so its
	// naming rules are not judged.
	Unread string
}

// identifyingRules returns the naming rules of the tenant's receivers that
// put identifying values into labels, judged as a change of a rule is
// (tenant.Receiver.IdentifyingLabels): each receiver's own, then those of
// the archive rules of the rule set it runs, the receivers in order of
// name. A rule set that cannot be read is listed as not judged and does not
// stop the run, which only reports here.
func identifyingRules(ctx context.Context, p tenant.Pipeline) ([]IdentifyingRule, error) {
	receivers, err := listAll(ctx, p.ListReceivers)
	if err != nil {
		return nil, err
	}
	routing, routes := p.(tenant.Routing)
	var out []IdentifyingRule
	for _, r := range receivers {
		if names := r.IdentifyingLabels(); len(names) > 0 {
			out = append(out, IdentifyingRule{Receiver: r.Name, Placeholders: names})
		}
		if !routes {
			continue
		}
		rs, err := routing.RuleSet(ctx, r.Name, 0)
		switch {
		case fault.KindOf(err) == fault.NotFound:
			// The receiver runs no rule set.
			continue
		case err != nil:
			out = append(out, IdentifyingRule{Receiver: r.Name, Unread: fault.Message(err)})
			continue
		}
		for _, a := range rs.Archive {
			if a.Naming == nil {
				continue
			}
			with := r
			with.Naming = a.Naming
			if names := with.IdentifyingLabels(); len(names) > 0 {
				out = append(out, IdentifyingRule{Receiver: r.Name, ArchiveRule: a.Name, Placeholders: names})
			}
		}
	}
	return out, nil
}

// identifyingText returns the lines that list a tenant's naming rules with
// identifying labels, what that means and the commands that show and change
// them; "" when there is none.
func identifyingText(tenantName string, rules []IdentifyingRule) string {
	if len(rules) == 0 {
		return ""
	}
	var b strings.Builder
	c := output.Clean
	b.WriteString("  naming rules that put identifying values (PS3.15 Table E.1-1) into labels as received; nothing was changed:\n")
	for _, x := range rules {
		who := "receiver " + c(x.Receiver)
		if x.ArchiveRule != "" {
			who += ", archive rule " + c(x.ArchiveRule)
		}
		if x.Unread != "" {
			fmt.Fprintf(&b, "    %s: its rule set could not be read, so it is NOT judged: %s\n", who, c(x.Unread))
			continue
		}
		plain := make([]string, len(x.Placeholders))
		for i, n := range x.Placeholders {
			plain[i], _ = naming.PlaceholderForms(n)
		}
		fmt.Fprintf(&b, "    %s: %s\n", who, c(strings.Join(plain, ", ")))
	}
	t := c(tenantName)
	fmt.Fprintf(&b, "    Labels are never withheld: every key that lists the archive, a masked key's too, reads these values, and so do\n"+
		"    the logs, events, audit entries and webhooks. Once the server runs, show a receiver's rule with\n"+
		"    nopacs receiver show %s RECEIVER (an archive rule's: nopacs route get %s RECEIVER) and change it with\n"+
		"    nopacs receiver update %s RECEIVER --naming-patient T --naming-study T --naming-series T, a hashed\n"+
		"    placeholder such as {#PatientID} in place of the plain one (an archive rule's: nopacs route create).\n"+
		"    A new rule labels what arrives from then on; labels already made stay.\n", t, t, t)
	return b.String()
}
