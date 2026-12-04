// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"io"
	"strconv"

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
time, date and time), an example value as a condition writes it, and one line
saying what it holds. An attribute is "ready" when it is filled for every series;
one still being filled is refused by a search until a backfill job has ended
(see "search backfill"), and says how many series the last backfill could not
read. It needs the reader role on the tenant.`,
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
// first, then each attribute, with its state.
func searchAttributesTable(a *app, w io.Writer, res *v1.ListSearchAttributesResponse) error {
	var rows [][]string
	for _, f := range res.GetCatalogFields() {
		rows = append(rows, []string{output.Clean(f.GetField()), output.Clean(f.GetKind()), output.Clean(f.GetExample()), "ready", output.Clean(f.GetDescription())})
	}
	for _, f := range res.GetAttributes() {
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
		rows = append(rows, []string{output.Clean(f.GetField()), kind, output.Clean(f.GetExample()), state, output.Clean(f.GetDescription())})
	}
	return output.Table(w, a.style(), []string{"FIELD", "KIND", "EXAMPLE", "STATE", "WHAT IT HOLDS"}, rows)
}
