package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// The trailers that prove an export reached its last row (the server's
// route sends them after the last byte).
const (
	exportRowsTrailer     = "Nopacs-Rows"
	exportCompleteTrailer = "Nopacs-Complete"
	// exportMoreTrailer is "true" when --limit stopped the export before
	// rows that match.
	exportMoreTrailer = "Nopacs-More"
)

// tailWriter passes what it is given to w and keeps the last bytes, which
// hold the end line of JSON Lines.
type tailWriter struct {
	w    io.Writer
	tail []byte
}

// Write writes p to the destination and remembers its last bytes.
func (t *tailWriter) Write(p []byte) (int, error) {
	n, err := t.w.Write(p)
	t.tail = append(t.tail, p[:n]...)
	if len(t.tail) > 512 {
		t.tail = t.tail[len(t.tail)-512:]
	}
	return n, err
}

// newExport builds "search export".
func (a *app) newExport() *cobra.Command {
	var level, format, fields, to string
	var safe bool
	var limit int
	cmd := &cobra.Command{
		Use:   "export <tenant> [<condition>] [--level series|study|patient] [--format csv|jsonl] [--fields A,B] [--spreadsheet-safe] [--limit N] [--out FILE]",
		Short: "Write the rows of a search, with their values, as CSV or JSON Lines",
		Long: `Write one row for each patient, study or series a condition finds (every row
of the level when there is none), with the labels that place it, its counts
and the search fields asked, as CSV (RFC 4180, a header line, several values of
one field joined by a backslash) or JSON Lines. The condition is the one
"nopacs search" takes. Without --fields a row holds every indexed attribute of
its level and above ("nopacs search attributes" lists them).

The export is read a page at a time and written as it comes, so a tenant of
any size is exported with no more memory than a page. It is a stream of
separate reads: a row changed while it runs may appear twice or not at all.
The server ends it with proof that it reached the last row; a stream that
stops anywhere else (the server stopped, the connection broke) is refused:
the command says so and exits with an error, and a file named by --out is not
kept. Without --out the rows go to standard output, which cannot be taken back.

--spreadsheet-safe writes a CSV cell that starts with =, +, -, @, a tab or a
carriage return with a leading apostrophe, so a spreadsheet shows it as text
instead of running it; a negative number starts with - and gets it too.

--limit N has the server stop after N rows; the export is still proved whole,
and a line on standard error says when rows that match were left out.
A key that may not see original values is exported what its search finds: no
row archived as received. Needs the reader role on the tenant.`,
		Example: `  nopacs search export lab1 'Modality == "MR"' --out mr.csv
  nopacs search export lab1 --level study --format jsonl --fields study.date,calling_ae
  nopacs search export lab1 'SliceThickness < 1.5' --spreadsheet-safe --out thin.csv`,
		Args: rangeArgs(1, 2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			level = renamedLevel(level)
			switch level {
			case "", "series", "study", "patient":
			default:
				return fault.New(fault.Invalid, fmt.Sprintf("--level is series, study or patient, not %q", output.Clean(level)))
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
			rows, err := a.exportBody(res, format == "jsonl", to)
			if err != nil {
				return err
			}
			_, _ = fmt.Fprintf(a.env.Stderr, "nopacs: exported %d rows\n", rows)
			if res.Trailer.Get(exportMoreTrailer) == "true" {
				_, _ = fmt.Fprintf(a.env.Stderr, "nopacs: more rows match; --limit %d stopped the export there\n", limit)
			}
			return nil
		}),
	}
	cmd.Flags().StringVar(&level, "level", "", "what each row is: series (default), study or patient")
	cmd.Flags().StringVar(&format, "format", "", "csv (default) or jsonl")
	cmd.Flags().StringVar(&fields, "fields", "", "the search fields to write, comma separated (default: every indexed attribute of the level and above)")
	cmd.Flags().BoolVar(&safe, "spreadsheet-safe", false, "write a CSV cell that starts with = + - @, a tab or a carriage return with a leading apostrophe")
	cmd.Flags().IntVar(&limit, "limit", 0, "write at most this many rows; the server stops there and the export is still whole (default: every row that matches)")
	cmd.Flags().StringVar(&to, "out", "", "write to this file, kept only when the export is whole (default: standard output)")
	a.renameFlags(cmd, "to", "out")
	_ = cmd.RegisterFlagCompletionFunc("level", cobra.FixedCompletions([]string{"series", "study", "patient"}, cobra.ShellCompDirectiveNoFileComp))
	_ = cmd.RegisterFlagCompletionFunc("format", cobra.FixedCompletions([]string{"csv", "jsonl"}, cobra.ShellCompDirectiveNoFileComp))
	return cmd
}

// exportBody copies the body of an export to the file to, or to standard
// output when to is empty, and returns how many rows the server counted. An
// export whose end is not proved is an error, and its file is removed: the
// file is written beside its name and renamed only once the end is proved.
func (a *app) exportBody(res *http.Response, jsonl bool, to string) (int, error) {
	dest := a.env.Stdout
	var tmp *os.File
	if to != "" {
		var err error
		tmp, err = os.CreateTemp(filepath.Dir(to), ".nopacs-export-*")
		if err != nil {
			return 0, fault.Wrap(fault.Internal, err, "cannot write "+to+": "+err.Error())
		}
		defer func() {
			if tmp != nil {
				_ = tmp.Close()
				_ = os.Remove(tmp.Name())
			}
		}()
		dest = tmp
	}
	tw := &tailWriter{w: dest}
	_, cerr := io.Copy(tw, res.Body)
	rows, err := exportProved(res, jsonl, tw.tail, cerr)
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
	if err := os.Chmod(name, 0o600); err != nil {
		return 0, fault.Wrap(fault.Internal, err, "cannot write "+to+": "+err.Error())
	}
	if err := os.Rename(name, to); err != nil {
		return 0, fault.Wrap(fault.Internal, err, "cannot write "+to+": "+err.Error())
	}
	tmp = nil
	return rows, nil
}

// exportProved checks that an export's body was read to its end and that the
// server proved it whole: no read error, the trailer Nopacs-Complete true, a
// Nopacs-Rows count, and for JSON Lines a last line {"_end": true, "rows": N}
// with the same N. It returns the rows counted.
func exportProved(res *http.Response, jsonl bool, tail []byte, readErr error) (int, error) {
	cut := func(why string) error {
		return fault.New(fault.Unavailable, "the export is not whole ("+why+"): the server did not prove it reached the last row, so what was written is incomplete; run it again")
	}
	if readErr != nil {
		return 0, cut("the stream broke: " + readErr.Error())
	}
	if res.Trailer.Get(exportCompleteTrailer) != "true" {
		return 0, cut("the answer has no " + exportCompleteTrailer + " trailer")
	}
	rows, err := strconv.Atoi(res.Trailer.Get(exportRowsTrailer))
	if err != nil || rows < 0 {
		return 0, cut("the answer has no " + exportRowsTrailer + " trailer")
	}
	if jsonl {
		last := tail
		if i := strings.LastIndex(strings.TrimSuffix(string(tail), "\n"), "\n"); i >= 0 {
			last = tail[i+1:]
		}
		var end struct {
			End  bool `json:"_end"`
			Rows int  `json:"rows"`
		}
		if json.Unmarshal([]byte(strings.TrimSpace(string(last))), &end) != nil || !end.End || end.Rows != rows {
			return 0, cut("the last line is not the end line for " + strconv.Itoa(rows) + " rows")
		}
	}
	return rows, nil
}
