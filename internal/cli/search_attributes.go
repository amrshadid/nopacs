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

// newSearchAttributes builds "search attributes".
func (a *app) newSearchAttributes() *cobra.Command {
	return &cobra.Command{
		Use:   "attributes <tenant>",
		Short: "List the fields a search can name, with what each holds",
		Long: `List the fields a condition of "search" can name: the DICOM attributes the
tenant's search tables hold and the catalog fields (study.date,
patient.label, ...). Each has its kind (text, code, person name, number, date,
time, date and time, UID), an example value as a condition writes it, and one
line saying what it holds. "ALSO NAMED" lists the DICOM keywords and tags a
condition may write instead (StudyInstanceUID or (0020,000D) for
study.study_uid); ModalitiesInStudy, on Modality, is named at the study level
only, where it means a study holding a series of that modality. A search
records the field itself, whichever name was written. "SORTABLE" says whether
--order may name the field and for a search of which level: a field with
several values per row (ImageType, PatientName) has none to sort by. An attribute is "ready"
when it is filled for every series;
one still being filled is refused by a search until a backfill job has ended
(see "search backfill"), and says how many series the last backfill could not
read. An attribute the tenant added ("search attribute add") is marked (extra)
and shows its state: ready, building while its job fills it, or removing.
INSTANCE ATTRIBUTES lists the fields of an instance's own row, searched
with --level instance and inside has instance (...); they share one state: until
the instance rows of files archived earlier are built ("search backfill <tenant> instance"),
a search at that level, or reaching it, is refused, and every one is shown as
filling. It needs the reader role on the tenant.`,
		Example: `  nopacs search attributes lab1
  nopacs search attributes lab1 --json`,
		Args: exactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListSearchAttributesResponse, error) {
				return c.Search.ListSearchAttributes(ctx, &v1.ListSearchAttributesRequest{Tenant: args[0]})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error { return searchAttributesTable(a, w, res) })
		}),
	}
}

// searchAttributesTable writes the fields of a search: the catalog fields
// first, then each attribute, with the other names a condition may give it
// and its state.
func searchAttributesTable(a *app, w io.Writer, res *v1.ListSearchAttributesResponse) error {
	var rows [][]string
	for _, f := range res.GetCatalogFields() {
		rows = append(rows, []string{output.Clean(f.GetField()), aliasesCell(f.GetAliases(), ""), output.Clean(f.GetKind()), output.Clean(f.GetExample()),
			sortableCell(f.GetSortable(), f.GetLevel()), "ready", output.Clean(f.GetDescription())})
	}
	for _, f := range res.GetAttributes() {
		state := "ready"
		if !f.GetReady() {
			state = "filling"
		}
		name := output.Clean(f.GetField())
		if f.GetExtra() {
			// An attribute the tenant added: marked, and in the state its
			// job has reached (building, or removing until the job ends).
			name += " (extra)"
			if s := f.GetState(); s != "" {
				state = output.Clean(s)
			}
		}
		if n := f.GetSeriesSkipped(); n > 0 {
			state += ", " + strconv.FormatInt(n, 10) + " series skipped"
		}
		kind := output.Clean(f.GetKind())
		if f.GetMulti() {
			kind += ", several"
		}
		rows = append(rows, []string{name, aliasesCell(f.GetAliases(), f.GetAliasLevel()), kind, output.Clean(f.GetExample()),
			sortableCell(f.GetSortable(), "series"), state, output.Clean(f.GetDescription())})
	}
	header := []string{"FIELD", "ALSO NAMED", "KIND", "EXAMPLE", "SORTABLE", "STATE", "WHAT IT HOLDS"}
	if err := output.Table(w, a.style(), header, rows); err != nil {
		return err
	}
	if len(res.GetInstanceAttributes()) == 0 {
		return nil
	}
	// The instance rows have their own attributes and their own state: a
	// search at the instance level, or reaching it, waits until they are all
	// built.
	rows = nil
	for _, f := range res.GetInstanceAttributes() {
		state := "ready"
		if !f.GetReady() {
			state = "filling"
		}
		if n := f.GetSeriesSkipped(); n > 0 {
			state += ", " + strconv.FormatInt(n, 10) + " series skipped"
		}
		kind := output.Clean(f.GetKind())
		if f.GetMulti() {
			kind += ", several"
		}
		rows = append(rows, []string{output.Clean(f.GetField()), aliasesCell(f.GetAliases(), f.GetAliasLevel()), kind, output.Clean(f.GetExample()),
			sortableCell(f.GetSortable(), "instance"), state, output.Clean(f.GetDescription())})
	}
	if _, err := fmt.Fprintln(w, "\nINSTANCE ATTRIBUTES (what a search with --level instance, or has instance (...), can name)"); err != nil {
		return err
	}
	return output.Table(w, a.style(), header, rows)
}

// sortableCell says whether a search may be sorted by a field (--order), and
// of which level: "yes (study)" for study.date, "no" for a field with
// several values per row or none to sort by.
func sortableCell(sortable bool, level string) string {
	if !sortable {
		return "no"
	}
	return "yes (" + output.Clean(level) + ")"
}

// aliasesCell writes the other names of a field, joined by commas, with the
// one level they are named at when they are kept to it; "-" for none.
func aliasesCell(aliases []string, level string) string {
	if len(aliases) == 0 {
		return "-"
	}
	text := output.Clean(strings.Join(aliases, ", "))
	if level != "" {
		text += " (at level " + output.Clean(level) + ")"
	}
	return text
}
