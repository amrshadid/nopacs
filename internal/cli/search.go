// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"
	"strconv"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/proto"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// searchLevels are the levels "search --level" names.
var searchLevels = map[string]v1.SearchLevel{
	"series": v1.SearchLevel_SEARCH_LEVEL_SERIES, "study": v1.SearchLevel_SEARCH_LEVEL_STUDY, "patient": v1.SearchLevel_SEARCH_LEVEL_PATIENT,
}

// newSearch builds "search".
func (a *app) newSearch() *cobra.Command {
	var level, facet string
	var count, refs bool
	var l listFlags
	cmd := &cobra.Command{
		Use:   "search <tenant> [<condition>] [--level series|study|patient] [--count] [--facet FIELD] [--limit N | --all]",
		Short: "Find series, studies or patients by the values their files hold",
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

--level chooses what is listed (series by default). --count adds how many rows
match, counted up to the tenant's search.facet-rows; --facet FIELD lists the
values of a field of the rows listed with how many rows have each, the rows
without a value as "(no value)", and is refused when more rows match than
search.facet-rows. --refs writes each row as its reference alone, one per line
(<patient>, <patient>/<study> or <patient>/<study>/<series>), the form
dataset download --refs-file reads ("-" for standard input, so a search
pipes into a download). A key that may not see
original values is never shown a row archived as received. Without a condition
every row of the level is listed.`,
		Example: `  nopacs search lab1 'Modality == "MR" and SliceThickness < 1.5' --count
  nopacs search lab1 'has series (Modality == "CT")' --level study --json
  nopacs search lab1 'study.date last 30 days' --level study --count
  nopacs search lab1 'Modality == "CT"' --all --refs`,
		Args: rangeArgs(1, 2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if err := l.check(); err != nil {
				return err
			}
			if refs && (a.opts.json || facet != "") {
				return fault.New(fault.Invalid, "--refs writes references alone, one per line; it does not go with --json or --facet")
			}
			lv := v1.SearchLevel_SEARCH_LEVEL_SERIES
			level = renamedLevel(level)
			if level != "" {
				var ok bool
				if lv, ok = searchLevels[level]; !ok {
					return fault.New(fault.Invalid, fmt.Sprintf("--level is series, study or patient, not %q", output.Clean(level)))
				}
			}
			cond := ""
			if len(args) > 1 {
				cond = args[1]
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			var total *int64
			var lower bool
			var facets []*v1.FacetValue
			items, more, err := fetchPages(ctx, l, func(ctx context.Context, size int32, token string) ([]proto.Message, string, error) {
				res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.SearchResponse, error) {
					return c.Search.Search(ctx, &v1.SearchRequest{Tenant: args[0], Level: lv, Query: cond, PageSize: size, PageToken: token,
						Count: count, Facet: facet})
				})
				if err != nil {
					return nil, "", err
				}
				if res.TotalCount != nil {
					total, lower = res.TotalCount, res.GetTotalIsLowerBound()
				}
				facets = res.GetFacet()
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
				return rows, res.GetNextPageToken(), nil
			})
			if err != nil {
				return err
			}
			field := map[v1.SearchLevel]string{v1.SearchLevel_SEARCH_LEVEL_SERIES: "series", v1.SearchLevel_SEARCH_LEVEL_STUDY: "studies",
				v1.SearchLevel_SEARCH_LEVEL_PATIENT: "patients"}[lv]
			if a.opts.json {
				return a.write(func(w io.Writer) error {
					if err := output.JSONListTotal(w, field, items, more, total); err != nil {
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
			}
			if total != nil && lower {
				_, _ = fmt.Fprintf(a.env.Stderr, "nopacs: at least %d %s in all\n", *total, many)
			} else {
				a.totalNote(total, one, many)
			}
			return nil
		}),
	}
	cmd.Flags().StringVar(&level, "level", "", "what to list: series (default), study or patient")
	cmd.Flags().BoolVar(&count, "count", false, "also count the rows that match, up to the tenant's search.facet-rows")
	cmd.Flags().BoolVar(&refs, "refs", false, "write each row's reference alone, one per line, the form dataset download --refs-file reads")
	cmd.Flags().StringVar(&facet, "facet", "", "list the values of this field with how many rows have each")
	_ = cmd.RegisterFlagCompletionFunc("level", cobra.FixedCompletions([]string{"series", "study", "patient"}, cobra.ShellCompDirectiveNoFileComp))
	l.add(cmd)
	cmd.AddCommand(a.newSearchBackfill())
	cmd.AddCommand(a.newSearchAttributes())
	cmd.AddCommand(a.newExport())
	return cmd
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
	var seriesList, studies, patients [][]string
	for _, it := range items {
		switch s := it.(type) {
		case *v1.Series:
			seriesList = append(seriesList, []string{s.GetPatientLabel(), s.GetStudyLabel(), s.GetLabel(), output.Value(s.GetValuesWithheld(), s.GetModality()),
				seriesNumber(s), output.Value(s.GetValuesWithheld(), s.GetSeriesDescription()), count(s.GetInstanceCount()), output.Human(s.GetSizeBytes())})
		case *v1.Study:
			studies = append(studies, []string{s.GetPatientLabel(), s.GetLabel(), output.Value(s.GetValuesWithheld(), s.GetStudyDate()),
				count(s.GetSeriesCount()), count(s.GetInstanceCount()), output.Human(s.GetSizeBytes())})
		case *v1.Patient:
			patients = append(patients, []string{s.GetLabel(), count(s.GetStudyCount()), count(s.GetInstanceCount()), output.Human(s.GetSizeBytes())})
		}
	}
	switch {
	case len(seriesList) > 0:
		return output.Table(w, a.style(), []string{"PATIENT", "STUDY", "SERIES", "MODALITY", "NUMBER", "DESCRIPTION", "INSTANCES", "SIZE"}, seriesList)
	case len(studies) > 0:
		return output.Table(w, a.style(), []string{"PATIENT", "STUDY", "DATE", "SERIES", "INSTANCES", "SIZE"}, studies)
	case len(patients) > 0:
		return output.Table(w, a.style(), []string{"PATIENT", "STUDIES", "INSTANCES", "SIZE"}, patients)
	}
	return output.Table(w, a.style(), []string{"MATCHES"}, nil)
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
		}
		if _, err := fmt.Fprintln(w, output.Clean(ref)); err != nil {
			return err
		}
	}
	return nil
}
