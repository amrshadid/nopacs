// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/proto"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// searchLevels are the levels "search --level" names.
var searchLevels = map[string]v1.SearchLevel{
	"series": v1.SearchLevel_SEARCH_LEVEL_SERIES, "study": v1.SearchLevel_SEARCH_LEVEL_STUDY, "patient": v1.SearchLevel_SEARCH_LEVEL_PATIENT,
	"instance": v1.SearchLevel_SEARCH_LEVEL_INSTANCE,
}

// newSearch builds "search".
func (a *app) newSearch() *cobra.Command {
	var level, facet, order, saved string
	var count, refs bool
	var l listFlags
	cmd := &cobra.Command{
		Use:   "search <tenant> [<condition>] [--level instance|series|study|patient] [--order 'FIELD [desc], ...'] [--saved NAME] [--count] [--facet FIELD] [--limit N | --all]",
		Short: "Find instances, series, studies or patients by the values their files hold",
		Long: `Search a tenant by a condition on the header values of its archived files, in
the condition language the routing rules of a receiver are written in:

  Modality in ("MR", "CT") and SeriesDescription contains "mprage"
  has series (SliceThickness between 0.8 and 1.2)

Leaves compare a DICOM keyword or tag, or a catalog field (patient.label,
study.label, series.label, study.date, calling_ae, called_ae, study.receiver,
study.study_uid, series.series_uid), with = (case and accents folded), ==
(exact), !=, in, <, <=, >, >=, between, prefix and like (exact unless written
nocase prefix, nocase like), contains and words (always folded), present or
absent; and, or and not join them; has and every reach across levels. A
condition no index serves is refused, naming the attribute to index. Quote the
condition for the shell.

--level chooses what is listed (series by default; instance lists single
files). An instance row holds its patient, study and series labels, its SOP
Instance UID (the archive's, remapped when a profile remaps UIDs), SOP Class
UID, Instance Number, size and archive time, and a condition at that level
names the attributes that vary inside a series ("nopacs search attributes"
lists them under INSTANCE ATTRIBUTES, with whether each is ready): an
instance's ImageType, not its series'. has instance (...) from a series,
study or patient asks for one holding such an instance; every instance (...)
that all of them do. The instance rows of files archived before they were
kept are built by "search backfill <tenant> instance"; until then a search at that level, or
reaching it, is refused, and "search attributes" shows the state. --order sorts the rows by
up to three fields, each written as a condition writes it and followed by asc
(the default) or desc: 'study.date desc, SeriesNumber'. A row without a value
sorts last either way; rows that tie come by their id. A field sorts when it
holds one value per row at the level listed ("nopacs search attributes" marks
each SORTABLE). An order of one field with no condition, or a condition on
that field only, is read from an index at any size; any other is sorted by the
server and refused when more rows match than the tenant's search.sort-rows.
Without --order rows come in the order they were archived. --count adds how many rows
match, counted up to the tenant's search.facet-rows; --facet FIELD lists the
values of a field of the rows listed with how many rows have each, the rows
without a value as "(no value)", and is refused when more rows match than
search.facet-rows. --refs writes each row as its reference alone, one per line
(<patient>, <patient>/<study>, <patient>/<study>/<series> or
<patient>/<study>/<series>/<SOP Instance UID>), the form
dataset download --refs-file reads ("-" for standard input, so a search
pipes into a download: "search --level instance --all --refs | dataset download
TENANT --refs-file - --out DIR" fetches exactly the instances found; dataset
download --search --level instance does the same in one step). A key that may not see
original values is never shown a row archived as received. Without a condition
every row of the level is listed.

--saved NAME runs a saved search ("nopacs search save" keeps one) in place of the
condition, --level and --order, which are then refused; --count, --facet, --refs
and --limit still apply. It runs under your own key, with your grants and mask,
never its author's. Replace or remove the saved search and a run begun on it
cannot go on to a next page: start it again.`,
		Example: `  nopacs search lab1 'Modality == "MR" and SliceThickness < 1.5' --count
  nopacs search lab1 'has series (Modality == "CT")' --level study --json
  nopacs search lab1 'study.date last 30 days' --level study --count
  nopacs search lab1 --level study --order 'study.date desc'
  nopacs search lab1 'Modality == "MR"' --order 'SeriesNumber, AcquisitionDateTime desc'
  nopacs search lab1 'Modality == "CT"' --all --refs
  nopacs search lab1 'ImageType == "LOCALIZER"' --level instance --count
  nopacs search lab1 'has series (Modality == "MR")' --level instance --order InstanceNumber --facet SOPClassUID
  nopacs search lab1 --saved thin-mr --count`,
		Args: rangeArgs(1, 2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if err := l.check(); err != nil {
				return err
			}
			if refs && (a.opts.json || facet != "") {
				return fault.New(fault.Invalid, "--refs writes references alone, one per line; it does not go with --json or --facet")
			}
			if saved != "" && (len(args) > 1 || order != "" || cmd.Flags().Changed("level")) {
				return fault.New(fault.Invalid, "--saved runs the search as it was saved: give no condition, --level or --order beside it")
			}
			lv := v1.SearchLevel_SEARCH_LEVEL_SERIES
			level = renamedLevel(level)
			if level != "" {
				var ok bool
				if lv, ok = searchLevels[level]; !ok {
					return fault.New(fault.Invalid, fmt.Sprintf("--level is instance, series, study or patient, not %q", output.Clean(level)))
				}
			}
			if saved != "" {
				// The saved search holds the level; the server refuses one beside it.
				lv = v1.SearchLevel_SEARCH_LEVEL_UNSPECIFIED
			}
			cond := ""
			if len(args) > 1 {
				cond = args[1]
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
			var total *int64
			var lower, omitted bool
			var facets []*v1.FacetValue
			items, more, err := fetchPages(ctx, l, func(ctx context.Context, size int32, token string) ([]proto.Message, string, error) {
				res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.SearchResponse, error) {
					return c.Search.Search(ctx, &v1.SearchRequest{Tenant: args[0], Level: lv, Query: cond, PageSize: size, PageToken: token,
						Count: count, Facet: facet, Order: sortBy, SavedSearch: saved})
				})
				if err != nil {
					return nil, "", err
				}
				if res.TotalCount != nil {
					total, lower = res.TotalCount, res.GetTotalIsLowerBound()
				}
				facets = res.GetFacet()
				omitted = omitted || res.GetOriginalsMayBeOmitted()
				var rows []proto.Message
				for _, s := range res.GetPatients() {
					rows = append(rows, s)
				}
				for _, s := range res.GetStudies() {
					rows = append(rows, s)
				}
				for _, s := range res.GetSeries() {
					rows = append(rows, s)
				}
				for _, s := range res.GetInstances() {
					rows = append(rows, s)
				}
				return rows, res.GetNextPageToken(), nil
			})
			if err != nil {
				return err
			}
			if saved != "" {
				// The level is the saved search's: the rows' own kind says it.
				lv, level = savedRunLevel(items)
			}
			field := map[v1.SearchLevel]string{v1.SearchLevel_SEARCH_LEVEL_SERIES: "series", v1.SearchLevel_SEARCH_LEVEL_STUDY: "studies",
				v1.SearchLevel_SEARCH_LEVEL_PATIENT: "patients", v1.SearchLevel_SEARCH_LEVEL_INSTANCE: "instances"}[lv]
			if a.opts.json {
				return a.write(func(w io.Writer) error {
					if err := output.JSONListTotalFlag(w, field, items, more, total, "originalsMayBeOmitted", omitted); err != nil {
						return err
					}
					if facet == "" {
						return nil
					}
					_, err := fmt.Fprintf(w, "%s\n", facetJSON(facets))
					return err
				})
			}
			if refs {
				if err := a.write(func(w io.Writer) error { return searchRefs(w, items) }); err != nil {
					return err
				}
			} else if len(items) == 0 {
				if err := a.write(func(w io.Writer) error {
					_, err := fmt.Fprintln(w, emptyLine(field))
					return err
				}); err != nil {
					return err
				}
			} else if err := a.write(func(w io.Writer) error { return searchTable(a, w, items) }); err != nil {
				return err
			}
			if facet != "" && len(facets) > 0 {
				rows := make([][]string, 0, len(facets))
				for _, f := range facets {
					rows = append(rows, []string{facetValue(f.GetValue()), count64(f.GetCount())})
				}
				if err := a.write(func(w io.Writer) error { return output.Table(w, a.style(), []string{"VALUE", "ROWS"}, rows) }); err != nil {
					return err
				}
			}
			if more {
				a.moreNote(len(items))
			}
			one, many := "series", "series"
			switch level {
			case "study":
				one, many = "study", "studies"
			case "patient":
				one, many = "patient", "patients"
			case "instance":
				one, many = "instance", "instances"
			}
			if total != nil && lower {
				_, _ = fmt.Fprintf(a.env.Stderr, "nopacs: at least %d %s in all\n", *total, many)
			} else {
				a.totalNote(total, one, many)
			}
			if omitted {
				_, _ = fmt.Fprintln(a.env.Stderr, "nopacs: "+omittedNote)
			}
			return nil
		}),
	}
	cmd.Flags().StringVar(&level, "level", "", "what to list: series (default), study, patient or instance")
	cmd.Flags().BoolVar(&count, "count", false, "also count the rows that match, up to the tenant's search.facet-rows")
	cmd.Flags().BoolVar(&refs, "refs", false, "write each row's reference alone, one per line, the form dataset download --refs-file reads")
	cmd.Flags().StringVar(&facet, "facet", "", "list the values of this field with how many rows have each")
	cmd.Flags().StringVar(&order, "order", "", orderFlagHelp)
	cmd.Flags().StringVar(&saved, "saved", "", "run the saved search of this name, in place of a condition, --level and --order")
	_ = cmd.RegisterFlagCompletionFunc("level", cobra.FixedCompletions([]string{"series", "study", "patient", "instance"}, cobra.ShellCompDirectiveNoFileComp))
	l.add(cmd)
	cmd.AddCommand(a.newSearchBackfill())
	cmd.AddCommand(a.newSearchAttributes())
	cmd.AddCommand(a.newSearchAttribute())
	cmd.AddCommand(a.newSearchSave())
	cmd.AddCommand(a.newSearchSaved())
	cmd.AddCommand(a.newSearchUnsave())
	cmd.AddCommand(a.newExport())
	return cmd
}

// omittedNote is what a search says when its answer left out the rows
// archived as received for a masked key (originals_may_be_omitted), the
// command's and the assistant's alike: an answer short or empty is not all
// the tenant holds.
const omittedNote = "this key is masked and the tenant's mask is off, so rows archived as received, if the tenant holds any, " +
	"are left out of this answer and its counts; it may be short or empty though such rows match. " +
	"A key that is not masked, with a grant on the tenant, searches every row."

// orderFlagHelp is the help of --order on search and search export.
const orderFlagHelp = "sort by up to three fields, each FIELD [asc|desc], comma separated, such as 'study.date desc, SeriesNumber' (default: the order rows were archived)"

// searchOrder reads --order: a comma list of FIELD [asc|desc], split at the
// commas outside parentheses so a tag such as (0020,0011) stays whole. The
// fields are checked by the server, which names the one it refuses; here an
// entry with no field, or with more than a field and a direction, is
// refused.
func searchOrder(text string) ([]*v1.SearchOrder, error) {
	return readOrder(text, "--order")
}

// readOrder reads an order as searchOrder does, naming the flag or argument
// it came from, what, in each refusal so a caller sees which input was wrong.
func readOrder(text, what string) ([]*v1.SearchOrder, error) {
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	var out []*v1.SearchOrder
	depth, start := 0, 0
	for i := 0; i <= len(text); i++ {
		if i < len(text) {
			switch text[i] {
			case '(':
				depth++
				continue
			case ')':
				depth = max(depth-1, 0)
				continue
			case ',':
				if depth > 0 {
					continue
				}
			default:
				continue
			}
		}
		words := strings.Fields(text[start:i])
		start = i + 1
		o := &v1.SearchOrder{}
		switch {
		case len(words) == 1:
		case len(words) == 2 && strings.EqualFold(words[1], "asc"):
		case len(words) == 2 && strings.EqualFold(words[1], "desc"):
			o.Descending = true
		case len(words) == 0:
			return nil, fault.New(fault.Invalid, what+": a field is missing; write FIELD [asc|desc], comma separated")
		default:
			return nil, fault.New(fault.Invalid, fmt.Sprintf("%s: %q is not FIELD [asc|desc]", what, output.Clean(strings.Join(words, " "))))
		}
		o.Field = words[0]
		out = append(out, o)
	}
	return out, nil
}

// orderText writes an order as the export's order parameter reads it: each
// field, " desc" after a descending one, joined by ", ".
func orderText(o []*v1.SearchOrder) string {
	parts := make([]string, len(o))
	for i, f := range o {
		parts[i] = f.GetField()
		if f.GetDescending() {
			parts[i] += " desc"
		}
	}
	return strings.Join(parts, ", ")
}

// noFacetValue is how the table of a facet names the rows without a value of
// its field, which the answer lists under the empty value.
const noFacetValue = "(no value)"

// facetValue writes one value of a facet for its table: the empty value,
// under which the rows without one are counted, as noFacetValue.
func facetValue(v string) string {
	if v == "" {
		return noFacetValue
	}
	return output.Clean(v)
}

// count64 writes a count.
func count64(n int64) string { return strconv.FormatInt(n, 10) }

// facetJSON writes a facet as the JSON document "search --facet --json"
// adds after the rows.
func facetJSON(f []*v1.FacetValue) string {
	out := `{"facet":[`
	for i, v := range f {
		if i > 0 {
			out += ","
		}
		out += `{"value":` + strconv.Quote(v.GetValue()) + `,"count":` + count64(v.GetCount()) + `}`
	}
	return out + `]}`
}

// searchTable writes the rows of a search, each of the level it is.
func searchTable(a *app, w io.Writer, items []proto.Message) error {
	var seriesList, studies, patients, instances [][]string
	for _, it := range items {
		switch s := it.(type) {
		case *v1.Series:
			seriesList = append(seriesList, []string{s.GetPatientLabel(), s.GetStudyLabel(), s.GetLabel(), output.Value(s.GetValuesWithheld(), s.GetModality()),
				seriesNumber(s), output.Value(s.GetValuesWithheld(), s.GetSeriesDescription()), output.Count(s.GetInstanceCount(), s.GetCountsWithheld()), sizeOr(s.GetSizeBytes(), s.GetCountsWithheld()), topicCell(s.GetTopics())})
		case *v1.Study:
			studies = append(studies, []string{s.GetPatientLabel(), s.GetLabel(), output.Value(s.GetValuesWithheld(), s.GetStudyDate()),
				output.Count(s.GetSeriesCount(), s.GetCountsWithheld()), output.Count(s.GetInstanceCount(), s.GetCountsWithheld()), sizeOr(s.GetSizeBytes(), s.GetCountsWithheld()), topicCell(s.GetTopics())})
		case *v1.Patient:
			patients = append(patients, []string{s.GetLabel(), output.Count(s.GetStudyCount(), s.GetCountsWithheld()), output.Count(s.GetInstanceCount(), s.GetCountsWithheld()), sizeOr(s.GetSizeBytes(), s.GetCountsWithheld()), topicCell(s.GetTopics())})
		case *v1.SearchInstance:
			instances = append(instances, []string{s.GetPatientLabel(), s.GetStudyLabel(), s.GetSeriesLabel(), output.Clean(s.GetSopInstanceUid()),
				instanceNumber(s), output.Clean(s.GetSopClassUid()), output.Human(s.GetSizeBytes())})
		}
	}
	switch {
	case len(instances) > 0:
		return output.Table(w, a.style(), []string{"PATIENT", "STUDY", "SERIES", "SOP INSTANCE UID", "NUMBER", "SOP CLASS UID", "SIZE"}, instances)
	case len(seriesList) > 0:
		return output.Table(w, a.style(), []string{"PATIENT", "STUDY", "SERIES", "MODALITY", "NUMBER", "DESCRIPTION", "INSTANCES", "SIZE", "TOPICS"}, seriesList)
	case len(studies) > 0:
		return output.Table(w, a.style(), []string{"PATIENT", "STUDY", "DATE", "SERIES", "INSTANCES", "SIZE", "TOPICS"}, studies)
	case len(patients) > 0:
		return output.Table(w, a.style(), []string{"PATIENT", "STUDIES", "INSTANCES", "SIZE", "TOPICS"}, patients)
	}
	return output.Table(w, a.style(), []string{"MATCHES"}, nil)
}

// topicCell writes a row's topics for a table: the names, comma separated, or
// "-" for none.
func topicCell(topics []string) string {
	return output.Dash(output.Clean(strings.Join(topics, ", ")))
}

// searchRefs writes each row of a search as its reference, one per line: the
// form dataset download --refs-file reads, so a search pipes into a
// download. A label holds only letters, digits, ".", "_" and "-" (the
// catalog refuses any other byte), so a reference splits back into its parts.
func searchRefs(w io.Writer, items []proto.Message) error {
	for _, it := range items {
		var ref string
		switch s := it.(type) {
		case *v1.Series:
			ref = s.GetPatientLabel() + "/" + s.GetStudyLabel() + "/" + s.GetLabel()
		case *v1.Study:
			ref = s.GetPatientLabel() + "/" + s.GetLabel()
		case *v1.Patient:
			ref = s.GetLabel()
		case *v1.SearchInstance:
			ref = s.GetPatientLabel() + "/" + s.GetStudyLabel() + "/" + s.GetSeriesLabel() + "/" + s.GetSopInstanceUid()
		}
		if _, err := fmt.Fprintln(w, output.Clean(ref)); err != nil {
			return err
		}
	}
	return nil
}

// instanceNumber writes an instance's Instance Number, "-" when its row holds
// none.
func instanceNumber(s *v1.SearchInstance) string {
	if s.InstanceNumber == nil {
		return "-"
	}
	return strconv.FormatInt(s.GetInstanceNumber(), 10)
}
