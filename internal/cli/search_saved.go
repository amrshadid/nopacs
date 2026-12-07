// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/proto"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// savedSearchHelp is what every saved-search command's help says about what a
// saved search is and who sees it, so no command leaves a person to guess.
const savedSearchHelp = `A saved search is a search kept by name in a tenant: its level, its condition,
its order and a description. "nopacs search TENANT --saved NAME" runs it. A run
is always under the key that runs it, with that key's grants and mask, never
its author's, so a saved search shows nobody anything their own key could not
find.

A saved search is private to the key that made it, and to the keys that key was
renewed into. Shared (--shared), every key with a grant on the tenant sees and
runs it; sharing, and changing or removing a shared one, needs the writer role
on the tenant. An admin of the tenant sees every saved search and may remove
any, but never changes another key's private one. Names are not secret: they
are 1 to 64 of a-z, 0-9, ".", "_" and "-", unique in the tenant, and say what
is searched for, never a value. A key that may not see original values is not
shown the condition of a search it did not write ("withheld"); it may still run
it.`

// newSearchSave builds "search save".
func (a *app) newSearchSave() *cobra.Command {
	var level, order, description, ifMatch string
	var shared, replace bool
	cmd := &cobra.Command{
		Use:   "save <tenant> <name> [<condition>] [--level instance|series|study|patient] [--order 'FIELD [desc], ...'] [--description TEXT] [--shared] [--replace [--if-match ETAG]]",
		Short: "Keep a search by name in a tenant",
		Long: `Keep a search by name: the condition, the level and the order of "nopacs search",
checked as a search checks them against the tenant's search tables as they are,
so a search the archive would refuse is refused here with the same message. The
condition is kept in its canonical form (an alias is written as its field).
Without a condition the search lists every row of its level.

` + savedSearchHelp + `

--replace changes the saved search of that name: it reads the one there now and
changes only that version, refused (exit 5) when another change came between;
--if-match ETAG changes only the version a read printed. A tenant holds at most
1000 saved searches and a key at most 100.`,
		Example: `  nopacs search save lab1 thin-mr 'Modality == "MR" and SliceThickness < 1.5' --order SeriesNumber
  nopacs search save lab1 recent-studies 'study.date last 30 days' --level study --shared --description "last month"
  nopacs search save lab1 thin-mr 'Modality == "MR" and SliceThickness < 1.0' --replace`,
		Args: rangeArgs(2, 3),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if ifMatch != "" && !replace {
				return fault.New(fault.Invalid, "--if-match goes with --replace: it names the version to replace")
			}
			lv := v1.SearchLevel_SEARCH_LEVEL_SERIES
			level = renamedLevel(level)
			if level != "" {
				var ok bool
				if lv, ok = searchLevels[level]; !ok {
					return fault.New(fault.Invalid, fmt.Sprintf("--level is instance, series, study or patient, not %q", output.Clean(level)))
				}
			}
			cond := ""
			if len(args) > 2 {
				cond = args[2]
			}
			sortBy, err := searchOrder(order)
			if err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			etag := ifMatch
			if replace && etag == "" {
				cur, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetSavedSearchResponse, error) {
					return c.Search.GetSavedSearch(ctx, &v1.GetSavedSearchRequest{Tenant: args[0], Name: args[1]})
				})
				if err != nil {
					return err
				}
				etag = cur.GetSavedSearch().GetEtag()
			}
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.SaveSearchResponse, error) {
				return c.Search.SaveSearch(ctx, &v1.SaveSearchRequest{Tenant: args[0], Name: args[1], Level: lv, Query: cond, Order: sortBy,
					Description: description, Shared: shared, Replace: replace, Etag: etag})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error {
				s := res.GetSavedSearch()
				who := "private to this key and the keys it is renewed into"
				if s.GetShared() {
					who = "shared: every key with a grant on the tenant sees and runs it"
				}
				verb := "kept"
				if replace {
					verb = "replaced"
				}
				_, err := fmt.Fprintf(w, "saved search %s of tenant %s %s (%s); run it with: nopacs search %s --saved %s\n",
					output.Clean(s.GetName()), output.Clean(args[0]), verb, who, output.Clean(args[0]), output.Clean(s.GetName()))
				return err
			})
		}),
	}
	cmd.Flags().StringVar(&level, "level", "", "what the search lists: series (default), study, patient or instance")
	cmd.Flags().StringVar(&order, "order", "", orderFlagHelp)
	cmd.Flags().StringVar(&description, "description", "", "what the search is for, in your words (at most 256 bytes)")
	cmd.Flags().BoolVar(&shared, "shared", false, "share it with every key that has a grant on the tenant (needs the writer role); without it only this key runs it")
	cmd.Flags().BoolVar(&replace, "replace", false, "change the saved search of that name instead of making one")
	addIfMatchFlag(cmd, &ifMatch)
	_ = cmd.RegisterFlagCompletionFunc("level", cobra.FixedCompletions([]string{"series", "study", "patient", "instance"}, cobra.ShellCompDirectiveNoFileComp))
	return cmd
}

// newSearchSaved builds "search saved": the list of the saved searches a key
// may see, or one of them.
func (a *app) newSearchSaved() *cobra.Command {
	var l listFlags
	cmd := &cobra.Command{
		Use:   "saved <tenant> [<name>]",
		Short: "List the saved searches of a tenant, or show one",
		Long: `List the saved searches this key may see in a tenant: its own, the shared ones,
and every one for an admin of the tenant, each with its level, its owner,
whether it is shared and when it was last changed. With a name, show that one
whole: its condition, its order and its description.

` + savedSearchHelp,
		Example: `  nopacs search saved lab1
  nopacs search saved lab1 thin-mr
  nopacs search saved lab1 --json`,
		Args: rangeArgs(1, 2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if err := l.check(); err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			if len(args) == 2 {
				res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetSavedSearchResponse, error) {
					return c.Search.GetSavedSearch(ctx, &v1.GetSavedSearchRequest{Tenant: args[0], Name: args[1]})
				})
				if err != nil {
					return err
				}
				return messageOut(a, res, func(w io.Writer) error { return a.savedDetails(w, res.GetSavedSearch()) })
			}
			items, more, err := fetchPages(ctx, l, func(ctx context.Context, size int32, token string) ([]*v1.SavedSearch, string, error) {
				res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListSavedSearchesResponse, error) {
					return c.Search.ListSavedSearches(ctx, &v1.ListSavedSearchesRequest{Tenant: args[0], PageSize: size, PageToken: token})
				})
				if err != nil {
					return nil, "", err
				}
				return res.GetSavedSearches(), res.GetNextPageToken(), nil
			})
			if err != nil {
				return err
			}
			return listOutAs(a, "savedSearches", "no saved search yet; \"nopacs search save\" keeps one", items, more, func() error {
				rows := make([][]string, 0, len(items))
				for _, s := range items {
					rows = append(rows, []string{s.GetName(), levelWordCLI(s.GetLevel()), savedOwner(s), yesNo(s.GetShared()), a.when(s.GetUpdated()), savedDescription(s)})
				}
				return a.write(func(w io.Writer) error {
					return output.Table(w, a.style(), []string{"NAME", "LEVEL", "OWNER", "SHARED", "UPDATED", "DESCRIPTION"}, rows)
				})
			})
		}),
	}
	l.add(cmd)
	return cmd
}

// newSearchUnsave builds "search unsave".
func (a *app) newSearchUnsave() *cobra.Command {
	var cf confirmFlags
	cmd := &cobra.Command{
		Use:   "unsave <tenant> <name> [--yes | --dry-run]",
		Short: "Remove a saved search",
		Long: `Remove a saved search. Nothing archived changes; the search is gone, and a page
token of a run of it no longer opens. Your own private search may be removed by
any key with a grant; a shared one needs the writer role, and an admin of the
tenant may remove any.

On a terminal the command asks for the name to be typed again; --yes skips the
question, and without a terminal --yes is required (exit 2 otherwise, nothing
sent). --dry-run says what it would do and sends nothing.`,
		Example: `  nopacs search unsave lab1 thin-mr --dry-run
  nopacs search unsave lab1 thin-mr --yes`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if ok, err := a.gate(cf, "the name of the saved search", args[1], "removed",
				fmt.Sprintf("remove the saved search %q of tenant %q", output.Clean(args[1]), output.Clean(args[0]))); !ok {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.DeleteSavedSearchResponse, error) {
				return c.Search.DeleteSavedSearch(ctx, &v1.DeleteSavedSearchRequest{Tenant: args[0], Name: args[1]})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "saved search %s of tenant %s removed\n", output.Clean(args[1]), output.Clean(args[0]))
				return err
			})
		}),
	}
	cf.add(cmd)
	return cmd
}

// levelWordCLI is a saved search's level as the command line names it; a level
// left unspecified is series.
func levelWordCLI(l v1.SearchLevel) string {
	switch l {
	case v1.SearchLevel_SEARCH_LEVEL_STUDY:
		return "study"
	case v1.SearchLevel_SEARCH_LEVEL_PATIENT:
		return "patient"
	case v1.SearchLevel_SEARCH_LEVEL_INSTANCE:
		return "instance"
	}
	return "series"
}

// savedOwner names who made a saved search: the holder of its key as the key
// named it then, else the key's id.
func savedOwner(s *v1.SavedSearch) string {
	if h := s.GetOwnerHolder(); h != "" {
		return h
	}
	return output.Dash(s.GetOwnerKeyId())
}

// savedDescription is the description for a person: the text, a dash for none,
// and "withheld" when the server did not answer it to a key that may not see
// original values (free text may hold a patient's original values).
func savedDescription(s *v1.SavedSearch) string {
	if s.GetDescriptionWithheld() {
		return output.WithheldText
	}
	return output.Dash(s.GetDescription())
}

// savedCondition is the condition of a saved search for a person: the text,
// "(every row)" when it has none, and "withheld" when the server did not answer
// it to a key that may not see original values.
func savedCondition(s *v1.SavedSearch) string {
	switch {
	case s.GetQueryWithheld():
		return output.WithheldText
	case s.GetQuery() == "":
		return "(every row of the level)"
	}
	return s.GetQuery()
}

// savedDetails writes one saved search as labeled lines.
func (a *app) savedDetails(w io.Writer, s *v1.SavedSearch) error {
	order := orderText(s.GetOrder())
	if order == "" {
		order = "(as archived)"
	}
	who := "private: this key and the keys it was renewed into"
	if s.GetShared() {
		who = "shared: every key with a grant on the tenant"
	}
	pairs := []output.Pair{
		{Label: "Name", Value: s.GetName()},
		{Label: "Level", Value: levelWordCLI(s.GetLevel())},
		{Label: "Condition", Value: savedCondition(s)},
		{Label: "Order", Value: order},
		{Label: "Description", Value: savedDescription(s)},
		{Label: "Visible to", Value: who},
		{Label: "Owner", Value: savedOwner(s)},
		{Label: "Created", Value: a.when(s.GetCreated())},
		{Label: "Updated", Value: a.when(s.GetUpdated())},
	}
	pairs = append(pairs, a.verboseOnly("Etag", s.GetEtag())...)
	return output.Details(w, a.style(), pairs)
}

// savedRunLevel says the level of the rows a saved search's run answered,
// which the search command cannot know from its arguments: the kind of the
// first row, series when the run found none.
func savedRunLevel(items []proto.Message) (v1.SearchLevel, string) {
	if len(items) > 0 {
		switch items[0].(type) {
		case *v1.Study:
			return v1.SearchLevel_SEARCH_LEVEL_STUDY, "study"
		case *v1.Patient:
			return v1.SearchLevel_SEARCH_LEVEL_PATIENT, "patient"
		case *v1.SearchInstance:
			return v1.SearchLevel_SEARCH_LEVEL_INSTANCE, "instance"
		}
	}
	return v1.SearchLevel_SEARCH_LEVEL_SERIES, "series"
}
