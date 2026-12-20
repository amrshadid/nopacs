// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/bagcheck"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// datasetDoc is the document of "dataset check --json".
type datasetDoc struct {
	Tenant   string         `json:"tenant"`
	Manifest string         `json:"manifest"`
	Present  int            `json:"present"`
	Changed  int            `json:"changed"`
	Missing  int            `json:"missing"`
	Files    []bagcheck.Row `json:"files"`
}

// newDataset builds the dataset noun.
func (a *app) newDataset() *cobra.Command {
	return group("dataset", "Download a set of files, make it a package, write down exactly which files it is, and check one",
		`A dataset is a set of files taken from a tenant. "dataset download" takes
one, checked as it arrives, into a directory or a bag (--layout bagit);
"dataset package" freezes a set as one archive behind one link, for a platform
to hand its user; "dataset snapshot" writes down which instances a set is and
the checksum of each, and copies no file; "dataset check" asks the tenant what
became of each file of a bag since. All need the reader role on the tenant;
making or deleting a snapshot needs operator.`,
		a.newDownload(), a.newDatasetCheck(), a.newPackage(), a.newSnapshot())
}

// newDatasetCheck builds "dataset check".
func (a *app) newDatasetCheck() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "check <tenant> <manifest>",
		Short: "Say which files of a downloaded bag the tenant still serves as they are",
		Long: `Read the manifest of a bag that "dataset download --layout bagit" wrote
(its manifest-sha256.txt, or the bag's directory) and ask the tenant, a thousand
files a call, what became of each file's instance since:

  present   the tenant serves the same bytes (a relabel since is said)
  changed   the tenant serves other bytes: a replace made a later revision
  missing   the instance was deleted, or the tenant holds no record of it

The manifest's checksums are compared with what the tenant serves now; the
files on disk are not read (a BagIt tool checks them against the manifest).
The command exits 1 when any file is changed or missing, so a script sees it.`,
		Example: `  nopacs dataset check lab1 ./study-bag
  nopacs dataset check lab1 ./study-bag/manifest-sha256.txt --json`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			path, entries, err := bagcheck.ReadManifest(args[1])
			if err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			doc := datasetDoc{Tenant: args[0], Manifest: path}
			doc.Files, err = bagcheck.Check(entries, func(members []*v1.InstanceRef) ([]*v1.ResolvedInstance, error) {
				res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ResolveInstancesResponse, error) {
					return c.Corrections.ResolveInstances(ctx, &v1.ResolveInstancesRequest{Tenant: args[0], Members: members})
				})
				return res.GetInstances(), err
			})
			if err != nil {
				return err
			}
			for _, f := range doc.Files {
				switch f.State {
				case bagcheck.Present:
					doc.Present++
				case bagcheck.Changed:
					doc.Changed++
				default:
					doc.Missing++
				}
			}
			if err := a.datasetOut(doc); err != nil {
				return err
			}
			if doc.Changed+doc.Missing > 0 {
				return fault.New(fault.Internal, fmt.Sprintf("%d of %d files are not as the manifest has them", doc.Changed+doc.Missing, len(doc.Files)))
			}
			return nil
		}),
	}
	return cmd
}

// datasetOut writes a check: with --json the whole document; otherwise the
// files that are not present, or relabeled, and the counts.
func (a *app) datasetOut(doc datasetDoc) error {
	if a.opts.json {
		return a.write(func(w io.Writer) error { return output.JSONValue(w, doc) })
	}
	return a.write(func(w io.Writer) error {
		rows := [][]string{}
		for _, f := range doc.Files {
			if f.State != bagcheck.Present || f.Detail != "" {
				rows = append(rows, []string{f.State, output.Clean(f.Path), output.Clean(f.Detail)})
			}
		}
		if len(rows) > 0 {
			if err := output.Table(w, a.style(), []string{"STATE", "FILE", "DETAIL"}, rows); err != nil {
				return err
			}
			if _, err := fmt.Fprintln(w); err != nil {
				return err
			}
		}
		_, err := fmt.Fprintf(w, "%d present, %d changed, %d missing, of %d files in %s\n", doc.Present, doc.Changed, doc.Missing, len(doc.Files), output.Clean(doc.Manifest))
		return err
	})
}
