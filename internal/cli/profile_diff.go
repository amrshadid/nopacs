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
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// newProfileDiff builds "profile diff".
func (a *app) newProfileDiff() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "diff <tenant> <name>[@<version>] <name>[@<version>]",
		Short: "Show what changes from one version to another",
		Long: `Show what changes from the first version to the second (either may be of another
profile; without @VERSION, the latest): the bases added and removed, the
defaults, each rule added, removed or changed, each text list added, removed
or changed (its version, number of terms and checksum on each side, never a
term), and the effect: for each selector with its conditions, the action
that wins before and after. Equal
checksums treat every file alike, and no effect is listed. The effect is judged
rule against rule; "profile try" over sample files shows it element by element.`,
		Example: `  nopacs profile diff lab1 research@1 research@2
  nopacs profile diff lab1 research strict --json`,
		Args: exactArgs(3),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			from, err := parseVersionArg(args[1])
			if err != nil {
				return err
			}
			to, err := parseVersionArg(args[2])
			if err != nil {
				return err
			}
			req := &v1.DiffProfileVersionsRequest{Tenant: args[0], Name: from.Name, FromVersion: from.Version, ToVersion: to.Version}
			if to.Name != from.Name {
				req.ToName = to.Name
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.DiffProfileVersionsResponse, error) {
				return c.Profiles.DiffProfileVersions(ctx, req)
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error { return a.diffText(w, res) })
		}),
	}
	return cmd
}

// diffText writes a comparison for a person.
func (a *app) diffText(w io.Writer, res *v1.DiffProfileVersionsResponse) error {
	name := func(v *v1.ProfileVersion) string { return v.GetName() + "@" + strconv.Itoa(int(v.GetVersion())) }
	same := "no"
	if res.GetSameEffect() {
		same = "yes: every file is treated alike"
	}
	unnamed := func(u v1.UnnamedElements) string {
		return strings.ToLower(strings.TrimPrefix(u.String(), "UNNAMED_ELEMENTS_"))
	}
	pairs := []output.Pair{
		{Label: "From", Value: name(res.GetFrom()) + " (" + res.GetFrom().GetChecksum()[:min(12, len(res.GetFrom().GetChecksum()))] + ")"},
		{Label: "To", Value: name(res.GetTo()) + " (" + res.GetTo().GetChecksum()[:min(12, len(res.GetTo().GetChecksum()))] + ")"},
		{Label: "Same effect", Value: same},
		{Label: "Bases added", Value: output.Dash(strings.Join(res.GetBasesAdded(), ", "))},
		{Label: "Bases removed", Value: output.Dash(strings.Join(res.GetBasesRemoved(), ", "))},
	}
	if res.GetUnnamedFrom() != res.GetUnnamedTo() {
		pairs = append(pairs, output.Pair{Label: "Unnamed elements", Value: unnamed(res.GetUnnamedFrom()) + " -> " + unnamed(res.GetUnnamedTo())})
	}
	if res.GetDateShiftDaysFrom() != res.GetDateShiftDaysTo() {
		pairs = append(pairs, output.Pair{Label: "Largest date shift", Value: strconv.Itoa(int(res.GetDateShiftDaysFrom())) + " -> " + strconv.Itoa(int(res.GetDateShiftDaysTo())) + " days"})
	}
	if res.GetBasesReordered() {
		pairs = append(pairs, output.Pair{Label: "Bases reordered", Value: "yes: a later base's rule wins over an earlier's"})
	}
	if res.GetUnlistedChange() {
		pairs = append(pairs, output.Pair{Label: "Unlisted change", Value: "yes: the versions differ in what this comparison does not itemize; try them on files"})
	}
	if n := res.GetPixelRulesChanged(); n > 0 {
		pairs = append(pairs, output.Pair{Label: "Pixel rules changed", Value: strconv.Itoa(int(n))})
	}
	if err := output.Details(w, a.style(), pairs); err != nil {
		return err
	}
	if len(res.GetTextLists()) > 0 {
		// A list is shown by its summaries on each side; its terms never.
		side := func(s *v1.TextListSummary) string {
			if s == nil {
				return "-"
			}
			sum := s.GetSha256()[:min(12, len(s.GetSha256()))]
			if sum == "" {
				sum = "checksum withheld"
			}
			return "v" + strconv.Itoa(int(s.GetVersion())) + ", " + strconv.Itoa(int(s.GetTerms())) + " terms, " + sum
		}
		rows := [][]string{}
		for _, l := range res.GetTextLists() {
			change := strings.ToLower(strings.TrimPrefix(l.GetChange().String(), "PROFILE_CHANGE_"))
			rows = append(rows, []string{change, output.Clean(l.GetName()), side(l.GetFrom()), side(l.GetTo())})
		}
		_, _ = fmt.Fprintln(w, "\nText lists (terms not shown):")
		if err := output.Table(w, a.style(), []string{"CHANGE", "LIST", "FROM", "TO"}, rows); err != nil {
			return err
		}
	}
	if len(res.GetRules()) > 0 {
		rows := [][]string{}
		for _, r := range res.GetRules() {
			change := strings.ToLower(strings.TrimPrefix(r.GetChange().String(), "PROFILE_CHANGE_"))
			rule := r.GetTo()
			if rule == nil {
				rule = r.GetFrom()
			}
			origin := r.GetOrigin()
			if origin == "" {
				origin = "own"
			}
			rows = append(rows, []string{change, origin, output.Dash(rule.GetName()), selectorWords(rule.GetSelector()), actionOrDash(r.GetFrom()), actionOrDash(r.GetTo())})
		}
		_, _ = fmt.Fprintln(w, "\nRules:")
		if err := output.Table(w, a.style(), []string{"CHANGE", "ORIGIN", "NAME", "SELECTOR", "FROM", "TO"}, rows); err != nil {
			return err
		}
		if n := res.GetRulesOmitted(); n > 0 {
			_, _ = fmt.Fprintf(w, "(%d more rules not shown)\n", n)
		}
	}
	if len(res.GetEffects()) > 0 {
		rows := [][]string{}
		for _, e := range res.GetEffects() {
			sel := selectorWords(e.GetSelector())
			if n := len(e.GetWhen()); n > 0 {
				sel += " when " + strconv.Itoa(n) + " condition(s)"
			}
			from, to := "-", "-"
			if e.GetOrderChanged() {
				from, to = "rules of different conditions", "win in another order"
			}
			if e.GetFrom() != nil {
				from = ruleActionWords(e.GetFrom())
			}
			if e.GetTo() != nil {
				to = ruleActionWords(e.GetTo())
			}
			rows = append(rows, []string{sel, from, to})
		}
		_, _ = fmt.Fprintln(w, "\nEffect:")
		if err := output.Table(w, a.style(), []string{"SELECTOR", "FROM", "TO"}, rows); err != nil {
			return err
		}
		if n := res.GetEffectsOmitted(); n > 0 {
			_, _ = fmt.Fprintf(w, "(%d more changes of effect not shown)\n", n)
		}
	}
	return nil
}

// actionOrDash writes a rule's action, or a dash for no rule.
func actionOrDash(r *v1.ProfileRule) string {
	if r == nil {
		return "-"
	}
	return ruleActionWords(r.GetAction())
}
