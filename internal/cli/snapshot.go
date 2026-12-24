// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// newSnapshot builds "dataset snapshot".
func (a *app) newSnapshot() *cobra.Command {
	return group("snapshot", "Write down exactly which instances a set is, and later say what became of each",
		`A dataset snapshot is a list that never changes: the instances a search or a
list of UIDs named at one moment, each with the SHA-256 and size of its bytes,
its revision and the profile that de-identified it. Train a model or run a study
on a set, keep its snapshot, and "which images, exactly?" has an answer later.

One number stands for the whole set: the digest, the SHA-256 of the list. Put it
in a paper or beside a model; whoever holds the list checks it with sha256sum,
with no access to the archive ("members --lines" writes that list).

A snapshot copies no file and keeps none. A delete, a purge, a hold and a
retention rule act on its instances as if it did not exist. To keep the files
too, export it: "dataset package create <tenant> --snapshot <id>".

"create" makes one, "show" and "list" say what there is, "members" lists its
instances as they were, "resolve" says what became of each since, "delete"
removes the list. Making and deleting need the operator role on the tenant; the
rest, reader.`,
		a.newSnapshotCreate(), a.newSnapshotShow(), a.newSnapshotList(), a.newSnapshotMembers(), a.newSnapshotResolve(), a.newSnapshotDelete())
}

// snapshotUIDs reads the UIDs a snapshot is made of from a file, one a line;
// blank lines and lines starting with # are passed over.
func (a *app) snapshotUIDs(path string) ([]string, error) {
	r := a.env.Stdin
	if path == "-" && r == nil {
		return nil, fault.New(fault.Invalid, "--uids-file - reads standard input, and there is none")
	}
	if path != "-" {
		f, err := os.Open(path) // #nosec G304 -- the file the person named with --uids-file
		if err != nil {
			return nil, fault.Wrap(fault.Invalid, err, "cannot read "+output.Clean(path)+": "+err.Error())
		}
		defer func() { _ = f.Close() }()
		r = f
	}
	var out []string
	sc := bufio.NewScanner(r)
	for line := 1; sc.Scan(); line++ {
		uid := strings.TrimSpace(sc.Text())
		if uid == "" || strings.HasPrefix(uid, "#") {
			continue
		}
		if err := tenant.ValidateInstanceUID(uid); err != nil {
			return nil, fault.New(fault.Invalid, fmt.Sprintf("%s: line %d is not a UID", output.Clean(path), line))
		}
		out = append(out, uid)
	}
	if err := sc.Err(); err != nil {
		return nil, fault.Wrap(fault.Invalid, err, "cannot read "+output.Clean(path)+": "+err.Error())
	}
	if len(out) == 0 {
		return nil, fault.New(fault.Invalid, output.Clean(path)+" names no UID")
	}
	return out, nil
}

// newSnapshotCreate builds "dataset snapshot create".
func (a *app) newSnapshotCreate() *cobra.Command {
	var search, level, uidsFile, description, idempotencyKey string
	cmd := &cobra.Command{
		Use:   "create <tenant> [<uid>...] [--search COND [--level series|study|patient|instance]] [--uids-file FILE] [--description TEXT]",
		Short: "Write down which instances a search or a list of UIDs names now",
		Long: `Make a dataset snapshot of the instances a search finds (--search, in the
language of "nopacs search"), of those under the UIDs named, or of both together,
each once. A UID is a Study, a Series or a SOP Instance UID as the archive holds
it, and takes every instance under it; --uids-file reads them from a file. At
most 60000 UIDs make one snapshot.

The set is the catalog at one moment, the snapshot's time: what is archived,
replaced or deleted while it is made is wholly in or wholly out. A UID the tenant
holds nothing under refuses the whole snapshot, so none silently lacks what was
asked for.

A tenant's settings bound it: dataset.members, the instances of one snapshot
(200000 unless changed), and dataset.snapshots, how many a tenant keeps. A large
snapshot is one long write: on the SQLite database, files that arrive meanwhile
wait for it (about 4 seconds for 200000 instances). Needs the operator role on
the tenant.`,
		Example: `  nopacs dataset snapshot create lab1 --search 'Modality == "MR"' --description "brain model v3, training set"
  nopacs dataset snapshot create lab1 --search 'StudyDate >= 2026-01-01' --level study
  nopacs dataset snapshot create lab1 2.25.1234567890 --json
  nopacs dataset snapshot create lab1 --uids-file series-uids.txt`,
		Args: rangeArgs(1, tenant.MaxDatasetUIDs+1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			req := &v1.CreateDatasetRequest{Tenant: args[0], Uids: args[1:], Search: search, Description: description, IdempotencyKey: idempotencyKey}
			if level = renamedLevel(level); level != "" {
				var ok bool
				if req.Level, ok = searchLevels[level]; !ok {
					return fault.New(fault.Invalid, fmt.Sprintf("--level is instance, series, study or patient, not %q", output.Clean(level)))
				}
				if search == "" {
					return fault.New(fault.Invalid, "--level is the level of --search: give a condition too")
				}
			}
			if uidsFile != "" {
				more, err := a.snapshotUIDs(uidsFile)
				if err != nil {
					return err
				}
				req.Uids = append(req.Uids, more...)
			}
			if n := len(req.GetUids()); n > tenant.MaxDatasetUIDs {
				return fault.New(fault.Invalid, fmt.Sprintf("%d UIDs are given and one snapshot is made of at most %d: name the series or studies instead of their instances, or use --search", n, tenant.MaxDatasetUIDs))
			}
			if search == "" && len(req.GetUids()) == 0 {
				return fault.New(fault.Invalid, "name what the snapshot holds: --search, UIDs after the tenant, or --uids-file")
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.CreateDatasetResponse, error) {
				return c.Datasets.CreateDataset(ctx, req)
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error {
				d := res.GetDataset()
				if d.GetWithheld() {
					// A masked key whose members' study holds more than it may read.
					if _, err := fmt.Fprintf(w, "made snapshot %s as the catalog was at %s\n", output.Clean(d.GetId()), a.when(d.GetCreateTime())); err != nil {
						return err
					}
					return output.Details(w, a.style(), a.snapshotDetails(d))
				}
				if _, err := fmt.Fprintf(w, "made snapshot %s of %s (%s) as the catalog was at %s\ndigest %s\n", output.Clean(d.GetId()),
					nounCount(d.GetMembers(), "instance", "instances"), output.Human(d.GetBytes()), a.when(d.GetCreateTime()), output.Clean(d.GetDigest())); err != nil {
					return err
				}
				_, err := fmt.Fprintf(w, "It copies no file and keeps none from being deleted: to keep the files, export it with \"nopacs dataset package create %s --snapshot %s\".\n", output.Clean(args[0]), output.Clean(d.GetId()))
				return err
			})
		}),
	}
	fl := cmd.Flags()
	fl.StringVar(&search, "search", "", "the instances of what this condition finds, written as in the search command")
	fl.StringVar(&level, "level", "", "the level --search lists: series (the default), study, patient or instance; each is taken whole")
	fl.StringVar(&uidsFile, "uids-file", "", "a file of Study, Series or SOP Instance UIDs, one per line, blank lines and lines starting with # ignored; - reads standard input")
	fl.StringVar(&description, "description", "", "what the snapshot is for, in words that hold no patient's name (at most 256 bytes)")
	addIdempotencyKeyFlag(cmd, &idempotencyKey)
	_ = cmd.RegisterFlagCompletionFunc("level", cobra.FixedCompletions([]string{"series", "study", "patient", "instance"}, cobra.ShellCompDirectiveNoFileComp))
	return cmd
}

// snapshotDetails lists one snapshot as labeled values.
func (a *app) snapshotDetails(d *v1.Dataset) []output.Pair {
	if d.GetWithheld() {
		return []output.Pair{
			{Label: "ID", Value: output.Clean(d.GetId())},
			{Label: "Made", Value: a.when(d.GetCreateTime())},
			{Label: "Made by", Value: output.Maker(output.Clean(d.GetKeyId()))},
			{Label: "Withheld", Value: "its totals, digest and description: this masked key may not read every instance of it"},
		}
	}
	pairs := []output.Pair{
		{Label: "ID", Value: output.Clean(d.GetId())},
		{Label: "Instances", Value: fmt.Sprintf("%d (%s)", d.GetMembers(), output.Human(d.GetBytes()))},
		{Label: "Digest", Value: output.Clean(d.GetDigest())},
		{Label: "Made", Value: a.when(d.GetCreateTime())},
		{Label: "Made by", Value: output.Maker(output.Clean(d.GetKeyId()))},
		{Label: "Description", Value: output.Dash(output.Clean(d.GetDescription()))},
	}
	if d.GetMasked() {
		pairs = append(pairs, output.Pair{Label: "Masked", Value: "made by a masked key: only the instances that key could read"})
	}
	return pairs
}

// newSnapshotShow builds "dataset snapshot show".
func (a *app) newSnapshotShow() *cobra.Command {
	return &cobra.Command{
		Use:   "show <tenant> <id>",
		Short: "Show one snapshot: its moment, its totals and its digest",
		Long: `Show one dataset snapshot: the moment whose catalog it is, how many instances of
how many bytes it names, its digest, who made it and what it is for. None of it
ever changes; "dataset snapshot resolve" says what became of its instances.

The digest is the SHA-256 of the list "dataset snapshot members --lines" writes.
Needs the reader role on the tenant.`,
		Example: `  nopacs dataset snapshot show lab1 4dyhzryw4guj37xyhthvtdavai
  nopacs dataset snapshot show lab1 4dyhzryw4guj37xyhthvtdavai --json`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetDatasetResponse, error) {
				return c.Datasets.GetDataset(ctx, &v1.GetDatasetRequest{Tenant: args[0], Id: args[1]})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error { return output.Details(w, a.style(), a.snapshotDetails(res.GetDataset())) })
		}),
	}
}

// newSnapshotList builds "dataset snapshot list".
func (a *app) newSnapshotList() *cobra.Command {
	var l listFlags
	cmd := &cobra.Command{
		Use:   "list <tenant>",
		Short: "List a tenant's dataset snapshots, newest first",
		Long: `List a tenant's dataset snapshots, newest first, with the moment, the size and
the purpose of each. A masked key is told that they exist, not what they hold:
"dataset snapshot show" says it when the key may read every instance of one.
Needs the reader role on the tenant.`,
		Example: `  nopacs dataset snapshot list lab1
  nopacs dataset snapshot list lab1 --all --json`,
		Args: exactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if err := l.check(); err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			got, more, err := fetchPages(ctx, l, func(ctx context.Context, size int32, token string) ([]*v1.Dataset, string, error) {
				res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListDatasetsResponse, error) {
					return c.Datasets.ListDatasets(ctx, &v1.ListDatasetsRequest{Tenant: args[0], PageSize: size, PageToken: token})
				})
				return res.GetDatasets(), res.GetNextPageToken(), err
			})
			if err != nil {
				return err
			}
			return listOutAs(a, "datasets", "no dataset snapshot", got, more, func() error {
				rows := make([][]string, 0, len(got))
				for _, d := range got {
					size, about := output.Human(d.GetBytes()), output.Dash(output.Clean(d.GetDescription()))
					if d.GetWithheld() {
						size, about = "withheld", "withheld"
					}
					rows = append(rows, []string{output.Clean(d.GetId()), a.when(d.GetCreateTime()), output.DatasetMembers(d), size, output.Maker(output.Clean(d.GetKeyId())), about})
				}
				return a.write(func(w io.Writer) error {
					return output.Table(w, a.style(), []string{"ID", "MADE", "INSTANCES", "SIZE", "MADE BY", "DESCRIPTION"}, rows)
				})
			})
		}),
	}
	l.add(cmd)
	return cmd
}

// datasetLine writes a member as the line of the snapshot's list its digest is
// of (tenant.DatasetLine).
func datasetLine(m *v1.DatasetMember) string {
	return tenant.DatasetLine(m.GetSha256(), m.GetSize(), m.GetSopInstanceUid(), int(m.GetRevision()), m.GetSeriesUid(), m.GetStudyUid(), m.GetPatientId(), m.GetProfile())
}

// newSnapshotMembers builds "dataset snapshot members".
func (a *app) newSnapshotMembers() *cobra.Command {
	var l listFlags
	var lines bool
	cmd := &cobra.Command{
		Use:   "members <tenant> <id> [--lines]",
		Short: "List a snapshot's instances as they were, or write the list its digest is of",
		Long: `List a dataset snapshot's instances as they were at its moment, in ascending
order of their SOP Instance UIDs. It says nothing of what became of them since:
"dataset snapshot resolve" does.

--lines writes the whole list in the form the digest is of, one line an
instance, its fields separated by a tab: SHA-256, size, SOP Instance UID,
revision, Series Instance UID, Study Instance UID, patient id, and the profile
as name@version or "-". Redirect it to a file and keep that: sha256sum of it
prints the snapshot's digest. To a masked key the list leaves out what it may not
read, and then has another digest. Needs the reader role on the tenant.`,
		Example: `  nopacs dataset snapshot members lab1 4dyhzryw4guj37xyhthvtdavai --limit 20
  nopacs dataset snapshot members lab1 4dyhzryw4guj37xyhthvtdavai --lines`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if lines {
				if a.opts.json || cmd.Flags().Changed("limit") {
					return fault.New(fault.Invalid, "--lines writes the whole list as its digest is of it; it does not go with --json or --limit")
				}
				l.all = true
			}
			if err := l.check(); err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			got, more, err := fetchPages(ctx, l, func(ctx context.Context, size int32, token string) ([]*v1.DatasetMember, string, error) {
				res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListDatasetMembersResponse, error) {
					return c.Datasets.ListDatasetMembers(ctx, &v1.ListDatasetMembersRequest{Tenant: args[0], Id: args[1], PageSize: size, PageToken: token})
				})
				return res.GetMembers(), res.GetNextPageToken(), err
			})
			if err != nil {
				return err
			}
			if lines {
				return a.write(func(w io.Writer) error {
					for _, m := range got {
						if _, err := io.WriteString(w, datasetLine(m)); err != nil {
							return err
						}
					}
					return nil
				})
			}
			return listOutAs(a, "members", "no instance this key may read", got, more, func() error {
				rows := make([][]string, 0, len(got))
				for _, m := range got {
					size := "-"
					if m.GetSha256() != "" {
						size = output.Human(m.GetSize())
					}
					rows = append(rows, []string{output.Clean(m.GetSopInstanceUid()), fmt.Sprint(m.GetRevision()), output.Dash(output.Clean(m.GetSha256())), size, output.Clean(m.GetPatientId()), output.Dash(output.Clean(m.GetProfile()))})
				}
				return a.write(func(w io.Writer) error {
					return output.Table(w, a.style(), []string{"INSTANCE", "REVISION", "SHA-256", "SIZE", "PATIENT ID", "PROFILE"}, rows)
				})
			})
		}),
	}
	cmd.Flags().BoolVar(&lines, "lines", false, "write the whole list, a tab-separated line an instance, exactly as the digest is computed over it")
	l.add(cmd)
	return cmd
}

// resolvedJSON is the document of "dataset snapshot resolve --json": the
// counts over the whole snapshot and the members that are not current.
type resolvedJSON struct {
	Tenant  string             `json:"tenant"`
	ID      string             `json:"id"`
	Members int64              `json:"members"`
	Counts  map[string]int64   `json:"counts"`
	Changed []resolvedRowsJSON `json:"changed"`
}

// resolvedRowsJSON is one member that is not current.
type resolvedRowsJSON struct {
	SOPInstanceUID  string `json:"sopInstanceUid"`
	State           string `json:"state"`
	Revision        int32  `json:"revision"`
	CurrentRevision int32  `json:"currentRevision,omitempty"`
	Correction      string `json:"correction,omitempty"`
	Detail          string `json:"detail,omitempty"`
}

// datasetStateOrder is the states in the order they are told.
var datasetStateOrder = []v1.DatasetMemberState{
	v1.DatasetMemberState_DATASET_MEMBER_STATE_CURRENT, v1.DatasetMemberState_DATASET_MEMBER_STATE_SUPERSEDED,
	v1.DatasetMemberState_DATASET_MEMBER_STATE_WITHDRAWN, v1.DatasetMemberState_DATASET_MEMBER_STATE_OFFLINE,
}

// newSnapshotResolve builds "dataset snapshot resolve".
func (a *app) newSnapshotResolve() *cobra.Command {
	var catalogOnly, countsOnly bool
	cmd := &cobra.Command{
		Use:   "resolve <tenant> <id> [--catalog-only] [--counts]",
		Short: "Say what became of each instance of a snapshot",
		Long: `Ask what became of every instance of a dataset snapshot since it was made:

  current      the archive serves the very bytes the snapshot names
  superseded   the instance was replaced or edited: other bytes are served now
  withdrawn    the instance was deleted
  offline      the same bytes, which cannot be read right now (an archive tier,
               a missing or damaged file, a storage that does not answer)

It prints how many are in each state and the instances that are not current
(--counts leaves those out). The archive never serves another revision in place of
the one the snapshot names.

Each current instance's file is asked for at its storage, which takes a while for
a large snapshot; --catalog-only asks the catalog alone, and then no instance is
called offline. The command exits 1 when any instance is not current, so a script
sees it. Needs the reader role on the tenant.`,
		Example: `  nopacs dataset snapshot resolve lab1 4dyhzryw4guj37xyhthvtdavai
  nopacs dataset snapshot resolve lab1 4dyhzryw4guj37xyhthvtdavai --catalog-only --counts --json`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			doc, err := a.resolveSnapshot(ctx, cmd, c, args[0], args[1], catalogOnly)
			if err != nil {
				return err
			}
			n := len(doc.Changed)
			if countsOnly {
				doc.Changed = []resolvedRowsJSON{}
			}
			if err := a.writeResolved(doc); err != nil {
				return err
			}
			if n > 0 {
				return &answeredError{fault.New(fault.Internal, fmt.Sprintf("%d of %d instances are not as the snapshot names them", n, doc.Members))}
			}
			return nil
		}),
	}
	cmd.Flags().BoolVar(&countsOnly, "counts", false, "print only how many instances are in each state, not which")
	cmd.Flags().BoolVar(&catalogOnly, "catalog-only", false, "ask the catalog alone and no storage: faster, and no instance is then called offline")
	return cmd
}

// answeredError is the end of a command that wrote its whole answer and exits 1
// for what the answer says, so a script sees it. To an assistant the answer is
// no failure (mcpTools.runArgv).
type answeredError struct{ err error }

func (e *answeredError) Error() string { return e.err.Error() }

// Unwrap gives the error's kind, which sets the exit code.
func (e *answeredError) Unwrap() error { return e.err }

// resolveSnapshot asks for every page of a snapshot's resolution and adds
// them up.
func (a *app) resolveSnapshot(ctx context.Context, cmd *cobra.Command, c *client.Client, tenantName, id string, catalogOnly bool) (resolvedJSON, error) {
	doc := resolvedJSON{Tenant: tenantName, ID: id, Counts: map[string]int64{}, Changed: []resolvedRowsJSON{}}
	for _, s := range datasetStateOrder {
		doc.Counts[output.DatasetMemberState(s)] = 0
	}
	_, _, err := fetchPages(ctx, listFlags{all: true}, func(ctx context.Context, size int32, token string) ([]struct{}, string, error) {
		res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ResolveDatasetResponse, error) {
			return c.Datasets.ResolveDataset(ctx, &v1.ResolveDatasetRequest{Tenant: tenantName, Id: id, PageSize: size, PageToken: token, CatalogOnly: catalogOnly})
		})
		if err != nil {
			return nil, "", err
		}
		for _, n := range res.GetCounts() {
			doc.Counts[output.DatasetMemberState(n.GetState())] += n.GetMembers()
			doc.Members += n.GetMembers()
		}
		for _, m := range res.GetMembers() {
			if m.GetState() != v1.DatasetMemberState_DATASET_MEMBER_STATE_CURRENT {
				doc.Changed = append(doc.Changed, resolvedRowsJSON{SOPInstanceUID: m.GetMember().GetSopInstanceUid(), State: output.DatasetMemberState(m.GetState()),
					Revision: m.GetMember().GetRevision(), CurrentRevision: m.GetCurrentRevision(), Correction: m.GetCorrection(), Detail: m.GetDetail()})
			}
		}
		return nil, res.GetNextPageToken(), nil
	})
	return doc, err
}

// writeResolved writes a whole snapshot's resolution.
func (a *app) writeResolved(doc resolvedJSON) error {
	if a.opts.json {
		return a.write(func(w io.Writer) error { return output.JSONValue(w, doc) })
	}
	return a.write(func(w io.Writer) error {
		if len(doc.Changed) > 0 {
			rows := make([][]string, 0, len(doc.Changed))
			for _, r := range doc.Changed {
				why := output.Clean(r.Detail)
				if r.CurrentRevision > 0 {
					why = fmt.Sprintf("revision %d is served now", r.CurrentRevision)
				}
				rows = append(rows, []string{output.Clean(r.SOPInstanceUID), r.State, fmt.Sprint(r.Revision), output.Dash(why), output.Dash(output.Clean(r.Correction))})
			}
			if err := output.Table(w, a.style(), []string{"INSTANCE", "STATE", "REVISION", "DETAIL", "CORRECTION"}, rows); err != nil {
				return err
			}
		}
		var parts []string
		for _, s := range datasetStateOrder {
			word := output.DatasetMemberState(s)
			if n := doc.Counts[word]; n > 0 || s == v1.DatasetMemberState_DATASET_MEMBER_STATE_CURRENT {
				parts = append(parts, fmt.Sprintf("%d %s", n, word))
			}
		}
		_, err := fmt.Fprintf(w, "%s: %s\n", nounCount(doc.Members, "instance", "instances"), strings.Join(parts, ", "))
		return err
	})
}

// newSnapshotDelete builds "dataset snapshot delete".
func (a *app) newSnapshotDelete() *cobra.Command {
	var f confirmFlags
	cmd := &cobra.Command{
		Use:   "delete <tenant> <id> [--yes | --dry-run]",
		Short: "Delete a snapshot: the list, and no file",
		Long: `Delete a dataset snapshot: its list of instances, and no file of them. It cannot
be undone, and the same list cannot be made again once the catalog has changed:
keep "dataset snapshot members --lines" first if the list may be asked for.

A terminal asks you to type the snapshot's id again; --yes skips the question and
--dry-run says what would happen and sends nothing. Needs the operator role on
the tenant.`,
		Example: `  nopacs dataset snapshot delete lab1 4dyhzryw4guj37xyhthvtdavai
  nopacs dataset snapshot delete lab1 4dyhzryw4guj37xyhthvtdavai --yes`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if ok, err := a.gate(f, "the id", args[1], "deleted", "delete the dataset snapshot "+output.Clean(args[1])+" of "+output.Clean(args[0])+": its list, and no file"); err != nil || !ok {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.DeleteDatasetResponse, error) {
				return c.Datasets.DeleteDataset(ctx, &v1.DeleteDatasetRequest{Tenant: args[0], Id: args[1]})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "deleted dataset snapshot %s: its list is gone, and no file was touched\n", output.Clean(args[1]))
				return err
			})
		}),
	}
	f.add(cmd)
	return cmd
}
