// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/cli/ruleset"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file is what the route commands do for a rule set's discard rules,
// which drop files as they arrive: how the rules and what they dropped are
// shown, and the question asked before a receiver starts to drop anything.

// discardUsage is the usage of --yes on the commands that activate.
const discardUsage = "run a version with discard rules without showing what they would have dropped of the latest studies and asking"

// discardNames are the names of the rule set's discard rules.
func discardNames(rs *v1.RuleSet) []string {
	out := make([]string, 0, len(rs.GetDiscardRules()))
	for _, d := range rs.GetDiscardRules() {
		out = append(out, d.GetName())
	}
	return out
}

// discardTable writes a rule set's discard rules, and nothing for one with
// none, which is most of them.
func (a *app) discardTable(w io.Writer, rs *v1.RuleSet) error {
	if len(rs.GetDiscardRules()) == 0 {
		return nil
	}
	rows := make([][]string, 0, len(rs.GetDiscardRules()))
	for i, d := range rs.GetDiscardRules() {
		rows = append(rows, []string{strconv.Itoa(i + 1), d.GetName(), output.Clean(d.GetWhen()), output.Clean(d.GetReason())})
	}
	if _, err := fmt.Fprintln(w, "\nDiscard rules (each file by itself; the first that holds drops it, for good):"); err != nil {
		return err
	}
	return output.Table(w, a.style(), []string{"#", "RULE", "WHEN", "REASON"}, rows)
}

// confirmDiscards asks before a receiver runs a version with discard rules:
// it shows what they would have dropped of the receiver's latest studies, on
// standard error, and has the receiver's name typed. A dropped file cannot
// be had back, so --yes alone skips it, and without a terminal nothing is
// activated.
func (a *app) confirmDiscards(ctx context.Context, c *client.Client, cmd *cobra.Command, tenant string, rs *v1.RuleSet, yes bool) error {
	if yes || len(rs.GetDiscardRules()) == 0 {
		return nil
	}
	receiver, version := rs.GetReceiver(), rs.GetVersion()
	if a.env.Stdin != nil && a.terminal() {
		res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.DryRunRoutesResponse, error) {
			return c.Routes.DryRunRoutes(ctx, &v1.DryRunRoutesRequest{Tenant: tenant, Receiver: receiver, Version: version})
		})
		if err != nil {
			return err
		}
		if err := a.dryRunDiscards(a.env.Stderr, res); err != nil {
			return err
		}
	}
	return a.confirmTypedNamed(false, "the name of receiver", receiver, "activated", discardEffect(receiver, version, rs))
}

// discardEffect says what running the rule set does to files from then on.
func discardEffect(receiver string, version int32, rs *v1.RuleSet) string {
	which := "the new version"
	if version > 0 {
		which = "version " + strconv.Itoa(int(version))
	}
	return "make receiver " + receiver + " run " + which + ", which drops for good every file its discard rules hold for (" +
		strings.Join(discardNames(rs), ", ") + "), as it arrives"
}

// dryRunDiscards writes what a version's discard rules would have dropped of
// the studies of a dry run, and nothing for a version with none.
func (a *app) dryRunDiscards(w io.Writer, res *v1.DryRunRoutesResponse) error {
	if len(res.GetDiscardRules()) == 0 {
		return nil
	}
	rows := make([][]string, 0, len(res.GetDiscardRules()))
	for _, d := range res.GetDiscardRules() {
		rows = append(rows, []string{d.GetRule(), strconv.FormatInt(d.GetInstances(), 10), strconv.Itoa(int(d.GetStudies())),
			strconv.FormatInt(d.GetUnknownInstances(), 10)})
	}
	if _, err := fmt.Fprintf(w, "\nWhat the discard rules of version %d would have dropped:\n", res.GetVersion()); err != nil {
		return err
	}
	if err := output.Table(w, a.style(), []string{"RULE", "WOULD DROP", "OF STUDIES", "UNKNOWN"}, rows); err != nil {
		return err
	}
	_, err := fmt.Fprintln(w, output.DiscardSummary(res))
	return err
}

// parsePatientStudy reads PATIENT/STUDY, the labels a flag names a study by.
func parsePatientStudy(flag, s string) (patient, study string, err error) {
	parts := strings.Split(s, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", fault.New(fault.Invalid, "--"+flag+" is PATIENT/STUDY, the study's labels")
	}
	return parts[0], parts[1], nil
}

// refuseUnseenDiscards refuses an assistant's call that would make a version
// with discard rules and activate it at once: its confirmation adds --yes, so
// nobody would have been shown what the rules drop. The version is made
// without activating it, tried with "route dry-run", and activated by the
// person, whose terminal shows it.
func refuseUnseenDiscards(cc *mcpCommandCall) error {
	if v := cc.flags["activate"]; cc.path != "route create" || len(v) != 1 || v[0] != "true" {
		return nil
	}
	rs, err := ruleset.Parse("document", []byte(cc.document))
	if err != nil || len(rs.GetDiscardRules()) == 0 {
		// A document that is no rule set is refused by the command itself.
		return nil
	}
	return mcpInvalid("a version with discard rules drops files for good, so the person activates it: make it without activate, " +
		"show them route dry-run of the new version, and they run nopacs route activate")
}
