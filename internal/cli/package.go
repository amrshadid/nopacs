// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// newPackage builds "dataset package".
func (a *app) newPackage() *cobra.Command {
	return group("package", "Freeze a set as one archive behind one link, for a platform's users",
		`A download package is a set of instances (a patient, a study, a series, the
result of a search), frozen when the package is made, that one link serves as
one archive: a tar, or a ZIP of stored files. The link needs no key, so a
platform built on nopacs makes the package with its own key, after checking its
own permissions, and hands the link to its user's browser or tool, which then
fetches the archive straight from nopacs.

How it differs from the two other ways out. "dataset download" is a client of
this command line: it fetches file by file with its own key into a directory. A
download link ("series link") is one instance for a few minutes. A package is
many files behind one link for hours or days, and every byte of its archive is
fixed when it is made, so an interrupted fetch resumes by range (curl -C -) and
the archive's length is known before the first byte.

"create" shows what the package would hold before it makes it and asks you to
type the tenant's name again (--yes skips the question, --dry-run only shows
the plan). The link is printed once, when the package is made: only its
SHA-256 is kept, so a lost link cannot be shown again. "show" and "list" say
what a package is and where it stands; "revoke" ends its link now. Each needs
the reader role on the tenant: a key sees the packages it made, an admin all.`,
		a.newPackageCreate(), a.newPackageShow(), a.newPackageList(), a.newPackageRevoke())
}

// packageFlags are the flags that say what a package is: they are the fields
// of the request that makes it and of the request that plans it.
type packageFlags struct {
	exclude                                         []string
	search, format, layout, template, description   string
	snapshot                                        string
	partBytes, lifetime, syntax, linkFile, metadata string
	confirmFlags
}

// add declares the flags on a command.
func (f *packageFlags) add(cmd *cobra.Command) {
	fl := cmd.Flags()
	fl.StringArrayVar(&f.exclude, "exclude", nil, "take a patient, study, series or instance out of the set (repeatable)")
	fl.StringVar(&f.search, "search", "", "add the series a search finds, in the language of the search command, read at the series level")
	fl.StringVar(&f.snapshot, "snapshot", "", "export this dataset snapshot (its id, see \"dataset snapshot\"): its members' own bytes and its list, dataset-members.txt; a member replaced or deleted since is left out and named. Takes no reference, --exclude or --search")
	fl.StringVar(&f.format, "format", "tar", "the archive: tar, or zip of stored (uncompressed) files, which needs every member's CRC-32")
	fl.StringVar(&f.layout, "layout", "plain", "plain: the files and a manifest-sha256.txt that sha256sum -c reads; bagit: a BagIt bag (RFC 8493), the files under data/; media: a DICOM file-set with a DICOMDIR (PS3.10), which takes no --path-template")
	fl.StringVar(&f.metadata, "metadata", "none", "a table of the files beside them, the rows of an export: none, csv (metadata.csv) or jsonl (metadata.jsonl); never an identifying attribute")
	fl.StringVar(&f.template, "path-template", "", "where each file sits, from {patient} {study} {series} {modality} {series_number} {series_description} {instance_number} {instance} (default {patient}/{study}/{series}/{instance}.dcm)")
	fl.StringVar(&f.partBytes, "part-bytes", "", "cut the set at file boundaries into archives of at most this size, each with its own link, such as 4GiB (at least 64MiB; default one archive)")
	fl.StringVar(&f.lifetime, "lifetime", "", "how long the package lives, such as 12h or 7d (at most the tenant's download.package-lifetime; default that setting)")
	fl.StringVar(&f.description, "description", "", "what the package is for, in words that hold no patient's name (at most 256 bytes)")
	fl.StringVar(&f.syntax, "transfer-syntax", "", "the transfer syntax UID the files are served in (not served yet: leave empty for the files as archived)")
	_ = cmd.RegisterFlagCompletionFunc("format", cobra.FixedCompletions([]string{"tar", "zip"}, cobra.ShellCompDirectiveNoFileComp))
	_ = cmd.RegisterFlagCompletionFunc("metadata", cobra.FixedCompletions([]string{"none", "csv", "jsonl"}, cobra.ShellCompDirectiveNoFileComp))
	_ = cmd.RegisterFlagCompletionFunc("layout", cobra.FixedCompletions([]string{"plain", "bagit", "media"}, cobra.ShellCompDirectiveNoFileComp))
}

// request reads the flags and references into the plan request, which the
// create request copies field for field.
func (f *packageFlags) request(tenant string, refs []string) (*v1.PlanPackageRequest, error) {
	req := &v1.PlanPackageRequest{Tenant: tenant, References: refs, Exclude: f.exclude, Search: f.search, Dataset: f.snapshot, PathTemplate: f.template, Description: f.description, TransferSyntax: f.syntax}
	switch f.format {
	case "tar":
		req.Format = v1.PackageFormat_PACKAGE_FORMAT_TAR
	case "zip":
		req.Format = v1.PackageFormat_PACKAGE_FORMAT_ZIP
	default:
		return nil, fault.New(fault.Invalid, fmt.Sprintf("--format %q is not one of: tar, zip", output.Clean(f.format)))
	}
	switch f.layout {
	case "plain":
		req.Layout = v1.PackageLayout_PACKAGE_LAYOUT_PLAIN
	case "bagit":
		req.Layout = v1.PackageLayout_PACKAGE_LAYOUT_BAGIT
	case "media":
		req.Layout = v1.PackageLayout_PACKAGE_LAYOUT_MEDIA
	default:
		return nil, fault.New(fault.Invalid, fmt.Sprintf("--layout %q is not one of: plain, bagit, media", output.Clean(f.layout)))
	}
	switch f.metadata {
	case "", "none":
	case "csv":
		req.Metadata = v1.PackageMetadata_PACKAGE_METADATA_CSV
	case "jsonl":
		req.Metadata = v1.PackageMetadata_PACKAGE_METADATA_JSONL
	default:
		return nil, fault.New(fault.Invalid, fmt.Sprintf("--metadata %q is not one of: none, csv, jsonl", output.Clean(f.metadata)))
	}
	var err error
	if f.partBytes != "" {
		if req.PartBytes, err = parseSize("part-bytes", f.partBytes); err != nil {
			return nil, err
		}
	}
	if f.lifetime != "" {
		if req.Lifetime, err = parseDuration("lifetime", f.lifetime); err != nil {
			return nil, err
		}
	}
	if f.snapshot != "" && len(refs)+len(f.exclude)+len(f.search) > 0 {
		return nil, fault.New(fault.Invalid, "--snapshot is given alone, with no reference, --exclude or --search: the package is the snapshot's set")
	}
	if len(refs) == 0 && f.search == "" && f.snapshot == "" {
		return nil, fault.New(fault.Invalid, "name what the package holds: references after the tenant, --search or --snapshot")
	}
	return req, nil
}

// createRequest is the request that makes what a plan request plans.
func createRequest(p *v1.PlanPackageRequest) *v1.CreatePackageRequest {
	return &v1.CreatePackageRequest{Tenant: p.GetTenant(), References: p.GetReferences(), Exclude: p.GetExclude(), Search: p.GetSearch(), Dataset: p.GetDataset(),
		Format: p.GetFormat(), Layout: p.GetLayout(), PathTemplate: p.GetPathTemplate(), PartBytes: p.GetPartBytes(), Lifetime: p.GetLifetime(),
		Description: p.GetDescription(), TransferSyntax: p.GetTransferSyntax(), Metadata: p.GetMetadata()}
}

// planSentence is what a plan holds, in one line: the files and bytes, the
// archive's parts, and what is left out.
func planSentence(p *v1.DownloadPackage, parts []*v1.PackagePart) string {
	var archive int64
	for _, part := range parts {
		archive += part.GetArchiveBytes()
	}
	s := fmt.Sprintf("%s (%s) in %s, %s archive of %s, %s layout", nounCount(p.GetFiles(), "file", "files"), output.Human(p.GetBytes()),
		nounCount(int64(len(parts)), "part", "parts"), output.PackageFormat(p.GetFormat()), output.Human(archive), output.PackageLayout(p.GetLayout()))
	if n := len(p.GetLeftOut()); n > 0 && strings.HasPrefix(p.GetLeftOut()[0].GetReference(), "dataset ") {
		// A row for each reason, not for each instance.
		s += "; not the whole snapshot"
	} else if n > 0 && p.GetLeftOut()[n-1].GetReference() == "" {
		// The last row counts those the answer does not name.
		s += fmt.Sprintf("; more than %d references are left out", n-1)
	} else if n > 0 {
		s += fmt.Sprintf("; %s left out", nounCount(int64(n), "reference is", "references are"))
	}
	return s
}

// leftOutRows lists what a package leaves out, as table rows.
func leftOutRows(p *v1.DownloadPackage) [][]string {
	rows := make([][]string, 0, len(p.GetLeftOut()))
	for _, l := range p.GetLeftOut() {
		rows = append(rows, []string{output.Clean(l.GetReference()), output.Clean(l.GetReason())})
	}
	return rows
}

// writeLeftOut writes the table of what a package leaves out, if anything.
func (a *app) writeLeftOut(w io.Writer, p *v1.DownloadPackage) error {
	if len(p.GetLeftOut()) == 0 {
		return nil
	}
	if _, err := fmt.Fprintln(w, "\nLeft out:"); err != nil {
		return err
	}
	return output.Table(w, a.style(), []string{"REFERENCE", "WHY"}, leftOutRows(p))
}

// newPackageCreate builds "dataset package create".
func (a *app) newPackageCreate() *cobra.Command {
	var f packageFlags
	cmd := &cobra.Command{
		Use:   "create <tenant> [<patient>[/<study>[/<series>[/<instance>]]]...] [--exclude REF]... [--search COND | --snapshot ID] [--format tar|zip] [--layout plain|bagit] [--path-template T] [--part-bytes SIZE] [--lifetime 7d] [--description TEXT] [--yes | --dry-run]",
		Short: "Freeze a set as one archive and print the link that serves it, once",
		Long: `Make a download package: the set the references, the exclusions and the search
name is resolved now to the instances the tenant holds, each kept with its
SHA-256 and size as archived, so the package always holds the same files. One
link then serves the whole set as a tar (the default) or a ZIP, with no key and
with ranges, so a client resumes a cut transfer (curl -C -).

The set is any mix of references after the tenant (a patient, one study of it,
one series, one instance by its id) and --search (the series a search finds, as
in the search command), less the --exclude references. A reference that names
nothing the tenant holds is refused. A masked key makes a package of the
instances archived de-identified only; one archived as received is left out
and named.

Before anything is made the command asks the server what the package would be
(files, bytes, the exact length of each archive, what is left out) and shows
it. A terminal then asks you to type the tenant's name again; --yes skips the
question, and --dry-run shows the plan and makes nothing.

The link is printed once, whole, when the package is made: the archive keeps
only its SHA-256 and cannot show it again, so make another package if it is
lost. Whoever holds the link fetches the archive until the package ends (
--lifetime, at most the tenant's download.package-lifetime) or is revoked
("dataset package revoke"), so hand it only to whom the fetch is meant for. The
local socket's caller holds no key to revoke, so this command needs --server
and a key. Needs the reader role on the tenant.

--snapshot exports a dataset snapshot: the package holds the bytes the snapshot
names and no other, and its list of members, whose SHA-256 is the snapshot's
digest. Read what is left out: a member that was replaced or deleted since is
not in the package, and nothing is put in its place.

--layout bagit makes a BagIt bag (RFC 8493): bagit.txt, bag-info.txt, both
manifests and the files under data/. --part-bytes cuts a large set at file
boundaries into archives of at most that size, each with its own link.
--path-template names only archive values, never an original identifier: a
template naming anything else is refused. A package whose bytes are still being
written is "preparing" and its link answers 503 until it is ready.`,
		Example: `  nopacs dataset package create lab1 pat-3f9a/stu-81c2 --lifetime 2d --description "for the viewer"
  nopacs dataset package create lab1 --search 'Modality == "MR"' --exclude pat-3f9a --layout bagit --yes
  nopacs dataset package create lab1 --snapshot 4dyhzryw4guj37xyhthvtdavai --layout bagit --yes
  nopacs dataset package create lab1 pat-3f9a --format zip --part-bytes 4GiB --dry-run
  curl -fSL -C - -o part-1.tar "$LINK"      # the printed link, resumable
  tar -xf part-1.tar && cd <package id> && sha256sum -c manifest-sha256.txt`,
		Args: rangeArgs(1, 100000),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			req, err := f.request(args[0], args[1:])
			if err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			plan, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.PlanPackageResponse, error) {
				return c.Downloads.PlanPackage(ctx, req)
			})
			if err != nil {
				return err
			}
			sentence := planSentence(plan.GetPackage(), plan.GetParts())
			if f.dryRun {
				return a.writePackagePlan(plan, sentence)
			}
			if !f.yes && a.env.Stderr != nil {
				_, _ = fmt.Fprintf(a.env.Stderr, "plan: %s\n", sentence)
				for _, l := range plan.GetPackage().GetLeftOut() {
					_, _ = fmt.Fprintf(a.env.Stderr, "left out: %s: %s\n", output.Clean(l.GetReference()), output.Clean(l.GetReason()))
				}
			}
			if _, err := a.gate(f.confirmFlags, "the name of tenant", args[0], "made", "make a download package of "+sentence); err != nil {
				return err
			}
			// The file is made before the package, so a path that cannot be
			// written is found while nothing exists that a link could be
			// lost from.
			var lf *os.File
			if f.linkFile != "" {
				if lf, err = newPrivateFile(f.linkFile); err != nil {
					return err
				}
			}
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.CreatePackageResponse, error) {
				return c.Downloads.CreatePackage(ctx, createRequest(req))
			})
			if err != nil {
				if lf != nil {
					_ = lf.Close()
					_ = os.Remove(f.linkFile)
				}
				return err
			}
			return a.writeCreated(c.Base(), args[0], f.linkFile, lf, res)
		}),
	}
	f.add(cmd)
	cmd.Flags().StringVar(&f.linkFile, "link-file", "", "write each part's link to this new file (private to you, never overwritten) and print only where it is, so a link need not pass through a terminal log or an assistant's conversation")
	f.confirmFlags.add(cmd)
	return cmd
}

// writePackagePlan writes what --dry-run answers: the plan, as the server
// computed it, and that nothing was made.
func (a *app) writePackagePlan(plan *v1.PlanPackageResponse, sentence string) error {
	if a.opts.json {
		return a.write(func(w io.Writer) error { return output.JSONMessage(w, plan) })
	}
	return a.write(func(w io.Writer) error {
		rows := make([][]string, 0, len(plan.GetParts()))
		for _, p := range plan.GetParts() {
			rows = append(rows, []string{fmt.Sprint(p.GetNumber()), fmt.Sprint(p.GetFiles()), output.Human(p.GetArchiveBytes())})
		}
		if err := output.Table(w, a.style(), []string{"PART", "FILES", "ARCHIVE"}, rows); err != nil {
			return err
		}
		if err := a.writeLeftOut(w, plan.GetPackage()); err != nil {
			return err
		}
		_, err := fmt.Fprintf(w, "dry run: this would make a download package of %s; nothing was made\n", sentence)
		return err
	})
}

// createdPart is one part of "create --json".
type createdPart struct {
	Number       int32  `json:"number"`
	URL          string `json:"url"`
	Files        int64  `json:"files"`
	ArchiveBytes int64  `json:"archiveBytes"`
}

// createdJSON is the document of "create --json": the package's summary and
// each part's whole link, shown this once.
type createdJSON struct {
	Tenant     string        `json:"tenant"`
	ID         string        `json:"id"`
	State      string        `json:"state"`
	Format     string        `json:"format"`
	Layout     string        `json:"layout"`
	Metadata   string        `json:"metadata"`
	LinkFile   string        `json:"linkFile,omitempty"`
	Files      int64         `json:"files"`
	Bytes      int64         `json:"bytes"`
	ExpireTime string        `json:"expireTime"`
	Parts      []createdPart `json:"parts"`
	LeftOut    []leftOutJSON `json:"leftOut"`
}

// leftOutJSON is one left-out reference of a document.
type leftOutJSON struct {
	Reference string `json:"reference"`
	Reason    string `json:"reason"`
}

// writeCreated writes the package made, with each part's whole link: the one
// time they are shown.
func (a *app) writeCreated(base, tenant, linkFile string, lf *os.File, res *v1.CreatePackageResponse) error {
	p := res.GetPackage()
	doc := createdJSON{Tenant: tenant, ID: p.GetId(), State: output.PackageState(p.GetState()), Format: output.PackageFormat(p.GetFormat()), Layout: output.PackageLayout(p.GetLayout()),
		Metadata: output.PackageMetadata(p.GetMetadata()), Files: p.GetFiles(), Bytes: p.GetBytes(), ExpireTime: a.when(p.GetExpireTime()), Parts: []createdPart{}, LeftOut: []leftOutJSON{}}
	var links strings.Builder
	for _, part := range res.GetParts() {
		url := base + part.GetUrl()
		fmt.Fprintf(&links, "part %d %s\n", part.GetNumber(), url)
		if linkFile != "" {
			url = ""
		}
		doc.Parts = append(doc.Parts, createdPart{Number: part.GetNumber(), URL: url, Files: part.GetFiles(), ArchiveBytes: part.GetArchiveBytes()})
	}
	if lf != nil {
		_, err := io.WriteString(lf, links.String())
		if cerr := lf.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return fault.Wrap(fault.Internal, err, "the package "+output.Clean(doc.ID)+" is made, but its link could not be written to "+output.Clean(linkFile)+": "+err.Error())
		}
		doc.LinkFile = linkFile
	}
	for _, l := range p.GetLeftOut() {
		doc.LeftOut = append(doc.LeftOut, leftOutJSON{Reference: l.GetReference(), Reason: l.GetReason()})
	}
	if a.opts.json {
		return a.write(func(w io.Writer) error { return output.JSONValue(w, doc) })
	}
	return a.write(func(w io.Writer) error {
		if _, err := fmt.Fprintf(w, "made package %s: %s (%s), %s, ends %s; it is %s\n", output.Clean(doc.ID), nounCount(doc.Files, "file", "files"), output.Human(doc.Bytes),
			nounCount(int64(len(doc.Parts)), "part", "parts"), doc.ExpireTime, output.PackageState(p.GetState())); err != nil {
			return err
		}
		if note := output.PackageStateNote(p.GetState()); note != "" && p.GetState() != v1.PackageState_PACKAGE_STATE_READY {
			if _, err := fmt.Fprintf(w, "%s\n", note); err != nil {
				return err
			}
		}
		rows := make([][]string, 0, len(doc.Parts))
		for _, part := range doc.Parts {
			where := part.URL
			if doc.LinkFile != "" {
				where = "in " + output.Clean(doc.LinkFile)
			}
			rows = append(rows, []string{fmt.Sprint(part.Number), fmt.Sprint(part.Files), output.Human(part.ArchiveBytes), where})
		}
		if err := output.Table(w, a.style(), []string{"PART", "FILES", "ARCHIVE", "LINK"}, rows); err != nil {
			return err
		}
		if err := a.writeLeftOut(w, p); err != nil {
			return err
		}
		_, err := io.WriteString(w, "The link is shown only now: the archive keeps its SHA-256, not the link. Whoever holds it fetches the archive without a key until it ends or is revoked: hand it only to whom the fetch is meant for.\n")
		return err
	})
}

// packageDetails lists one package as labeled values.
func (a *app) packageDetails(p *v1.DownloadPackage) []output.Pair {
	status := output.PackageStatus(p, a.env.Now())
	if note := output.PackageStateNote(p.GetState()); note != "" && status == output.PackageState(p.GetState()) {
		status += ": " + note
	}
	layout := output.PackageLayout(p.GetLayout()) + " layout"
	if p.GetMetadata() != v1.PackageMetadata_PACKAGE_METADATA_UNSPECIFIED && p.GetMetadata() != v1.PackageMetadata_PACKAGE_METADATA_NONE {
		layout += ", " + output.PackageMetadata(p.GetMetadata()) + " metadata table"
	}
	pairs := []output.Pair{
		{Label: "ID", Value: output.Clean(p.GetId())},
		{Label: "Status", Value: status},
		{Label: "Archive", Value: output.PackageFormat(p.GetFormat()) + ", " + layout},
		{Label: "Files", Value: fmt.Sprintf("%d (%s)", p.GetFiles(), output.Human(p.GetBytes()))},
		{Label: "Parts", Value: fmt.Sprint(p.GetParts())},
		{Label: "Path template", Value: output.Clean(p.GetPathTemplate())},
		{Label: "Made", Value: a.when(p.GetCreateTime())},
		{Label: "Ends", Value: a.when(p.GetExpireTime())},
		{Label: "Made by", Value: output.Maker(output.Clean(p.GetKeyId()))},
		{Label: "Description", Value: output.Dash(output.Clean(p.GetDescription()))},
	}
	if p.GetPartBytes() > 0 {
		pairs = append(pairs, output.Pair{Label: "Part size", Value: "at most " + output.Human(p.GetPartBytes())})
	}
	if p.GetMasked() {
		pairs = append(pairs, output.Pair{Label: "Masked", Value: "made by a masked key: only instances archived de-identified"})
	}
	if p.GetRevokeTime() != nil {
		pairs = append(pairs, output.Pair{Label: "Revoked", Value: a.when(p.GetRevokeTime())})
	}
	if p.GetGoneReason() != "" {
		pairs = append(pairs, output.Pair{Label: "Gone because", Value: output.Clean(p.GetGoneReason())})
	}
	return pairs
}

// newPrivateFile makes a file that does not exist yet, readable by its owner
// alone: a link is a secret, and a file that was there before may be another
// person's or a link to somewhere else.
func newPrivateFile(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) // #nosec G304 -- the person names the file on their own computer
	if err != nil {
		return nil, fault.Wrap(fault.Invalid, err, "cannot make --link-file "+output.Clean(path)+": "+err.Error()+" (it must not exist yet)")
	}
	return f, nil
}
