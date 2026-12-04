// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// commitFlags are the flags of a DIMSE receiver's storage commitment block
// (receiver.proto, StorageCommitment). The block is set whole: any of them
// gives the whole block, the ones left out off or empty, and --no-commit
// removes it.
type commitFlags struct {
	callers, destinations []string
	wait                  string
	requireTLS, protected bool
	removed               bool
}

// commitFlagNames are the flags that give the block.
var commitFlagNames = []string{"commit-caller", "commit-destination", "commit-wait", "commit-require-tls", "commit-protected"}

// add registers the flags; --no-commit on set only.
func (f *commitFlags) add(cmd *cobra.Command, forSet bool) {
	fl := cmd.Flags()
	fl.StringArrayVar(&f.callers, "commit-caller", nil, "admit to ask for storage commitment the caller written TITLE@CIDR or @CIDR, or by client certificate "+
		"(TITLE+sha256:DIGEST), as --qr-caller; any --commit-* flag sets the whole storage commitment block, the flags left out off; repeat for more; none admits nobody")
	fl.StringArrayVar(&f.destinations, "commit-destination", nil, "the name of one of the tenant's DIMSE senders a report may go to on a new association: "+
		"the one whose called AE title is the requestor's own; repeat for more")
	fl.StringVar(&f.wait, "commit-wait", "", "how long to hold a request to answer it on its own association, a number and s or m, at most 60s (default: never)")
	fl.BoolVar(&f.requireTLS, "commit-require-tls", false, "refuse a storage commitment request on plain TCP; needs the receiver's TLS")
	fl.BoolVar(&f.protected, "commit-protected", false, "commit an instance only once every replica of its storage holds it too")
	if forSet {
		fl.BoolVar(&f.removed, "no-commit", false, "remove the storage commitment block: the receiver answers no commitment request")
		for _, n := range commitFlagNames {
			cmd.MarkFlagsMutuallyExclusive("no-commit", n)
		}
	}
}

// given reports whether a flag spoke of the block.
func (f *commitFlags) given(cmd *cobra.Command) bool {
	fl := cmd.Flags()
	if fl.Lookup("no-commit") != nil && fl.Changed("no-commit") {
		return true
	}
	for _, n := range commitFlagNames {
		if fl.Changed(n) {
			return true
		}
	}
	return false
}

// block returns the block the flags give, nil for --no-commit, and false
// when no flag spoke of it.
func (f *commitFlags) block(cmd *cobra.Command) (*v1.StorageCommitment, bool, error) {
	if !f.given(cmd) {
		return nil, false, nil
	}
	if f.removed {
		return nil, true, nil
	}
	c := &v1.StorageCommitment{Destinations: nonEmpty(f.destinations), RequireTls: f.requireTLS, Protected: f.protected}
	if f.wait != "" {
		w, err := parseDuration("commit-wait", f.wait)
		if err != nil {
			return nil, true, err
		}
		c.Wait = w
	}
	if c.GetWait().AsDuration() == 0 && len(c.Destinations) == 0 {
		return nil, true, fault.New(fault.Invalid, "a storage commitment block answers on the association (--commit-wait) or to a listed sender (--commit-destination), or both; --no-commit removes it")
	}
	for _, s := range f.callers {
		rule, ok := output.ParseQRCaller(s)
		if !ok {
			return nil, true, fault.New(fault.Invalid, fmt.Sprintf("--commit-caller %q names neither a range nor a certificate; write TITLE@CIDR, @CIDR or TITLE+sha256:DIGEST: "+
				"an AE title alone may be sent by any program", output.Clean(s)))
		}
		c.Callers = append(c.Callers, rule)
	}
	return c, true, nil
}

// commitDetails returns a receiver's storage commitment block as labeled
// values; none for a receiver without one.
func commitDetails(c *v1.StorageCommitment) []output.Pair {
	if c == nil {
		return nil
	}
	callers := make([]string, 0, len(c.GetCallers()))
	for _, r := range c.GetCallers() {
		callers = append(callers, output.QRCallerText(r))
	}
	callerList := "nobody"
	if len(callers) > 0 {
		callerList = strings.Join(callers, ", ")
	}
	answered := []string{}
	if w := c.GetWait().AsDuration(); w > 0 {
		answered = append(answered, "on the association within "+w.String())
	}
	if len(c.GetDestinations()) > 0 {
		answered = append(answered, "to "+strings.Join(c.GetDestinations(), ", "))
	}
	committed := "archived"
	if c.GetProtected() {
		committed = "archived and on every replica"
	}
	pairs := []output.Pair{
		{Label: "Storage commitment", Value: "committed once " + committed},
		{Label: "Commitment callers", Value: callerList},
		{Label: "Commitment reports", Value: strings.Join(answered, ", or ")},
	}
	if c.GetRequireTls() {
		pairs = append(pairs, output.Pair{Label: "Commitment over", Value: "TLS only"})
	}
	return pairs
}
