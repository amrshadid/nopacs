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
	"github.com/amrshadid/nopacs/internal/fault"
)

// topicBatchMaxRows is how many rows one change of topics by search reaches
// at most.
const topicBatchMaxRows = 100000

// topicChangeSets checks the names a change by search adds and removes before
// any request: each list as "topic add" checks its names, at least one name
// in all, and none on both sides.
func topicChangeSets(add, remove []string) error {
	if len(add)+len(remove) == 0 {
		return fault.New(fault.Invalid, "give at least one topic with --add or --remove")
	}
	for _, names := range [][]string{add, remove} {
		if len(names) == 0 {
			continue
		}
		if err := checkTopicNames(names); err != nil {
			return err
		}
	}
	for _, n := range add {
		for _, r := range remove {
			if n == r {
				return fault.New(fault.Invalid, fmt.Sprintf("the topic %q is both added and removed", n))
			}
		}
	}
	return nil
}

// topicBatchPreviewOut writes a change by search's preview: what it would
// change, how many rows it finds and the first of them.
func (a *app) topicBatchPreviewOut(w io.Writer, level, query string, add, remove []string, p *v1.ChangeTopicsBySearchResponse) error {
	if err := output.Details(w, a.style(), []output.Pair{
		{Label: "Level", Value: level},
		{Label: "Search", Value: output.Dash(output.Clean(query))},
		{Label: "Add", Value: output.Dash(output.Clean(strings.Join(add, ", ")))},
		{Label: "Remove", Value: output.Dash(output.Clean(strings.Join(remove, ", ")))},
		{Label: "Rows found", Value: strconv.FormatInt(p.GetRows(), 10)},
	}); err != nil {
		return err
	}
	if len(p.GetFirst()) == 0 {
		_, err := fmt.Fprintln(w, "the search finds no row")
		return err
	}
	rows := make([][]string, 0, len(p.GetFirst()))
	for _, t := range p.GetFirst() {
		rows = append(rows, []string{topicRowName(t)})
	}
	if err := output.Table(w, a.style(), []string{"FIRST ROWS"}, rows); err != nil {
		return err
	}
	if more := p.GetRows() - int64(len(p.GetFirst())); more > 0 {
		_, err := fmt.Fprintf(w, "and %d more\n", more)
		return err
	}
	return nil
}

// newTopicChange builds "topic change".
func (a *app) newTopicChange() *cobra.Command {
	var level, query string
	var add, remove []string
	var yes, preview, wait bool
	cmd := &cobra.Command{
		Use:   "change <tenant> --level patient|study|series [--query SEARCH] [--add NAMES] [--remove NAMES] [--preview] [--yes] [--wait]",
		Short: "Add or remove topics on every patient, study or series a search finds, as a job",
		Long: `Add or remove topics on every row a search finds at one level. --query is a
search in the condition language of "nopacs search", read at the level given
(empty: every row of the level). --add and --remove each take names separated
by commas; at least one name is given, and no name is on both sides.

The command first asks the server for the preview and shows it: how many rows
the search finds now and the first 20 by their labels. Then, without --yes, it
asks for the tenant's name to be typed on a terminal; with no terminal it
changes nothing and exits 2. --preview shows the preview and stops.

Confirmed, the change is a job (kind topics_batch) that goes through the rows
in pages that survive a restart and changes each as "topic add" and "topic
remove" would: a name a row holds already is left, a row that would hold more
than 32 topics is left as it is and counted as refused, and each row changed
is announced by one topics_changed event. Its counts read: series, the rows
found; changed, unchanged and full are the rows changed, left as they were
and left full. It reaches no row cataloged after it was made. A change
reaches at most ` + strconv.Itoa(topicBatchMaxRows) + ` rows, and one runs at a time in a tenant. A key that may
not see original values previews and changes only the rows it may see.
"job show" and "job watch" follow it; with --wait the command follows the job
until it ends, with the exit codes of "job watch".

` + topicHelp,
		Example: `  nopacs topic change lab1 --level series --query 'Modality == "MR"' --add to-check --preview
  nopacs topic change lab1 --level study --query 'study.date last 30 days' --add recent --remove stale
  nopacs topic change lab1 --level patient --remove batch-3 --yes --wait`,
		Args: exactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			lv, ok := topicLevels[level]
			if !ok {
				return fault.New(fault.Invalid, fmt.Sprintf("--level is patient, study or series, not %q", output.Clean(level)))
			}
			if err := topicChangeSets(add, remove); err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			req := &v1.ChangeTopicsBySearchRequest{Tenant: args[0], Level: lv, Query: query, Add: add, Remove: remove}
			prevReq := &v1.ChangeTopicsBySearchRequest{Tenant: args[0], Level: lv, Query: query, Add: add, Remove: remove, ValidateOnly: true}
			prev, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ChangeTopicsBySearchResponse, error) {
				return c.Topics.ChangeTopicsBySearch(ctx, prevReq)
			})
			if err != nil {
				return err
			}
			show := func(w io.Writer) error { return a.topicBatchPreviewOut(w, level, query, add, remove, prev) }
			if preview {
				return messageOut(a, prev, show)
			}
			if !yes && !a.opts.json {
				if err := a.write(show); err != nil {
					return err
				}
			}
			if prev.GetRows() == 0 {
				return messageOut(a, prev, func(w io.Writer) error {
					_, err := fmt.Fprintln(w, "nothing changed: the search finds no row")
					return err
				})
			}
			if err := a.confirmTypedNamed(yes, "the name of tenant", args[0], "changed", fmt.Sprintf("change the topics of %s of tenant %s (add: %s; remove: %s)",
				nounCount(prev.GetRows(), level+" row", level+" rows"), args[0], output.Dash(strings.Join(add, ", ")), output.Dash(strings.Join(remove, ", ")))); err != nil {
				return err
			}
			cursor := ""
			if wait {
				if cursor, err = a.feedCursor(ctx, c, cmd, args[0]); err != nil {
					return err
				}
			}
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ChangeTopicsBySearchResponse, error) {
				return c.Topics.ChangeTopicsBySearch(ctx, req)
			})
			if err != nil {
				return err
			}
			if wait {
				return a.followJob(ctx, c, cmd, args[0], res.GetJob().GetId(), cursor)
			}
			j := res.GetJob()
			return messageOut(a, res, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "topics job %s is %s: %s of %s\nfollow it with: nopacs job show %s %s\n",
					output.Clean(j.GetId()), output.JobState(j.GetState()), nounCount(res.GetRows(), level+" row", level+" rows"), output.Clean(args[0]),
					output.Clean(args[0]), output.Clean(j.GetId()))
				return err
			})
		}),
	}
	cmd.Flags().StringVar(&level, "level", "", "the level of the rows changed: patient, study or series (required)")
	cmd.Flags().StringVar(&query, "query", "", `the search that finds the rows, as "nopacs search" reads it (default every row of the level)`)
	cmd.Flags().StringSliceVar(&add, "add", nil, "the topics to add to each row, separated by commas")
	cmd.Flags().StringSliceVar(&remove, "remove", nil, "the topics to remove from each row, separated by commas")
	cmd.Flags().BoolVar(&preview, "preview", false, "show how many rows the search finds and the first of them, and change nothing")
	cmd.Flags().BoolVar(&yes, "yes", false, "do not ask for the tenant's name to be typed")
	cmd.Flags().BoolVar(&wait, "wait", false, `follow the job until it ends, as "job watch" does, with its exit codes`)
	_ = cmd.MarkFlagRequired("level")
	_ = cmd.RegisterFlagCompletionFunc("level", cobra.FixedCompletions([]string{"patient", "study", "series"}, cobra.ShellCompDirectiveNoFileComp))
	return cmd
}

// topicsBatchDetails are the lines "job show" adds for a change of topics by
// search: its level, its search and the names it adds and removes.
func topicsBatchDetails(t *v1.TopicsBatchJob) []output.Pair {
	pairs := []output.Pair{
		{Label: "Changes topics of", Value: t.GetLevel() + " rows"},
		{Label: "Search", Value: output.Dash(output.Clean(t.GetQuery()))},
		{Label: "Adds", Value: output.Dash(output.Clean(strings.Join(t.GetAdd(), ", ")))},
		{Label: "Removes", Value: output.Dash(output.Clean(strings.Join(t.GetRemove(), ", ")))},
	}
	if t.GetMasked() {
		pairs = append(pairs, output.Pair{Label: "Reaches", Value: "only the rows a masked key may see"})
	}
	return pairs
}
