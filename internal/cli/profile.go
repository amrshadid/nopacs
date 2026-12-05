// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/proto"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/fault"
)

// newProfile builds the profile noun.
func (a *app) newProfile() *cobra.Command {
	return group("profile", "Make, read, try, explain and compare a tenant's de-identification profiles",
		`A profile is a versioned document of de-identification rules: for every element
of a DICOM file, whether it is kept, removed, emptied, replaced or changed
before the file is archived. A document names its bases first (the profiles the
server ships, such as annex-e/basic:2026d, PS3.15 Annex E's Basic Profile) and
then its own rules. Its file form is the JSON of the API's ProfileDocument; a
misspelled field is an error. A version never changes: creating a profile
makes version 1, and each later document under the same name the next.

A profile acts nowhere until a receiver names one of its versions
(nopacs receiver update <tenant> <receiver> --profile NAME@VERSION). Before that,
try it on sample files (try), see why each element is treated as it is
(explain), and see what a new version changes (diff). Nothing a trial run does
is stored; its audit entry keeps the counts as evidence that it was tried.

To change a profile, edit opens its latest version in an editor and stores what
is saved as the next version once it is checked, compared and confirmed.

Every command but bases takes the tenant first. create and edit need the admin
role on the tenant; bases needs only a key the server knows; the others need the
operator role (a trial run answers the values of the files it is given, and can
read quarantined files). Every command takes --json.`,
		a.newProfileCreate(), a.newProfileEdit(), a.newProfileGet(), hiddenAs(a.newProfileGet(), "get"), a.newProfileList(), a.newProfileBases(), a.newProfileVersions(), a.newProfileExport(),
		a.newProfileValidate(), a.newProfileDescribe(), a.newProfileTry(), a.newProfileExplain(), a.newProfileDiff(), a.newProfileLookup())
}

// documentFlag is the flag that names a document: a file, or "-" for
// standard input.
const documentFlag = "document"

// readDocument reads a document in its file form from a file, or from
// standard input for "-", within the bound of a request.
func (a *app) readDocument(from string) (*v1.ProfileDocument, error) {
	var b []byte
	var err error
	if from == "-" {
		if a.env.Stdin == nil {
			return nil, fault.New(fault.Invalid, "--document - has no standard input to read")
		}
		b, err = io.ReadAll(io.LimitReader(a.env.Stdin, profile.MaxDocumentBytes+1))
	} else {
		var f *os.File
		f, err = os.Open(from) // #nosec G304 -- the person names the document to read.
		if err != nil {
			return nil, fault.Wrap(fault.Invalid, err, "cannot read --document "+from)
		}
		defer func() { _ = f.Close() }()
		b, err = io.ReadAll(io.LimitReader(f, profile.MaxDocumentBytes+1))
	}
	if err != nil {
		return nil, fault.Wrap(fault.Invalid, err, "cannot read --document "+from)
	}
	doc, err := parseDocument(b)
	if err != nil {
		return nil, fault.Wrap(fault.Invalid, err, documentProblem(b, err)+" (in --document "+from+")")
	}
	return doc, nil
}

// parseVersionArg reads "NAME" (the latest) or "NAME@VERSION".
func parseVersionArg(s string) (profile.Ref, error) {
	ref, err := profile.ParseRef(s)
	if err != nil {
		return ref, fault.New(fault.Invalid, fmt.Sprintf("%q is not NAME or NAME@VERSION, such as research or research@3", output.Clean(s)))
	}
	return ref, nil
}

// fullView is the view a --full flag asks for.
func fullView(full bool) v1.ProfileView {
	if full {
		return v1.ProfileView_PROFILE_VIEW_FULL
	}
	return v1.ProfileView_PROFILE_VIEW_DOCUMENT
}

// problemsTable writes a document's problems or warnings, one a line.
func problemsTable(w io.Writer, a *app, ps []*v1.ProfileProblem) error {
	rows := make([][]string, 0, len(ps))
	for _, p := range ps {
		where := "document"
		switch {
		case p.GetRule() > 0:
			where = "rule " + strconv.Itoa(int(p.GetRule()))
		case p.GetPixelRule() > 0:
			where = "pixel rule " + strconv.Itoa(int(p.GetPixelRule()))
		}
		if p.GetRuleName() != "" {
			where += " (" + p.GetRuleName() + ")"
		}
		rows = append(rows, []string{where, output.Dash(p.GetField()), p.GetCode(), nameTagsIn(output.Clean(p.GetMessage()))})
	}
	return output.Table(w, a.style(), []string{"WHERE", "FIELD", "CODE", "MESSAGE"}, rows)
}

// versionDetails writes a version as labeled lines.
func (a *app) versionDetails(w io.Writer, v *v1.ProfileVersion, extra ...output.Pair) error {
	pairs := []output.Pair{
		{Label: "Name", Value: v.GetName()},
		{Label: "Version", Value: strconv.Itoa(int(v.GetVersion()))},
		{Label: "Checksum", Value: v.GetChecksum()},
		{Label: "Created", Value: a.when(v.GetCreateTime())},
		{Label: "Created by key", Value: output.Maker(v.GetCreatedByKeyId())},
		{Label: "Note", Value: output.Dash(output.Clean(v.GetNote()))},
	}
	if v.GetTermsWithheld() {
		pairs = append(pairs, output.Pair{Label: "List terms", Value: "withheld from this key"})
	}
	if d := v.GetDocument(); d != nil {
		pairs = append(pairs,
			output.Pair{Label: "Bases", Value: output.Dash(strings.Join(d.GetBases(), ", "))},
			output.Pair{Label: "Own rules", Value: strconv.Itoa(len(d.GetRules()))},
			output.Pair{Label: "Pixel rules", Value: strconv.Itoa(len(d.GetPixelRules()))})
	}
	if e := v.GetExpanded(); e != nil {
		pairs = append(pairs, output.Pair{Label: "Rules expanded", Value: strconv.Itoa(len(e.GetRules()))})
	}
	return output.Details(w, a.style(), append(pairs, extra...))
}

// newProfileCreate builds "profile create".
func (a *app) newProfileCreate() *cobra.Command {
	var document, from, note string
	var bases []string
	var expect int
	var full, existsOk bool
	cmd := &cobra.Command{
		Use:   "create <tenant> <name> (--base BASE [--base BASE] | --document FILE|-) [--note TEXT] [--expect-latest N]",
		Short: "Store a document as the next version of a profile",
		Long: `Check a document, expand it (its bases copied in, every keyword resolved to its
tag, every default written out) and store it as the next version of the
profile named, version 1 for a new name. A document with a problem stores
nothing: each problem is listed with its rule, field and code, and the exit
code is 2. A document equal to the latest version stores nothing and answers
that version.

--expect-latest N stores the version only when the profile's latest is N (0
for a profile that does not exist yet), so two people who each read version 3
do not both store a version 4 unaware of each other (exit 5 otherwise). With
--exists-ok, a profile whose latest version holds this same document (the
same expanded form) answers that version and exits 0 even when it is past N,
so a script that stores version 1 runs again; another document is stored or
refused as it would be without the flag (exit 5 past N).

--from is the same as --document.

--base BASE starts a profile from a base the server ships (nopacs profile bases
lists them) with no file: it stores the document {"bases": [BASE], "rules": []},
a profile that applies the base alone. Repeat --base to apply several, in
order. Add rules of your own later with profile edit, which stores them as the
next version.`,
		Example: `  nopacs profile create lab1 research --base annex-e/basic:2026d
  nopacs profile create lab1 research --document research.json --note "basic profile, study id kept"
  nopacs profile create lab1 research --from research.json
  nopacs profile create lab1 research --document research-2.json --expect-latest 1`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if from != "" {
				document = from
			}
			var doc *v1.ProfileDocument
			if len(bases) > 0 {
				doc = &v1.ProfileDocument{Bases: bases}
			} else {
				var err error
				if doc, err = a.readDocument(document); err != nil {
					return err
				}
			}
			req := &v1.CreateProfileVersionRequest{Tenant: args[0], Name: args[1], Document: doc, Note: note, View: fullView(full)}
			if cmd.Flags().Changed("expect-latest") {
				e := int32(expect) // #nosec G115 -- the server refuses one out of range.
				req.ExpectedLatestVersion = &e
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			var res *v1.CreateProfileVersionResponse
			found := false
			if existsOk && req.ExpectedLatestVersion != nil {
				res, found = profileExistsOK(ctx, c, cmd, req)
			}
			if !found {
				res, err = call(ctx, c, cmd, func(ctx context.Context) (*v1.CreateProfileVersionResponse, error) {
					return c.Profiles.CreateProfileVersion(ctx, req)
				})
			}
			if err != nil {
				return a.withProblems(err)
			}
			if err := messageOut(a, res, func(w io.Writer) error {
				if !res.GetCreated() {
					_, _ = fmt.Fprintf(a.env.Stderr, "nopacs: the document equals version %d; no version was made\n", res.GetVersion().GetVersion())
				}
				if err := a.versionDetails(w, res.GetVersion()); err != nil {
					return err
				}
				if len(res.GetWarnings()) > 0 {
					_, _ = fmt.Fprintln(w, "\nWarnings:")
					return problemsTable(w, a, res.GetWarnings())
				}
				return nil
			}); err != nil {
				return err
			}
			if res.GetCreated() {
				a.next(nextAfterProfile(args[0], res.GetVersion()))
			}
			return nil
		}),
	}
	cmd.Flags().StringVar(&document, documentFlag, "", "the document's file, or - to read it from standard input")
	cmd.Flags().StringVar(&from, "from", "", "the same as --document")
	cmd.Flags().StringArrayVar(&bases, "base", nil, "start from this base the server ships, such as annex-e/basic:2026d (nopacs profile bases lists them); repeat for more; no file needed")
	cmd.MarkFlagsMutuallyExclusive(documentFlag, "from", "base")
	cmd.MarkFlagsOneRequired(documentFlag, "from", "base")
	cmd.Flags().StringVar(&note, "note", "", "why this version is made, at most 1024 bytes")
	cmd.Flags().IntVar(&expect, "expect-latest", 0, "store only when the profile's latest version is this one (0: the profile does not exist yet)")
	cmd.Flags().BoolVar(&full, "full", false, "answer the expanded form too (with --json)")
	addExistsOK(cmd, &existsOk, "")
	return cmd
}

// profileExistsOK answers, for --exists-ok, the profile's latest version
// when it holds the same document as req: the same expanded form, by the
// checksum the server gives both. It asks before the store, so the store's
// own refusals (the latest past --expect-latest, a setting, a tenant moved
// away) are never read as "it exists": a document that differs goes on to
// the store, which answers it as it would without the flag. found is false
// when the latest cannot be read or holds another document.
func profileExistsOK(ctx context.Context, c *client.Client, cmd *cobra.Command, req *v1.CreateProfileVersionRequest) (res *v1.CreateProfileVersionResponse, found bool) {
	checked, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ValidateProfileResponse, error) {
		return c.Profiles.ValidateProfile(ctx, &v1.ValidateProfileRequest{Tenant: req.GetTenant(), Document: req.GetDocument()})
	})
	if err != nil || checked.GetChecksum() == "" {
		return nil, false
	}
	latest, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetProfileVersionResponse, error) {
		return c.Profiles.GetProfileVersion(ctx, &v1.GetProfileVersionRequest{Tenant: req.GetTenant(), Name: req.GetName(), View: req.GetView()})
	})
	if err != nil || latest.GetVersion().GetChecksum() != checked.GetChecksum() {
		return nil, false
	}
	return &v1.CreateProfileVersionResponse{Version: latest.GetVersion()}, true
}

// withProblems writes the problems a refused document's error carries, as
// a table, before the error itself is reported; the exit code stays the
// error's (2 for a document with problems).
func (a *app) withProblems(err error) error {
	ps := problemsOfError(err)
	if len(ps) == 0 || a.opts.json {
		return err
	}
	_ = a.write(func(w io.Writer) error { return problemsTable(w, a, ps) })
	return err
}

// newProfileGet builds "profile show"; hiddenAs makes its earlier name, get.
func (a *app) newProfileGet() *cobra.Command {
	var full bool
	cmd := &cobra.Command{
		Use:   "show <tenant> <name>[@<version>] [--full]",
		Short: "Show one version of a profile",
		Long: `Show one version of a profile: its checksum, when and by which key it was made,
its note, its bases and how many rules it has. Without @VERSION, the latest.
With --json the document is in the answer, and with --full the expanded form
too.`,
		Example: `  nopacs profile show lab1 research
  nopacs profile show lab1 research@2 --json --full`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			ref, err := parseVersionArg(args[1])
			if err != nil {
				return err
			}
			res, err := a.getVersion(ctx, cmd, args[0], ref, full)
			if err != nil {
				return err
			}
			var used []output.Pair
			if !a.opts.json {
				if c, closeClient, err := a.open(cmd); err == nil {
					used = profileUsedBy(ctx, c, cmd, args[0], ref.Name)
					closeClient()
				}
			}
			return messageOut(a, res, func(w io.Writer) error { return a.versionDetails(w, res.GetVersion(), used...) })
		}),
	}
	cmd.Flags().BoolVar(&full, "full", false, "answer the expanded form too")
	return cmd
}

// getVersion reads one version.
func (a *app) getVersion(ctx context.Context, cmd *cobra.Command, tenantName string, ref profile.Ref, full bool) (*v1.GetProfileVersionResponse, error) {
	c, closeClient, err := a.open(cmd)
	if err != nil {
		return nil, err
	}
	defer closeClient()
	return call(ctx, c, cmd, func(ctx context.Context) (*v1.GetProfileVersionResponse, error) {
		return c.Profiles.GetProfileVersion(ctx, &v1.GetProfileVersionRequest{Tenant: tenantName, Name: ref.Name, Version: ref.Version, View: fullView(full)})
	})
}

// newProfileList builds "profile list".
func (a *app) newProfileList() *cobra.Command {
	var l listFlags
	cmd := &cobra.Command{
		Use:     "list <tenant>",
		Short:   "List a tenant's profiles with their latest versions",
		Long:    `List a tenant's profiles by name, each with its latest version and when it was made.`,
		Example: `  nopacs profile list lab1`,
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
			items, more, err := fetchPages(ctx, l, func(ctx context.Context, size int32, token string) ([]*v1.ProfileSummary, string, error) {
				res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListProfilesResponse, error) {
					return c.Profiles.ListProfiles(ctx, &v1.ListProfilesRequest{Tenant: args[0], PageSize: size, PageToken: token})
				})
				if err != nil {
					return nil, "", err
				}
				return res.GetProfiles(), res.GetNextPageToken(), nil
			})
			if err != nil {
				return err
			}
			return listOut(a, "profiles", items, more, func() error {
				rows := make([][]string, 0, len(items))
				for _, p := range items {
					rows = append(rows, []string{p.GetName(), strconv.Itoa(int(p.GetLatestVersion())), a.when(p.GetLatestCreateTime())})
				}
				return a.write(func(w io.Writer) error {
					return output.Table(w, a.style(), []string{"NAME", "LATEST", "CREATED"}, rows)
				})
			})
		}),
	}
	l.add(cmd)
	return cmd
}

// newProfileVersions builds "profile versions".
func (a *app) newProfileVersions() *cobra.Command {
	var l listFlags
	cmd := &cobra.Command{
		Use:     "versions <tenant> <name>",
		Short:   "List the versions of a profile, newest first",
		Long:    `List the versions of one profile, newest first, each with when and by which key it was made, its note and the start of its checksum.`,
		Example: `  nopacs profile versions lab1 research`,
		Args:    exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if err := l.check(); err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			items, more, err := fetchPages(ctx, l, func(ctx context.Context, size int32, token string) ([]*v1.ProfileVersion, string, error) {
				res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListProfileVersionsResponse, error) {
					return c.Profiles.ListProfileVersions(ctx, &v1.ListProfileVersionsRequest{Tenant: args[0], Name: args[1], PageSize: size, PageToken: token})
				})
				if err != nil {
					return nil, "", err
				}
				return res.GetVersions(), res.GetNextPageToken(), nil
			})
			if err != nil {
				return err
			}
			return listOut(a, "versions", items, more, func() error {
				rows := make([][]string, 0, len(items))
				for _, v := range items {
					sum := v.GetChecksum()
					if len(sum) > 12 {
						sum = sum[:12]
					}
					rows = append(rows, []string{strconv.Itoa(int(v.GetVersion())), a.when(v.GetCreateTime()), output.Maker(v.GetCreatedByKeyId()), sum, output.Dash(output.Clean(v.GetNote()))})
				}
				return a.write(func(w io.Writer) error {
					return output.Table(w, a.style(), []string{"VERSION", "CREATED", "KEY", "CHECKSUM", "NOTE"}, rows)
				})
			})
		}),
	}
	l.add(cmd)
	return cmd
}

// newProfileExport builds "profile export".
func (a *app) newProfileExport() *cobra.Command {
	var to string
	var example bool
	cmd := &cobra.Command{
		Use:   "export (<tenant> <name>[@<version>] | --example) [--out FILE]",
		Short: "Write a version's document in its file form, or a template to start one from",
		Long: `Write the document of a version as it was given, in its file form (indented
JSON), to standard output or to --out. Given back to "profile create" under any
name, on a server of the same language edition, it expands to the same
checksum. With --json the answer is the version, document included.

--example writes a template to start a document from, with no tenant or name:
the basic profile as its base, no rules, and comments (a line from // to its end;
the command line reads documents with comments, and the server never sees
them) that say what a rule holds and show one. The fields of a rule are in
docs/use/profiles.md.`,
		Example: `  nopacs profile export lab1 research --out research.json
  nopacs profile export lab1 research@2
  nopacs profile export --example --out research.json`,
		Args: rangeArgs(0, 2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if example {
				if len(args) > 0 || a.opts.json {
					return fault.New(fault.Invalid, "--example takes no tenant or name and writes the template as text, not --json")
				}
				return a.writeDocumentText(to, profileExample(nil))
			}
			if len(args) != 2 {
				return fault.New(fault.Invalid, fmt.Sprintf("wrong number of arguments (want 2, got %d); usage: %s", len(args), cmd.UseLine()))
			}
			ref, err := parseVersionArg(args[1])
			if err != nil {
				return err
			}
			res, err := a.getVersion(ctx, cmd, args[0], ref, false)
			if err != nil {
				return err
			}
			if a.opts.json {
				return a.write(func(w io.Writer) error { return output.JSONMessage(w, res) })
			}
			if res.GetVersion().GetTermsWithheld() {
				// A document without its lists' terms would expand to
				// another version; the key may not read them.
				return fault.New(fault.Denied, "the version's text lists' terms were withheld from this key, so its document cannot be exported; export it with a key that is not masked")
			}
			text, err := profile.FormatDocument(res.GetVersion().GetDocument())
			if err != nil {
				return fault.Wrap(fault.Internal, err, "writing the document: "+err.Error())
			}
			return a.writeDocumentText(to, text)
		}),
	}
	cmd.Flags().StringVar(&to, "out", "", "the file to write; standard output when not given")
	cmd.Flags().BoolVar(&example, "example", false, "write a commented template to start a document from, instead of a version's document")
	a.renameFlags(cmd, "to", "out")
	return cmd
}

// writeDocumentText writes a document's text to a file, or to standard output
// when no file is named.
func (a *app) writeDocumentText(to string, text []byte) error {
	if to == "" {
		return a.write(func(w io.Writer) error { _, err := w.Write(text); return err })
	}
	if err := os.WriteFile(to, text, 0o600); err != nil {
		return fault.Wrap(fault.Invalid, err, "cannot write --out "+to)
	}
	return nil
}

// newProfileValidate builds "profile validate".
func (a *app) newProfileValidate() *cobra.Command {
	var document string
	cmd := &cobra.Command{
		Use:   "validate <tenant> --document FILE|-",
		Short: "Check a document without storing it",
		Long: `Check a document as "profile create" would, and store nothing. A valid document
is answered with the checksum it would have and its warnings (a rule of its own
that a base's more specific rule overrides, a rule that keeps what a base
changes); one with problems lists each with its rule, field and code, and the
exit code is 2.`,
		Example: `  nopacs profile validate lab1 --document research.json
  nopacs profile validate lab1 --document - --json`,
		Args: exactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			doc, err := a.readDocument(document)
			if err != nil {
				return err
			}
			res, err := a.validate(ctx, cmd, args[0], doc, false)
			if err != nil {
				return err
			}
			if err := messageOut(a, res, func(w io.Writer) error {
				if len(res.GetProblems()) > 0 {
					return problemsTable(w, a, res.GetProblems())
				}
				if err := output.Details(w, a.style(), []output.Pair{{Label: "Valid", Value: "yes"}, {Label: "Checksum", Value: res.GetChecksum()}}); err != nil {
					return err
				}
				if len(res.GetWarnings()) > 0 {
					_, _ = fmt.Fprintln(w, "\nWarnings:")
					return problemsTable(w, a, res.GetWarnings())
				}
				return nil
			}); err != nil {
				return err
			}
			if n := len(res.GetProblems()); n > 0 {
				return fault.New(fault.Invalid, fmt.Sprintf("the document has %d problem(s)", n))
			}
			return nil
		}),
	}
	cmd.Flags().StringVar(&document, documentFlag, "", "the document's file, or - to read it from standard input")
	_ = cmd.MarkFlagRequired(documentFlag)
	return cmd
}

// validate checks a document on the server.
func (a *app) validate(ctx context.Context, cmd *cobra.Command, tenantName string, doc *v1.ProfileDocument, full bool) (*v1.ValidateProfileResponse, error) {
	c, closeClient, err := a.open(cmd)
	if err != nil {
		return nil, err
	}
	defer closeClient()
	return call(ctx, c, cmd, func(ctx context.Context) (*v1.ValidateProfileResponse, error) {
		return c.Profiles.ValidateProfile(ctx, &v1.ValidateProfileRequest{Tenant: tenantName, Document: doc, View: fullView(full)})
	})
}

// oneofText writes a selector or an action in one short line: its kind,
// and its arguments as compact JSON when it has any, such as "keyword
// PatientName" or "replace {"constant":"ANON"}".
func oneofText(m proto.Message) string { return output.ProfileOneof(m) }
