// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"io"
	"strconv"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/lookupcsv"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// newProfileLookup builds "profile lookup".
func (a *app) newProfileLookup() *cobra.Command {
	return group("lookup", "Fill and list the lookup tables a profile's lookup rules read",
		`A lookup rule replaces a value by the code a table of the tenant gives it. The
table is keyed by the keyed hash of each value under the tenant's naming key,
never the value. Codes are assigned in order on first sight (on_missing assign),
or chosen by a person and imported here before the files arrive, for a rule
that holds a file whose value has no code (on_missing quarantine).

import needs the admin role on the tenant; list needs operator. Neither shows a
value or a code.`,
		a.newLookupImport(), a.newLookupList())
}

// newLookupImport builds "profile lookup import".
func (a *app) newLookupImport() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "import <tenant> <table> FILE|-",
		Short: "Import chosen codes into a lookup table from a CSV of value,code[,issuer[,namespace]]",
		Long: `Import the codes a person chose into a lookup table, from a CSV file of two
columns: the original value and its code. FILE "-" reads standard input. A first line "value,code" is a header.
A code is 1 to 16 of A-Z, 0-9 and _. The server stores each value as its keyed
hash, never as given, with its padding removed as an LO value's (spaces before
and after).

For a table a lookup rule on the Patient ID reads, a third column "issuer" gives
each Patient ID's Issuer of Patient ID (0010,0021) and a fourth, "namespace",
the receiver namespace of a Patient ID that comes with no issuer: a Patient ID
is unique only within its issuer, so the entry is stored by the keyed hash of
the patient identity, the Patient ID with its issuer or namespace, which is
what such a rule meets in a file from that issuer. An entry with both empty is
stored by its value alone, as in a file of two columns. Every line has the
first line's number of columns.

All or nothing, at most 10000 entries: an entry whose value the table already
gives the same code is counted unchanged. One value with two codes in the file,
or one code for two values, refuses the whole import naming the entry (its
place among the entries, the header not counted; exit 2). Values the table
gives another code, or codes it gives another value, refuse it too (exit 5),
answered by how many conflict, never which: an import cannot tell whether a
given person is in the table. Nothing is stored either way. One key makes at
most 10 imports an hour, stored or refused (exit 7 past it). The answer counts
what was added and what was unchanged; every import's audit entry, written
before the answer, counts the same, with no value and no code. Needs the admin
role on the tenant.`,
		Example: `  nopacs profile lookup import lab1 patients cohort-codes.csv
  nopacs profile lookup import lab1 patients cohort-codes.csv --json`,
		Args: exactArgs(3),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			var entries []*v1.LookupEntry
			var err error
			if args[2] == "-" {
				if a.env.Stdin == nil {
					return fault.New(fault.Invalid, "FILE - reads standard input, and there is none")
				}
				entries, err = lookupcsv.Read(a.env.Stdin, "standard input")
			} else {
				entries, err = lookupcsv.ReadFile(args[2])
			}
			if err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ImportLookupCodesResponse, error) {
				return c.Deid.ImportLookupCodes(ctx, &v1.ImportLookupCodesRequest{Tenant: args[0], Table: args[1], Entries: entries})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error {
				return output.Details(w, a.style(), []output.Pair{
					{Label: "Table", Value: res.GetTable()},
					{Label: "Added", Value: strconv.Itoa(int(res.GetAdded()))},
					{Label: "Unchanged", Value: strconv.Itoa(int(res.GetUnchanged()))},
					{Label: "Codes in the table", Value: strconv.FormatInt(res.GetCodes(), 10)},
				})
			})
		}),
	}
	return cmd
}

// newLookupList builds "profile lookup list".
func (a *app) newLookupList() *cobra.Command {
	var l listFlags
	cmd := &cobra.Command{
		Use:     "list <tenant>",
		Short:   "List a tenant's lookup tables with how many codes each holds",
		Long:    `List a tenant's lookup tables by name, each with how many codes it holds, imported and assigned together. No value and no code is shown. Needs the operator role on the tenant.`,
		Example: `  nopacs profile lookup list lab1`,
		Args:    exactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if err := l.check(); err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			items, more, err := fetchPages(ctx, l, func(ctx context.Context, size int32, token string) ([]*v1.LookupTable, string, error) {
				res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListLookupTablesResponse, error) {
					return c.Deid.ListLookupTables(ctx, &v1.ListLookupTablesRequest{Tenant: args[0], PageSize: size, PageToken: token})
				})
				if err != nil {
					return nil, "", err
				}
				return res.GetTables(), res.GetNextPageToken(), nil
			})
			if err != nil {
				return err
			}
			return listOut(a, "tables", items, more, func() error {
				rows := make([][]string, 0, len(items))
				for _, t := range items {
					rows = append(rows, []string{t.GetName(), strconv.FormatInt(t.GetCodes(), 10)})
				}
				return a.write(func(w io.Writer) error { return output.Table(w, a.style(), []string{"TABLE", "CODES"}, rows) })
			})
		}),
	}
	l.add(cmd)
	return cmd
}
