// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
)

// The bounds of a manifest "dataset check" reads, so a damaged or planted
// file cannot take the machine's memory: a line is a SHA-256, two spaces and
// a path of four labels; ten million lines is far more than one bag holds.
const (
	maxManifestLine    = 64 << 10
	maxManifestEntries = 10_000_000
	// resolveBatch is the most pairs ResolveInstances takes in one call.
	resolveBatch = 1000
)

// The states "dataset check" gives a manifest's file.
const (
	datasetPresent = "present"
	datasetChanged = "changed"
	datasetMissing = "missing"
)

// manifestEntry is one payload line of a bag's manifest-sha256.txt.
type manifestEntry struct {
	// Path is the line's path, decoded, from the bag's directory.
	Path string
	// SHA256 is the checksum the line gives, in lowercase hexadecimal.
	SHA256 string
	// Patient, Study, Series and Instance are what the path names, in the
	// layout "download --layout bagit" writes: data/<patient>/<study>/
	// <series>/<instance id>.dcm.
	Patient, Study, Series, Instance string
}

// datasetRow is what "dataset check" says of one file.
type datasetRow struct {
	Path       string `json:"path"`
	InstanceID string `json:"instanceId"`
	State      string `json:"state"`
	// Detail says why a file is changed or missing, or where a present one
	// is now after a relabel.
	Detail string `json:"detail,omitempty"`
	// CurrentRevision and SHA256 are the revision the tenant serves now and
	// its checksum, when it serves one.
	CurrentRevision int32  `json:"currentRevision,omitempty"`
	SHA256          string `json:"sha256,omitempty"`
	// Correction is the correction that replaced or deleted the instance.
	Correction string `json:"correction,omitempty"`
	// Now is the instance's patient/study/series in the tenant now, when it
	// differs from the manifest's path.
	Now string `json:"now,omitempty"`
}

// datasetDoc is the document of "dataset check --json".
type datasetDoc struct {
	Tenant   string       `json:"tenant"`
	Manifest string       `json:"manifest"`
	Present  int          `json:"present"`
	Changed  int          `json:"changed"`
	Missing  int          `json:"missing"`
	Files    []datasetRow `json:"files"`
}

// decodeBagPath reverses the percent-encoding RFC 8493 2.1.3 asks of a
// manifest's path ("%25", "%0D", "%0A").
func decodeBagPath(p string) string {
	return strings.NewReplacer("%0D", "\r", "%0d", "\r", "%0A", "\n", "%0a", "\n", "%25", "%").Replace(p)
}

// readManifest reads a bag's manifest-sha256.txt (path, or the bag's
// directory holding it) into its entries, refusing a line that is not a
// checksum and a path of the layout "download --layout bagit" writes.
func readManifest(path string) (string, []manifestEntry, error) {
	if st, err := os.Stat(path); err == nil && st.IsDir() {
		path = filepath.Join(path, "manifest-sha256.txt")
	}
	f, err := os.Open(path) // #nosec G304 -- the manifest the person names.
	if err != nil {
		return path, nil, fault.Wrap(fault.Invalid, err, "cannot read the manifest "+output.Clean(path))
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 4096), maxManifestLine)
	var out []manifestEntry
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimRight(sc.Text(), "\r")
		if line == "" {
			continue
		}
		if len(out) == maxManifestEntries {
			return path, nil, fault.New(fault.Invalid, fmt.Sprintf("%s has more than %d files; check it in parts", output.Clean(path), maxManifestEntries))
		}
		e, err := manifestLine(line)
		if err != nil {
			return path, nil, fault.New(fault.Invalid, fmt.Sprintf("%s line %d: %s", output.Clean(path), n, err))
		}
		out = append(out, e)
	}
	if err := sc.Err(); err != nil {
		if errors.Is(err, bufio.ErrTooLong) {
			return path, nil, fault.New(fault.Invalid, fmt.Sprintf("%s has a line longer than %d bytes: it is not a manifest this program wrote", output.Clean(path), maxManifestLine))
		}
		return path, nil, fault.Wrap(fault.Invalid, err, "cannot read the manifest "+output.Clean(path))
	}
	if len(out) == 0 {
		return path, nil, fault.New(fault.Invalid, output.Clean(path)+" lists no file")
	}
	return path, out, nil
}

// manifestLine reads one line: "<sha256> <path>", the path under data/ in
// the layout a download writes.
func manifestLine(line string) (manifestEntry, error) {
	sum, rest, ok := strings.Cut(line, " ")
	if !ok || len(sum) != 64 || strings.Trim(strings.ToLower(sum), "0123456789abcdef") != "" {
		return manifestEntry{}, errors.New("not a SHA-256 followed by a path")
	}
	p := decodeBagPath(strings.TrimLeft(rest, " \t"))
	parts := strings.Split(p, "/")
	if len(parts) != 5 || parts[0] != "data" || !strings.HasSuffix(parts[4], ".dcm") {
		return manifestEntry{}, fmt.Errorf("%q is not data/<patient>/<study>/<series>/<instance>.dcm, the layout of \"dataset download --layout bagit\"", output.Clean(p))
	}
	e := manifestEntry{Path: p, SHA256: strings.ToLower(sum), Patient: parts[1], Study: parts[2], Series: parts[3], Instance: strings.TrimSuffix(parts[4], ".dcm")}
	for _, l := range []string{e.Patient, e.Study, e.Series, e.Instance} {
		if label.Check(l) != nil {
			return manifestEntry{}, fmt.Errorf("%q is not a path of labels and an instance id", output.Clean(p))
		}
	}
	return e, nil
}

// judge says what became of one manifest file from what ResolveInstances
// answered for its instance's first revision: the tenant's current bytes
// are compared with the manifest's checksum, so a bag of a revision that a
// replace made is present while it is still the one served.
func judge(e manifestEntry, r *v1.ResolvedInstance) datasetRow {
	row := datasetRow{Path: e.Path, InstanceID: e.Instance, CurrentRevision: r.GetCurrentRevision(), SHA256: r.GetSha256(), Correction: r.GetCorrection()}
	switch r.GetDisposition() {
	case v1.InstanceDisposition_INSTANCE_DISPOSITION_CURRENT, v1.InstanceDisposition_INSTANCE_DISPOSITION_SUPERSEDED:
		now := r.GetPatientLabel() + "/" + r.GetStudyLabel() + "/" + r.GetSeriesLabel()
		if now != e.Patient+"/"+e.Study+"/"+e.Series {
			row.Now = now
		}
		if r.GetSha256() == e.SHA256 {
			row.State = datasetPresent
			if row.Now != "" {
				row.Detail = "relabeled: now " + now
			}
			return row
		}
		row.State = datasetChanged
		row.Detail = fmt.Sprintf("the tenant serves revision %d, whose SHA-256 differs from the manifest's", r.GetCurrentRevision())
		if r.GetCorrection() != "" {
			row.Detail += " (replaced by correction " + r.GetCorrection() + ")"
		}
		return row
	case v1.InstanceDisposition_INSTANCE_DISPOSITION_DELETED:
		row.State, row.Detail = datasetMissing, "deleted by correction "+r.GetCorrection()
		return row
	}
	row.State, row.Detail = datasetMissing, "the tenant holds no record of this instance"
	return row
}

// newDataset builds the dataset noun.
func (a *app) newDataset() *cobra.Command {
	return group("dataset", "Download a set of files from the archive, and check one against it",
		`A dataset is a set of files taken from a tenant. "dataset download" takes
one, checked as it arrives, into a directory or a bag (--layout bagit);
"dataset check" asks the tenant what became of each file of a bag since. Both
need the reader role on the tenant.`,
		a.newDownload(), a.newDatasetCheck())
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
			path, entries, err := readManifest(args[1])
			if err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			doc := datasetDoc{Tenant: args[0], Manifest: path, Files: make([]datasetRow, 0, len(entries))}
			for start := 0; start < len(entries); start += resolveBatch {
				batch := entries[start:min(start+resolveBatch, len(entries))]
				members := make([]*v1.InstanceRef, len(batch))
				for i, e := range batch {
					// Every instance has a revision 1: what became of it,
					// and the revision served now, follow from it.
					members[i] = &v1.InstanceRef{InstanceId: e.Instance, Revision: 1}
				}
				res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ResolveInstancesResponse, error) {
					return c.Corrections.ResolveInstances(ctx, &v1.ResolveInstancesRequest{Tenant: args[0], Members: members})
				})
				if err != nil {
					return err
				}
				if len(res.GetInstances()) != len(batch) {
					return fault.New(fault.Internal, fmt.Sprintf("the server answered %d instances for %d asked", len(res.GetInstances()), len(batch)))
				}
				for i, r := range res.GetInstances() {
					row := judge(batch[i], r)
					switch row.State {
					case datasetPresent:
						doc.Present++
					case datasetChanged:
						doc.Changed++
					default:
						doc.Missing++
					}
					doc.Files = append(doc.Files, row)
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
			if f.State != datasetPresent || f.Detail != "" {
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
