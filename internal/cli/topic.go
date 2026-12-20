// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// topicHelp is what every topic command's help says about what a topic is and
// what it is not, so no command leaves a person to guess.
const topicHelp = `A topic is a short name you attach to a patient, a study or a series, so a
platform can mark records and find them again: a search finds the rows that
carry one, and an event announces each change. A topic is 1 to 64 of a-z, 0-9,
".", "_" and "-", and a row holds at most 32. Names are not secret and are
never free text: they say what a row is for (for example "to-check"), never
who the patient is.

A topic grants nothing and does nothing: no route, retention rule, hold, send
or de-identification reads one, and no topic widens or narrows what a key may
read. A grant is per tenant, so every key that may read a row sees its topics.
A topic is not inherited: a study's topic is not its series'. A key that may
not see original values may add, remove and read topics on the rows it may see;
a row archived as received is answered "not found" to it, as a search answers
it nothing.

A tenant's backup and export carry its topics, and a rebuild of the catalog
keeps each on its row; a catalog rebuilt from the storages without the
tenant's database does not bring them back, since a topic is in no storage.`

// maxRowTopics is how many topics a row holds at most.
const maxRowTopics = tenant.MaxTopicsPerRow

// checkTopicNames refuses, before any request, a list of names the server
// would refuse: none, more than a row holds, one twice, or one that is not 1
// to 64 of a-z, 0-9, ".", "_" and "-".
func checkTopicNames(names []string) error {
	switch {
	case len(names) == 0:
		return fault.New(fault.Invalid, "give at least one topic")
	case len(names) > maxRowTopics:
		return fault.New(fault.Invalid, fmt.Sprintf("give at most %d topics at once: a row holds no more", maxRowTopics))
	}
	seen := map[string]bool{}
	for _, n := range names {
		switch {
		case tenant.ValidateTopicName(n) != nil:
			return fault.New(fault.Invalid, fmt.Sprintf("%q is not a topic: a topic is 1 to 64 of a-z, 0-9, \".\", \"_\" and \"-\" (lower case, no space)", output.Clean(n)))
		case seen[n]:
			return fault.New(fault.Invalid, fmt.Sprintf("the topic %q is given twice", n))
		}
		seen[n] = true
	}
	return nil
}

// topicTarget reads "<patient>[/<study>[/<series>]]" as the labels of a row.
func topicTarget(arg string) (*v1.TopicTarget, error) {
	parts, err := splitRef(arg, 1, 3, "<patient>, <patient>/<study> or <patient>/<study>/<series>")
	if err != nil {
		return nil, err
	}
	t := &v1.TopicTarget{PatientLabel: parts[0]}
	if len(parts) > 1 {
		t.StudyLabel = parts[1]
	}
	if len(parts) > 2 {
		t.SeriesLabel = parts[2]
	}
	return t, nil
}

// topicRowName writes a row's labels as a person names it.
func topicRowName(t *v1.TopicTarget) string {
	parts := []string{t.GetPatientLabel()}
	if t.GetStudyLabel() != "" {
		parts = append(parts, t.GetStudyLabel())
	}
	if t.GetSeriesLabel() != "" {
		parts = append(parts, t.GetSeriesLabel())
	}
	return output.Clean(strings.Join(parts, "/"))
}

// topicLevelWord is a topic level as the command line names it.
func topicLevelWord(l v1.TopicLevel) string {
	switch l {
	case v1.TopicLevel_TOPIC_LEVEL_PATIENT:
		return "patient"
	case v1.TopicLevel_TOPIC_LEVEL_STUDY:
		return "study"
	case v1.TopicLevel_TOPIC_LEVEL_SERIES:
		return "series"
	}
	return "-"
}

// newTopic builds the topic noun.
func (a *app) newTopic() *cobra.Command {
	return group("topic", "Add, remove, show and list the topics on patients, studies and series",
		topicHelp+`

Name a row as <patient>, <patient>/<study> or <patient>/<study>/<series> after
the tenant, by labels. Adding and removing need the writer role on the tenant;
showing and listing need the reader role.`,
		a.newTopicAdd(), a.newTopicRemove(), a.newTopicChange(), a.newTopicShow(), a.newTopicList())
}

// topicsDetails writes a row's topics: the row, then one line per topic.
func (a *app) topicsDetails(w io.Writer, row *v1.RowTopics) error {
	pairs := []output.Pair{
		{Label: "Row", Value: topicRowName(row.GetTarget())},
		{Label: "Level", Value: topicLevelWord(row.GetLevel())},
	}
	pairs = append(pairs, a.verboseOnly("Patient id (archive)", row.GetPatientId())...)
	if row.GetStudyId() != "" {
		pairs = append(pairs, a.verboseOnly("Study id (archive)", row.GetStudyId())...)
	}
	if row.GetSeriesId() != "" {
		pairs = append(pairs, a.verboseOnly("Series id (archive)", row.GetSeriesId())...)
	}
	if err := output.Details(w, a.style(), pairs); err != nil {
		return err
	}
	if len(row.GetTopics()) == 0 {
		_, err := fmt.Fprintln(w, "no topics on this row")
		return err
	}
	rows := make([][]string, 0, len(row.GetTopics()))
	for _, t := range row.GetTopics() {
		by := t.GetAddedByKeyId()
		if by == "local-operator" {
			by = ""
		}
		rows = append(rows, []string{t.GetTopic(), a.when(t.GetAdded()), output.Maker(by)})
	}
	return output.Table(w, a.style(), []string{"TOPIC", "ADDED", "ADDED BY"}, rows)
}

// topicChangeArgs reads the arguments of "topic add" and "topic remove": the
// tenant, the row and the names, checked before any request.
func topicChangeArgs(args []string) (*v1.TopicTarget, []string, error) {
	target, err := topicTarget(args[1])
	if err != nil {
		return nil, nil, err
	}
	names := args[2:]
	if err := checkTopicNames(names); err != nil {
		return nil, nil, err
	}
	return target, names, nil
}

// topicChangeLine says what a change did to a row, and what it left alone.
func topicChangeLine(w io.Writer, verb, asked string, row *v1.RowTopics, done, names []string) error {
	var left []string
	for _, n := range names {
		if !slices.Contains(done, n) {
			left = append(left, n)
		}
	}
	on := topicLevelWord(row.GetLevel()) + " " + topicRowName(row.GetTarget())
	line := fmt.Sprintf("%s %s: %s", on, verb, strings.Join(done, ", "))
	if len(done) == 0 {
		line = fmt.Sprintf("nothing %s on %s", verb, on)
	}
	if len(left) > 0 {
		line += fmt.Sprintf(" (%s: %s)", asked, strings.Join(left, ", "))
	}
	_, err := fmt.Fprintln(w, line)
	return err
}

// newTopicAdd builds "topic add".
func (a *app) newTopicAdd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "add <tenant> <patient>[/<study>[/<series>]] <topic>...",
		Short: "Add topics to a patient, a study or a series",
		Long: `Add topics to a row. A name the row holds already is left as it is and said. A
change that adds any is announced by one topics_changed event naming the row
and the names added, and is recorded in the tenant's audit log.

` + topicHelp,
		Example: `  nopacs topic add lab1 pat-0017 to-check
  nopacs topic add lab1 pat-0017/stu-01 batch-3 motion-artifact
  nopacs topic add lab1 pat-0017/stu-01/ser-02 excluded`,
		Args: rangeArgs(3, 2+maxRowTopics+1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			target, names, err := topicChangeArgs(args)
			if err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.AddTopicsResponse, error) {
				return c.Topics.AddTopics(ctx, &v1.AddTopicsRequest{Tenant: args[0], Target: target, Topics: names})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error {
				if err := topicChangeLine(w, "added", "already there", res.GetRow(), res.GetAdded(), names); err != nil {
					return err
				}
				return a.topicsDetails(w, res.GetRow())
			})
		}),
	}
	return cmd
}

// newTopicRemove builds "topic remove".
func (a *app) newTopicRemove() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "remove <tenant> <patient>[/<study>[/<series>]] <topic>...",
		Short: "Remove topics from a patient, a study or a series",
		Long: `Remove topics from a row. A name the row does not hold is left out and said. A
change that removes any is announced by one topics_changed event naming the
row and the names removed, and is recorded in the tenant's audit log. Nothing
else changes: a topic is only a name on the row, so removing one asks for no
confirmation.

` + topicHelp,
		Example: `  nopacs topic remove lab1 pat-0017 to-check
  nopacs topic remove lab1 pat-0017/stu-01 batch-3 motion-artifact`,
		Args: rangeArgs(3, 2+maxRowTopics+1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			target, names, err := topicChangeArgs(args)
			if err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.RemoveTopicsResponse, error) {
				return c.Topics.RemoveTopics(ctx, &v1.RemoveTopicsRequest{Tenant: args[0], Target: target, Topics: names})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error {
				if err := topicChangeLine(w, "removed", "it did not hold", res.GetRow(), res.GetRemoved(), names); err != nil {
					return err
				}
				return a.topicsDetails(w, res.GetRow())
			})
		}),
	}
	return cmd
}

// newTopicShow builds "topic show".
func (a *app) newTopicShow() *cobra.Command {
	return &cobra.Command{
		Use:   "show <tenant> <patient>[/<study>[/<series>]]",
		Short: "Show the topics of a patient, a study or a series",
		Long: `Show a row's topics, each with when it was added and by which key.

` + topicHelp,
		Example: `  nopacs topic show lab1 pat-0017
  nopacs topic show lab1 pat-0017/stu-01/ser-02 --json`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			target, err := topicTarget(args[1])
			if err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetTopicsResponse, error) {
				return c.Topics.GetTopics(ctx, &v1.GetTopicsRequest{Tenant: args[0], Target: target})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error { return a.topicsDetails(w, res.GetRow()) })
		}),
	}
}

// topicLevels are the levels --level names.
var topicLevels = map[string]v1.TopicLevel{
	"patient": v1.TopicLevel_TOPIC_LEVEL_PATIENT,
	"study":   v1.TopicLevel_TOPIC_LEVEL_STUDY,
	"series":  v1.TopicLevel_TOPIC_LEVEL_SERIES,
}

// newTopicList builds "topic list".
func (a *app) newTopicList() *cobra.Command {
	var level string
	var l listFlags
	cmd := &cobra.Command{
		Use:   "list <tenant> [--level patient|study|series]",
		Short: "List the topic names in use in a tenant, with how many rows hold each",
		Long: `List the topic names in use, each with its level and how many rows of that level
hold it, by level and then name. A name exists while a row has it: there is no
list of allowed names. A key that may not see original values is counted only
the rows it may see, and a name no such row holds is not listed.

` + topicHelp,
		Example: `  nopacs topic list lab1
  nopacs topic list lab1 --level study --json`,
		Args: exactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if err := l.check(); err != nil {
				return err
			}
			lv := v1.TopicLevel_TOPIC_LEVEL_UNSPECIFIED
			if level != "" {
				var ok bool
				if lv, ok = topicLevels[level]; !ok {
					return fault.New(fault.Invalid, fmt.Sprintf("--level is patient, study or series, not %q", output.Clean(level)))
				}
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			items, more, err := fetchPages(ctx, l, func(ctx context.Context, size int32, token string) ([]*v1.TopicName, string, error) {
				res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListTopicNamesResponse, error) {
					return c.Topics.ListTopicNames(ctx, &v1.ListTopicNamesRequest{Tenant: args[0], Level: lv, PageSize: size, PageToken: token})
				})
				if err != nil {
					return nil, "", err
				}
				return res.GetNames(), res.GetNextPageToken(), nil
			})
			if err != nil {
				return err
			}
			return listOutAs(a, "names", "no topic in use; \"nopacs topic add\" puts one on a row", items, more, func() error {
				rows := make([][]string, 0, len(items))
				for _, n := range items {
					rows = append(rows, []string{n.GetTopic(), topicLevelWord(n.GetLevel()), strconv.FormatInt(n.GetRows(), 10)})
				}
				return a.write(func(w io.Writer) error {
					return output.Table(w, a.style(), []string{"TOPIC", "LEVEL", "ROWS"}, rows)
				})
			})
		}),
	}
	cmd.Flags().StringVar(&level, "level", "", "only this level's names: patient, study or series (default every level)")
	_ = cmd.RegisterFlagCompletionFunc("level", cobra.FixedCompletions([]string{"patient", "study", "series"}, cobra.ShellCompDirectiveNoFileComp))
	l.add(cmd)
	return cmd
}
