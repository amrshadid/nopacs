// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	connect "connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connectproto"
	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/cli/pixeltemplate"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/trial"
)

// The bounds of the files a trial run sends, the server's (profile.proto,
// TryProfile): checked here first, so a person hears which file is too
// large before anything is sent.
const (
	maxTrialFiles     = 32
	maxTrialFileBytes = 3 << 20
	maxTrialSentBytes = 3<<20 + 512<<10
	// maxWalkFiles bounds the files a directory's walk looks at, so a
	// directory of a million files is refused rather than read.
	maxWalkFiles = 4096
)

// problemsOfError returns the problems a refused document's error carries
// (its ProfileProblems detail), or none.
func problemsOfError(err error) []*v1.ProfileProblem {
	var ce *connect.Error
	if !errors.As(err, &ce) {
		return nil
	}
	for _, d := range ce.Details() {
		if m, err := connectproto.UnmarshalErrorDetail(d); err == nil {
			if p, ok := m.(*v1.ProfileProblems); ok {
				return p.GetProblems()
			}
		}
	}
	return nil
}

// trialProfileFlags are the flags that name the profile a trial run, an
// explanation or a description runs: a stored version, or a document.
type trialProfileFlags struct {
	version  string
	document string
	receiver string
	calling  string
	called   string
}

// add registers the flags.
func (f *trialProfileFlags) add(cmd *cobra.Command) {
	fl := cmd.Flags()
	fl.StringVar(&f.version, "profile", "", "the stored version to run, NAME or NAME@VERSION (the latest without @)")
	fl.StringVar(&f.document, documentFlag, "", "an unsaved document to run, its file, or - to read it from standard input")
	fl.StringVar(&f.receiver, "receiver", "", "one of the tenant's receivers: the sent files are tried as arriving at it, its receiving checks and labels included; without it the verdict is de-identification's alone")
	fl.StringVar(&f.calling, "calling-aet", "", "the sender's AE title the sent files are tried as coming from")
	fl.StringVar(&f.called, "called-aet", "", "the AE title the sent files are tried as sent to")
	cmd.MarkFlagsMutuallyExclusive("profile", documentFlag)
	cmd.MarkFlagsOneRequired("profile", documentFlag)
}

// profile returns the profile the flags name.
func (a *app) trialProfile(f *trialProfileFlags) (*v1.TrialProfile, error) {
	if f.document != "" {
		doc, err := a.readDocument(f.document)
		if err != nil {
			return nil, err
		}
		return &v1.TrialProfile{Kind: &v1.TrialProfile_Document{Document: doc}}, nil
	}
	ref, err := parseVersionArg(f.version)
	if err != nil {
		return nil, err
	}
	return &v1.TrialProfile{Kind: &v1.TrialProfile_Version{Version: &v1.ProfileVersionName{Name: ref.Name, Version: ref.Version}}}, nil
}

// reception returns the reception the flags give.
func (f *trialProfileFlags) reception() *v1.TrialReception {
	return &v1.TrialReception{Receiver: f.receiver, CallingAeTitle: f.calling, CalledAeTitle: f.called}
}

// newProfileTry builds "profile try".
func (a *app) newProfileTry() *cobra.Command {
	var f trialProfileFlags
	var records []string
	var templateFile string
	var lf localFlags
	var failOnHeld, changedOnly, local, showValues bool
	cmd := &cobra.Command{
		Use:   "try (<tenant> (--profile NAME[@VERSION] | --document FILE|-) [FILE|DIR ...] [--record ID ...] | --local --document FILE|- [--lookup TABLE=FILE ...] [--template-file FILE] [--out DIR] FILE|DIR ...) [--show-values]",
		Short: "Run a profile over sample files and show what it would do, storing nothing",
		Long: `Run a profile over sample files exactly as a receiver naming it would: each file
is de-identified, written in memory, checked after for every value the profile
removed, and shown element by element with its VR, the lengths of its value
before and after, whether it changed, the action, and the rule (or base) that
decided it. Each file ends passed (it would
be archived) or held, with the quarantine reason and its fixed cause. Nothing is
stored, and none of the tenant's secrets is used: each run has keys of its own,
so remapped UIDs, hashes, shifted dates and codes never equal the archive's
(only their form carries over), and no lookup table is read (every lookup
shows UNASSIGNED; one that would hold a file without a code makes the file
undecided). The server's audit entry keeps the counts per rule and reason,
never a value.

With --receiver, and for held files (their receiver), the receiver's own
checks run too (placing UIDs, SOP classes, its naming rule and labels), so
"passed" means that receiver would archive the file; without one the answer
says the verdict is de-identification's alone.

Files are named as paths; a directory is read recursively for its DICOM files.
At most 32 files of up to 3MiB each, 3.5MiB together, go in one run. --record
tries the held file of a quarantine record instead (repeat for more); the
server refuses it to a masked key, values shown or not, since what a run
answers of a held file can be read back one guess at a time.

No value is shown, in the table or with --json, unless --show-values asks for
them: the values are the files' own and may identify a person, and what this
command prints may leave the site (an AI agent sends it to its vendor). The
server records --show-values in its audit log, and refuses it to a masked key.
--changed-only shows only the elements that change.
--fail-on-held exits 5 when any file would be held or is undecided, or when no
receiver could name the profile, for scripts and agents.

--local runs the engine and the check after in this command, with no server
and no tenant: every argument is a file or a directory, and the profile is a
document (--document), or a version's export ("profile export", or its --json
answer, which names the version). The answer is the same as a server's for
files tried with no receiver, under keys made for the run and thrown away;
nothing is sent anywhere. A lookup answers UNASSIGNED unless --lookup gives its
table's codes, and a pixel template rule reads --template-file. A file of up to
64MiB is read at a time, at most 4096 files under one directory;
receiver.header-limit and deid.pixel-limit take their defaults. For people and
agents iterating on a profile offline.

--local --out DIR de-identifies at the source: each file the check after passes
is written as DIR/<study UID>/<series UID>/<SOP instance UID>.dcm (the new UIDs;
nothing of the input's name), owner only, never over an existing file. A file
that would be held, lacks a lookup code, or fails is not written and is listed
with its reason, and the command exits 5. The keys are the run's own, so UIDs,
hashes, shifted dates and hashed Patient IDs differ from the server's and from
another run's: give a patient's and a study's files in one run. No tenant base
profile, receiver rule or label is applied. DIR may not be, or lie inside, a
directory given to read, and no file given to read may lie under DIR.`,
		Example: `  nopacs profile try lab1 --profile research@2 ./samples/
  nopacs profile try lab1 --document draft.json series1.dcm --json
  nopacs profile try --local --document draft.json ./samples/ --changed-only
  nopacs profile try --local --document research-1.json --lookup subject=codes.csv --out ./deidentified ./study/
  nopacs profile try lab1 --profile research --record 01J9Z3K4 --changed-only`,
		Args: minimumArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			// An unset variable in a script ("--out $OUT") must not turn a
			// run that writes into a trial that exits 0.
			if cmd.Flags().Changed("out") && lf.out == "" {
				return fault.New(fault.Invalid, "--out names no directory: it is empty")
			}
			if local {
				if f.version != "" || f.receiver != "" || len(records) > 0 {
					return fault.New(fault.Invalid, "--local runs without a server: give --document, not --profile, --receiver or --record")
				}
				if lf.out != "" {
					if showValues || changedOnly {
						return fault.New(fault.Invalid, "--out lists the files it writes: it takes no --show-values or --changed-only")
					}
					return a.deidentifyLocal(ctx, &f, &lf, templateFile, args)
				}
				res, err := a.tryLocal(ctx, &f, &lf, templateFile, args, nil, nil)
				if err != nil {
					return err
				}
				trial.HideValues(res.GetResults(), showValues)
				return a.trialOut(res, changedOnly, failOnHeld, showValues)
			}
			if lf.out != "" || len(lf.lookups) > 0 {
				return fault.New(fault.Invalid, "--out and --lookup work on this machine: give them with --local")
			}
			p, err := a.trialProfile(&f)
			if err != nil {
				return err
			}
			files, err := collectFiles(args[1:])
			if err != nil {
				return err
			}
			if len(files)+len(records) == 0 {
				return fault.New(fault.Invalid, "name at least one file or directory, or give --record")
			}
			var candidates []*v1.TrialPixelTemplate
			if templateFile != "" {
				read, err := pixeltemplate.ReadFile(templateFile)
				if err != nil {
					return err
				}
				for _, t := range read {
					candidates = append(candidates, &v1.TrialPixelTemplate{Manufacturer: t.GetManufacturer(), Model: t.GetModel(), Rows: t.GetRows(),
						Columns: t.GetColumns(), SopClass: t.GetSopClass(), Rectangles: t.GetRectangles(), Station: t.GetStation()})
				}
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.TryProfileResponse, error) {
				return c.Profiles.TryProfile(ctx, &v1.TryProfileRequest{Tenant: args[0], Profile: p, Files: files, QuarantineRecords: records, Reception: f.reception(),
					ShowValues: showValues, PixelTemplates: candidates})
			})
			if err != nil {
				return a.withProblems(err)
			}
			// The server hides the values unless asked; hidden here too, so
			// a server that answered them anyway prints none.
			hideAnswered(res.GetResults(), showValues)
			return a.trialOut(res, changedOnly, failOnHeld, showValues)
		}),
	}
	cmd.Flags().BoolVar(&showValues, "show-values", false, "show each element's values before and after (audited by the server; refused to a masked key)")
	f.add(cmd)
	lf.add(cmd)
	cmd.Flags().BoolVar(&local, "local", false, "run the engine and the check in this command, with no server: every argument is a file or directory, the profile a --document or a version's export")
	cmd.Flags().StringArrayVar(&records, "record", nil, "the id of a quarantine record whose held file to try; repeat for more (refused to a masked key)")
	cmd.Flags().BoolVar(&failOnHeld, "fail-on-held", false, "exit 5 when any file would be held or is undecided, or no receiver could name the profile")
	cmd.Flags().BoolVar(&changedOnly, "changed-only", false, "show only the elements whose value or presence changes")
	cmd.Flags().StringVar(&templateFile, "template-file", "", "pixel templates to try in place of the tenant's, a JSON or CSV file as \"deid template import\" reads; nothing is stored")
	return cmd
}

// trialOut writes a trial run's answer and, with failOnHeld, fails when a
// file would be held or is undecided, or no receiver could name the
// profile.
func (a *app) trialOut(res *v1.TryProfileResponse, changedOnly, failOnHeld, showValues bool) error {
	if err := messageOut(a, res, func(w io.Writer) error { return a.trialText(w, res, changedOnly, showValues) }); err != nil {
		return err
	}
	if !failOnHeld {
		return nil
	}
	s := res.GetSummary()
	switch {
	case res.GetReceptionRefusal() != "":
		return fault.New(fault.Precondition, "no receiver could name this profile: "+output.Clean(res.GetReceptionRefusal()))
	case s.GetHeld() > 0 || s.GetUndecided() > 0:
		return fault.New(fault.Precondition, fmt.Sprintf("%d of %d files would be held, and %d depend on a lookup table", s.GetHeld(), s.GetFiles(), s.GetUndecided()))
	}
	return nil
}

// minimumArgs requires at least n positional arguments.
func minimumArgs(n int) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if len(args) < n {
			return fault.New(fault.Invalid, fmt.Sprintf("wrong number of arguments (want at least %d, got %d); usage: %s", n, len(args), cmd.UseLine()))
		}
		return nil
	}
}

// newProfileExplain builds "profile explain".
func (a *app) newProfileExplain() *cobra.Command {
	var f trialProfileFlags
	var record string
	cmd := &cobra.Command{
		Use:   "explain <tenant> (--profile NAME[@VERSION] | --document FILE|-) (FILE | --record ID)",
		Short: "Show which rule decides each element of a file, and why",
		Long: `For one file, show for each element the rule (or base) that decides it, how
that rule selects the element (place, tag, private element, private block,
group, VR: from the most specific), its reason, and every other rule that
matches it with why it does not decide: its conditions do not hold, a more
specific rule decides, a later rule of the same kind decides, or the engine's
floor (which never keeps a person's name or identifiers) overrides it. No value
of the file is shown. Nothing is stored.`,
		Example: `  nopacs profile explain lab1 --profile research@2 series1.dcm
  nopacs profile explain lab1 --document draft.json --record 01J9Z3K4 --json`,
		Args: rangeArgs(1, 2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if (len(args) == 2) == (record != "") {
				return fault.New(fault.Invalid, "name one file, or give --record, one of the two")
			}
			p, err := a.trialProfile(&f)
			if err != nil {
				return err
			}
			req := &v1.ExplainProfileRequest{Tenant: args[0], Profile: p, QuarantineRecord: record, Reception: f.reception()}
			if len(args) == 2 {
				files, err := collectFiles(args[1:2])
				if err != nil {
					return err
				}
				if len(files) != 1 {
					return fault.New(fault.Invalid, "explain takes one file")
				}
				req.File = files[0]
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ExplainProfileResponse, error) {
				return c.Profiles.ExplainProfile(ctx, req)
			})
			if err != nil {
				return a.withProblems(err)
			}
			return messageOut(a, res, func(w io.Writer) error {
				if res.GetRefusal() != "" {
					_, _ = fmt.Fprintf(w, "The engine refuses the file: %s %s\n", res.GetRefusal(), res.GetRefusalPath())
				}
				rows := [][]string{}
				for _, e := range res.GetElements() {
					others := []string{}
					for _, o := range e.GetOthers() {
						others = append(others, ruleText(o.GetRule(), o.GetRuleName(), o.GetOrigin())+": "+o.GetWhyNot())
					}
					if n := e.GetOthersOmitted(); n > 0 {
						others = append(others, "+"+strconv.Itoa(int(n))+" more")
					}
					rows = append(rows, []string{e.GetPath(), output.Dash(e.GetKeyword()), e.GetAction(), ruleText(e.GetRule(), e.GetRuleName(), e.GetOrigin()),
						output.Dash(e.GetSelectedBy()), output.Dash(strings.Join(others, "; ")), output.Clean(e.GetReason())})
				}
				if err := output.Table(w, a.style(), []string{"PATH", "KEYWORD", "ACTION", "DECIDED BY", "SELECTED BY", "NOT DECIDING", "WHY"}, rows); err != nil {
					return err
				}
				if n := res.GetElementsOmitted(); n > 0 {
					_, _ = fmt.Fprintf(w, "(%d more elements not shown; the answer is bounded)\n", n)
				}
				return nil
			})
		}),
	}
	f.add(cmd)
	cmd.Flags().StringVar(&record, "record", "", "the id of a quarantine record whose held file to explain (refused to a masked key)")
	return cmd
}
