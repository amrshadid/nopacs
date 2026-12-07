// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/newfile"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// newExport builds "search export".
func (a *app) newExport() *cobra.Command {
	var level, format, fields, to, order string
	var safe, force bool
	var limit int
	cmd := &cobra.Command{
		Use:   "export <tenant> [<condition>] [--level instance|series|study|patient] [--order 'FIELD [desc], ...'] [--format csv|jsonl] [--fields A,B] [--spreadsheet-safe] [--limit N] [--out FILE [--force]]",
		Short: "Write the rows of a search, with their values, as CSV or JSON Lines",
		Long: `Write one row for each patient, study, series or instance a condition finds (every row
of the level when there is none), with the labels that place it, its counts
and the search fields asked, as CSV (RFC 4180, a header line, several values of
one field joined by a backslash) or JSON Lines. The condition is the one
"nopacs search" takes. Without --fields a row holds every indexed attribute of
its level and above ("nopacs search attributes" lists them). An instance row
(--level instance) holds the labels of its patient, study and series, its SOP
Instance UID, SOP Class UID, Instance Number, size and archive time, then the
fields of an instance; it needs the instance rows built (see "search
attributes"). --order sorts the rows as "nopacs search --order" does.

The export is read a page at a time and written as it comes, so a tenant of
any size is exported with no more memory than a page. It is a stream of
separate reads: a row changed while it runs may appear twice or not at all.
The server ends it with proof that it reached the last row; a stream that
stops anywhere else (the server stopped, the connection broke) is refused:
the command says so and exits with an error, and a file named by --out is not
kept. A file already at --out is refused (exit 5) unless --force replaces it.
Without --out the rows go to standard output, which cannot be taken back.

--spreadsheet-safe writes a CSV cell that starts with =, +, -, @, a tab or a
carriage return with a leading apostrophe, so a spreadsheet shows it as text
instead of running it; a negative number starts with - and gets it too.

--limit N has the server stop after N rows; the export is still proved whole,
and a line on standard error says when rows that match were left out.
A key that may not see original values is exported what its search finds: no
row archived as received. Needs the reader role on the tenant.`,
		Example: `  nopacs search export lab1 'Modality == "MR"' --out mr.csv
  nopacs search export lab1 --level study --format jsonl --fields study.date,calling_ae
  nopacs search export lab1 'ImageType == "LOCALIZER"' --level instance --format jsonl --out localizers.jsonl
  nopacs search export lab1 'Modality == "CT"' --order 'study.date desc' --out ct.csv
  nopacs search export lab1 'SliceThickness < 1.5' --spreadsheet-safe --out thin.csv`,
		Args: rangeArgs(1, 2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			level = renamedLevel(level)
			switch level {
			case "", "series", "study", "patient", "instance":
			default:
				return fault.New(fault.Invalid, fmt.Sprintf("--level is instance, series, study or patient, not %q", output.Clean(level)))
			}
			switch format {
			case "", "csv", "jsonl":
			default:
				return fault.New(fault.Invalid, fmt.Sprintf("--format is csv or jsonl, not %q", output.Clean(format)))
			}
			if safe && format == "jsonl" {
				return fault.New(fault.Invalid, "--spreadsheet-safe applies to csv, which a spreadsheet opens")
			}
			params := url.Values{}
			set := func(k, v string) {
				if v != "" {
					params.Set(k, v)
				}
			}
			if len(args) > 1 {
				set("q", args[1])
			}
			set("level", level)
			sortBy, err := searchOrder(order)
			if err != nil {
				return err
			}
			set("order", orderText(sortBy))
			set("format", format)
			set("fields", fields)
			if safe {
				params.Set("spreadsheet_safe", "true")
			}
			if cmd.Flags().Changed("limit") {
				if limit < 1 {
					return fault.New(fault.Invalid, "--limit is at least 1")
				}
				params.Set("limit", strconv.Itoa(limit))
			}
			if to != "" && !force {
				if err := newfile.Absent(to, "export"); err != nil {
					if fault.KindOf(err) == fault.Precondition {
						return fault.New(fault.Precondition, fmt.Sprintf("%s exists; name another file with --out, or replace it with --force", output.Clean(to)))
					}
					return err
				}
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := c.OpenExport(ctx, args[0], params)
			if err != nil {
				return err
			}
			defer func() { _ = res.Body.Close() }()
			if res.StatusCode != http.StatusOK {
				return client.ExportFailure(res)
			}
			rows, err := a.exportBody(res, format == "jsonl", to, force)
			if err != nil {
				return err
			}
			_, _ = fmt.Fprintf(a.env.Stderr, "nopacs: exported %s\n", nounCount(int64(rows), "row", "rows"))
			if res.Trailer.Get(client.ExportMoreTrailer) == "true" {
				_, _ = fmt.Fprintf(a.env.Stderr, "nopacs: more rows match; --limit %d stopped the export there\n", limit)
			}
			return nil
		}),
	}
	cmd.Flags().StringVar(&level, "level", "", "what each row is: series (default), study, patient or instance")
	cmd.Flags().StringVar(&order, "order", "", orderFlagHelp)
	cmd.Flags().StringVar(&format, "format", "", "csv (default) or jsonl")
	cmd.Flags().StringVar(&fields, "fields", "", "the search fields to write, comma separated (default: every indexed attribute of the level and above)")
	cmd.Flags().BoolVar(&safe, "spreadsheet-safe", false, "write a CSV cell that starts with = + - @, a tab or a carriage return with a leading apostrophe")
	cmd.Flags().IntVar(&limit, "limit", 0, "write at most this many rows; the server stops there and the export is still whole (default: every row that matches)")
	cmd.Flags().StringVar(&to, "out", "", "write to this file, kept only when the export is whole (default: standard output); a file already there is refused unless --force")
	cmd.Flags().BoolVar(&force, "force", false, "with --out, replace a file already there")
	a.renameFlags(cmd, "to", "out")
	_ = cmd.RegisterFlagCompletionFunc("level", cobra.FixedCompletions([]string{"series", "study", "patient", "instance"}, cobra.ShellCompDirectiveNoFileComp))
	_ = cmd.RegisterFlagCompletionFunc("format", cobra.FixedCompletions([]string{"csv", "jsonl"}, cobra.ShellCompDirectiveNoFileComp))
	return cmd
}

// exportBody copies the body of an export to the file to, or to standard
// output when to is empty, and returns how many rows the server counted. An
// export whose end is not proved is an error, and its file is removed: the
// file is written beside its name and renamed only once the end is proved.
func (a *app) exportBody(res *http.Response, jsonl bool, to string, force bool) (int, error) {
	dest := a.env.Stdout
	var tmp *os.File
	if to != "" {
		var err error
		// Private from its first byte, on Windows too, where a mode set after
		// would only set the read-only attribute.
		tmp, err = newfile.CreatePart(to, "export")
		if err != nil {
			return 0, err
		}
		defer func() {
			if tmp != nil {
				_ = tmp.Close()
				_ = os.Remove(tmp.Name())
			}
		}()
		dest = tmp
	}
	tw := &client.TailWriter{W: dest}
	_, cerr := io.Copy(tw, res.Body)
	rows, err := client.ExportProved(res, jsonl, tw.Tail, cerr)
	if err != nil {
		return 0, err
	}
	if tmp == nil {
		return rows, nil
	}
	if err := tmp.Close(); err != nil {
		return 0, fault.Wrap(fault.Internal, err, "writing "+to+": "+err.Error())
	}
	name := tmp.Name()
	if force {
		if err := os.Rename(name, to); err != nil {
			return 0, fault.Wrap(fault.Internal, err, "cannot write "+to+": "+err.Error())
		}
	} else if err := newfile.Publish(name, to, "export"); err != nil {
		// Publish removed the temporary; a file that appeared while the export
		// was written is not replaced.
		tmp = nil
		return 0, err
	}
	tmp = nil
	return rows, nil
}
