// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/cli/ruleset"
	"github.com/amrshadid/nopacs/internal/fault"
)

// newRoute builds "route".
func (a *app) newRoute() *cobra.Command {
	return group("route", "Make, read and try a receiver's routing rule sets",
		`A receiver's routing is a rule set: a numbered version, never changed once
made, which the receiver runs once it is activated. Discard rules come first and
judge each file by itself as it arrives: the first whose condition holds drops
it. A dropped file is not archived and not held, and cannot be had back; how
many each rule dropped is counted (route hits). A file no rule can be judged
over is kept. Archive rules run in order
over the first file of a new study's first reception, as received: the first
whose condition holds chooses the storage and, optionally, the profile version
its files are de-identified with in place of the receiver's. Forward rules all
run: each whose condition holds forwards the reception to its senders, whole
or only the series its series filter holds for, optionally de-identified for
the destination by a profile that may only tighten the archive's.

Conditions are written in the condition language a search uses too, such as
  Modality in ("CT", "MR") and SeriesDescription contains "t1"
  calling_ae == "SCANNER1" or (0029,"SIEMENS CSA HEADER",10) present
An attribute the file does not hold makes a comparison false. No condition may
read who the patient is (Patient's Name and ID, birth date, any person's name).

A rule set is written as a JSON file (the API's RuleSet): create reads one,
export writes one to edit. explain shows, rule by rule, the comparison that
decided it, its tag and VR, never the file's values unless --show-values;
dry-run tries a version over the receiver's latest studies; hits counts what
each rule routed and dropped. Creating and activating need admin on the tenant; explain and
dry-run operator; the rest reader.`,
		a.newRouteCreate(), a.newRouteGet(), a.newRouteList(), a.newRouteActivate(), a.newRouteExport(),
		a.newRouteExplain(), a.newRouteDryRun(), a.newRouteHits())
}

// readRuleSetFile reads a rule set file from a path, or standard input for
// "-", as the API's RuleSet in its JSON form, strictly: a field RuleSet does
// not have is refused, so a misspelled field is an error, never ignored.
func (a *app) readRuleSetFile(from string) (*v1.RuleSet, error) {
	var b []byte
	var err error
	if from == "-" {
		if a.env.Stdin == nil {
			return nil, fault.New(fault.Invalid, "- has no standard input to read")
		}
		b, err = io.ReadAll(io.LimitReader(a.env.Stdin, ruleset.MaxFile+1))
	} else {
		return ruleset.ReadFile(from)
	}
	if err != nil {
		return nil, fault.Wrap(fault.Invalid, err, "cannot read "+from)
	}
	return ruleset.Parse(from, b)
}

// newRouteCreate builds "route create".
func (a *app) newRouteCreate() *cobra.Command {
	var idempotencyKey string
	var activate, force, existsOk, allowIdentifying, yes bool
	var comment, forceReason string
	cmd := &cobra.Command{
		Use:   "create <tenant> <receiver> FILE|- [--activate [--yes]] [--comment TEXT]",
		Short: "Make a receiver's next rule set version from a file, and activate it",
		Long: `Make a receiver's next rule set version from a JSON file (the API's RuleSet:
discardRules, archiveRules, quarantineUnmatched, forwardRules, comment), as
"route export" writes one. With --activate the receiver runs it at once, in the same change;
an activation is refused (exit 5, nothing stored) when a rule names a storage,
sender or profile version the tenant does not have, or a destination profile
would keep more of a file than the archive does. An archive rule's profile
version that the receiver does not already run needs a trial first ("receiver
try-profile") with no file it would hold; --force with --force-reason TEXT
activates without one, and the reason is audited. --comment replaces the
file's. An archive rule's naming rule that puts a value identifying a person
into a label as received ({PatientID}, any attribute the DICOM Basic Profile
removes) is refused unless --allow-identifying-labels says it is meant, since
labels are never withheld; {#PatientID} hashes it.

A discard rule has a name, a condition ("when") and a reason, all required:
  {"name": "no-localizers", "when": "ImageType[2] == \"LOCALIZER\"",
   "reason": "scout images are not read"}
It drops every file its condition holds for, as it arrives and for good. Say
what is to be dropped, never what is to be kept: a condition with "not" also
holds for a file that lacks the attribute. The reason is repeated in the audit
log and in events, so never put a value of a file in it. With --activate, a
version with discard rules is made first and not running; what its rules would
have dropped of the receiver's latest studies is shown, and it is activated
once the receiver's name is typed. --yes activates it in one step and shows
nothing; without a terminal --yes is required.

An archive rule may choose defacing for the studies it chooses with "deface":
DEFACE_MODE_OFF, DEFACE_MODE_ON or DEFACE_MODE_REQUIRED, which win over the
receiver's and the tenant's (left out, the rule follows them): off archives
head MR and CT series as they came; on removes the face and ears, and archives
a series that cannot be defaced as it came with the reason; required holds such
a series (deface_failed). Off or on where the tenant requires defacing is the
installation's admin's to set.`,
		Example: `  nopacs route create lab1 scanner1 rules.json --activate --comment "MR to the research storage"
  nopacs route create lab1 scanner2 scanner1-rules.json
  nopacs route create lab1 scanner1 no-localizers.json --activate --yes`,
		Args: exactArgs(3),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			rs, err := a.readRuleSetFile(args[2])
			if err != nil {
				return err
			}
			if cmd.Flags().Changed("comment") {
				rs.Comment = comment
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			if existsOk {
				same, err := sameLatestRuleSet(ctx, c, cmd, args[0], args[1], rs, activate)
				if err != nil {
					return err
				}
				if same != nil {
					return a.ruleSetOut(same)
				}
			}
			req := &v1.CreateRuleSetRequest{IdempotencyKey: idempotencyKey, Tenant: args[0], Receiver: args[1], RuleSet: rs, Activate: activate,
				Force: force, ForceReason: forceReason, AllowIdentifyingLabels: allowIdentifying}
			// Only a version that is stored can be tried, so one whose discard
			// rules are asked about is made first and activated after the
			// answer.
			ask := activate && !yes && len(rs.GetDiscardRules()) > 0
			if ask {
				if a.env.Stdin == nil || !a.terminal() {
					// Refused before a version is made that nobody activates.
					return a.confirmTypedNamed(false, "the name of receiver", args[1], "made", discardEffect(args[1], 0, rs))
				}
				req.Activate, req.Force, req.ForceReason = false, false, ""
			}
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.CreateRuleSetResponse, error) { return c.Routes.CreateRuleSet(ctx, req) })
			if err != nil {
				return err
			}
			made := res.GetRuleSet()
			if ask {
				_, _ = fmt.Fprintf(a.env.Stderr, "Version %d is made, not running.\n", made.GetVersion())
				if err := a.confirmDiscards(ctx, c, cmd, args[0], made, false); err != nil {
					return err
				}
				run, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ActivateRuleSetResponse, error) {
					return c.Routes.ActivateRuleSet(ctx, &v1.ActivateRuleSetRequest{Tenant: args[0], Receiver: args[1], Version: made.GetVersion(),
						Force: force, ForceReason: forceReason, AllowIdentifyingLabels: allowIdentifying})
				})
				if err != nil {
					return err
				}
				made = run.GetRuleSet()
			}
			if err := a.ruleSetOut(made); err != nil {
				return err
			}
			a.next(nextAfterRoute(args[0], args[1], made))
			return nil
		}),
	}
	cmd.Flags().BoolVar(&force, "force", false, "with --activate, run a profile version that was not tried or whose trial held files; needs --force-reason")
	cmd.Flags().StringVar(&forceReason, "force-reason", "", "why the activation is forced; audited")
	cmd.Flags().BoolVar(&activate, "activate", false, "make the receiver run the new version at once")
	cmd.Flags().BoolVar(&yes, "yes", false, "with --activate, "+discardUsage)
	cmd.Flags().BoolVar(&allowIdentifying, "allow-identifying-labels", false, "keep an archive rule's naming rule that puts a value identifying a person (a plain {PatientID}, {PatientName}, {AccessionNumber}...) into the labels of a receiver that archives as received; labels are never withheld, so every key, log, event and webhook reads them")
	cmd.Flags().StringVar(&comment, "comment", "", "why the version is made, at most 1024 bytes on one line")
	addIdempotencyKeyFlag(cmd, &idempotencyKey)
	cmd.Flags().BoolVar(&existsOk, "exists-ok", false, "when the receiver's latest version holds these same rules and comment (and, with --activate, is the one it runs), answer it, make no version and exit 0")
	return cmd
}

// sameLatestRuleSet returns the receiver's latest rule set version when it
// is what rs asks for (every rule, the choice for an unmatched study and the
// comment; the receiver, version, time and maker are the server's), and,
// with activate, the receiver runs it; nil when there is none or it differs,
// so a version is made. A rule set is a series of versions, never a name
// taken, so --exists-ok on "route create" asks whether the next version
// would only repeat the last.
func sameLatestRuleSet(ctx context.Context, c *client.Client, cmd *cobra.Command, tenantName, receiver string, rs *v1.RuleSet, activate bool) (*v1.RuleSet, error) {
	list, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListRuleSetsResponse, error) {
		return c.Routes.ListRuleSets(ctx, &v1.ListRuleSetsRequest{Tenant: tenantName, Receiver: receiver, PageSize: 1})
	})
	if err != nil || len(list.GetRuleSets()) == 0 {
		return nil, err
	}
	got, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetRuleSetResponse, error) {
		return c.Routes.GetRuleSet(ctx, &v1.GetRuleSetRequest{Tenant: tenantName, Receiver: receiver, Version: list.GetRuleSets()[0].GetVersion()})
	})
	if err != nil {
		return nil, err
	}
	latest := got.GetRuleSet()
	if activate && !latest.GetActive() {
		return nil, nil
	}
	asked := proto.CloneOf(rs)
	have := proto.CloneOf(latest)
	for _, m := range []*v1.RuleSet{asked, have} {
		m.Receiver, m.Version, m.CreateTime, m.CreatedByKey, m.Active = "", 0, nil, "", false
	}
	if !proto.Equal(asked, have) {
		return nil, nil
	}
	return latest, nil
}

// versionFlag registers --version on cmd.
func versionFlag(cmd *cobra.Command, v *int64, what string) {
	cmd.Flags().Int64Var(v, "version", 0, what)
}

// newRouteGet builds "route get".
func (a *app) newRouteGet() *cobra.Command {
	var version int64
	cmd := &cobra.Command{
		Use:   "get <tenant> <receiver> [--version N]",
		Short: "Show the rule set a receiver runs, or one of its versions",
		Long: `Show a receiver's rule set: the version it runs, or --version N. Each rule is
shown with its condition, as written; with --json the API's RuleSet.`,
		Example: `  nopacs route get lab1 scanner1
  nopacs route get lab1 scanner1 --version 2 --json`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			v, err := boundedInt32("version", version, 0, 1000000)
			if err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetRuleSetResponse, error) {
				return c.Routes.GetRuleSet(ctx, &v1.GetRuleSetRequest{Tenant: args[0], Receiver: args[1], Version: v})
			})
			if err != nil {
				return err
			}
			return a.ruleSetOut(res.GetRuleSet())
		}),
	}
	versionFlag(cmd, &version, "the version to show; 0, the default, for the one the receiver runs")
	return cmd
}

// ruleSetOut writes a rule set: the API's message with --json, and
// otherwise its rules as tables.
func (a *app) ruleSetOut(rs *v1.RuleSet) error {
	return messageOut(a, rs, func(w io.Writer) error { return a.ruleSetTable(w, rs) })
}

// profileText writes a profile version reference, or what stands for none.
func profileText(p *v1.ProfileVersionRef, none string) string {
	if p == nil {
		return none
	}
	return p.GetName() + "@" + strconv.Itoa(int(p.GetVersion()))
}

// whenText writes a condition, or what an empty one holds for.
func whenText(s, empty string) string {
	if s == "" {
		return empty
	}
	return output.Clean(s)
}

// ruleSetTable writes a rule set's heading, its archive rules and its
// forward rules.
func (a *app) ruleSetTable(w io.Writer, rs *v1.RuleSet) error {
	state := ""
	if rs.GetActive() {
		state = " (running)"
	}
	if _, err := fmt.Fprintf(w, "Rule set %s@%d%s, made %s by %s\n", output.Clean(rs.GetReceiver()), rs.GetVersion(), state,
		a.when(rs.GetCreateTime()), output.Dash(rs.GetCreatedByKey())); err != nil {
		return err
	}
	if rs.GetComment() != "" {
		if _, err := fmt.Fprintf(w, "Comment: %s\n", output.Clean(rs.GetComment())); err != nil {
			return err
		}
	}
	if err := a.discardTable(w, rs); err != nil {
		return err
	}
	rows := make([][]string, 0, len(rs.GetArchiveRules()))
	for i, r := range rs.GetArchiveRules() {
		rows = append(rows, []string{strconv.Itoa(i + 1), r.GetName(), whenText(r.GetWhen(), "every study"), r.GetStorage(),
			profileText(r.GetProfile(), "receiver's"), ruleDefaceText(r.GetDeface())})
	}
	if _, err := fmt.Fprintln(w, "\nArchive rules (the first that holds chooses):"); err != nil {
		return err
	}
	if err := output.Table(w, a.style(), []string{"#", "RULE", "WHEN", "STORAGE", "PROFILE", "DEFACE"}, rows); err != nil {
		return err
	}
	otherwise := "the receiver's storage and profile"
	if rs.GetQuarantineUnmatched() {
		otherwise = "held as unrouted"
	}
	if _, err := fmt.Fprintf(w, "A study no archive rule chooses: %s\n\nForward rules (each that holds forwards):\n", otherwise); err != nil {
		return err
	}
	rows = rows[:0]
	for _, r := range rs.GetForwardRules() {
		rows = append(rows, []string{r.GetName(), whenText(r.GetWhen(), "every reception"), whenText(r.GetSeries(), "every series"),
			strings.Join(r.GetSenders(), ", "), profileText(r.GetDestinationProfile(), "as archived")})
	}
	return output.Table(w, a.style(), []string{"RULE", "WHEN", "SERIES", "SENDERS", "COPY PROFILE"}, rows)
}

// newRouteList builds "route list".
func (a *app) newRouteList() *cobra.Command {
	var lf listFlags
	cmd := &cobra.Command{
		Use:   "list <tenant> <receiver> [--limit N | --all]",
		Short: "List a receiver's rule set versions, the newest first",
		Long: `List a receiver's rule set versions, the newest first, each with when and by
which key it was made, how many rules it has, its comment, and which one the
receiver runs.`,
		Example: `  nopacs route list lab1 scanner1`,
		Args:    exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if err := lf.check(); err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			items, more, err := fetchPages(ctx, lf, func(ctx context.Context, size int32, token string) ([]*v1.RuleSet, string, error) {
				res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListRuleSetsResponse, error) {
					return c.Routes.ListRuleSets(ctx, &v1.ListRuleSetsRequest{Tenant: args[0], Receiver: args[1], PageSize: size, PageToken: token})
				})
				return res.GetRuleSets(), res.GetNextPageToken(), err
			})
			if err != nil {
				return err
			}
			return listOut(a, "ruleSets", items, more, func() error {
				return a.write(func(w io.Writer) error {
					rows := make([][]string, 0, len(items))
					for _, rs := range items {
						running := ""
						if rs.GetActive() {
							running = "yes"
						}
						rows = append(rows, []string{strconv.Itoa(int(rs.GetVersion())), running, a.when(rs.GetCreateTime()),
							output.Dash(rs.GetCreatedByKey()), strconv.Itoa(len(rs.GetDiscardRules())), strconv.Itoa(len(rs.GetArchiveRules())), strconv.Itoa(len(rs.GetForwardRules())),
							output.Clean(rs.GetComment())})
					}
					return output.Table(w, a.style(), []string{"VERSION", "RUNNING", "MADE", "BY", "DISCARD", "ARCHIVE", "FORWARD", "COMMENT"}, rows)
				})
			})
		}),
	}
	lf.add(cmd)
	return cmd
}

// newRouteActivate builds "route activate".
func (a *app) newRouteActivate() *cobra.Command {
	var force, allowIdentifying, yes bool
	var forceReason string
	cmd := &cobra.Command{
		Use:   "activate <tenant> <receiver> <version> [--yes]",
		Short: "Make a receiver run one of its rule set versions, or none (0)",
		Long: `Make a receiver run one of its rule set versions: an older one to go back to
it, or 0 to run none, every study then going as the receiver says. It applies
to receptions identified from then on; a study already made keeps where it
went. The activation is checked as "route create --activate" checks one,
--force, --force-reason and --allow-identifying-labels included.

A version with discard rules drops files as they arrive, for good: what its
rules would have dropped of the receiver's latest studies is shown first, and it
runs once the receiver's name is typed. --yes skips both; without a terminal it
is required (exit 2 without it, nothing changed).`,
		Example: `  nopacs route activate lab1 scanner1 2
  nopacs route activate lab1 scanner1 3 --yes
  nopacs route activate lab1 scanner1 0`,
		Args: exactArgs(3),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			n, err := strconv.ParseInt(args[2], 10, 64)
			if err != nil {
				return fault.New(fault.Invalid, "the version is a whole number, 0 for none")
			}
			v, err := boundedInt32("version", n, 0, 1000000)
			if err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			if v > 0 && !yes {
				got, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetRuleSetResponse, error) {
					return c.Routes.GetRuleSet(ctx, &v1.GetRuleSetRequest{Tenant: args[0], Receiver: args[1], Version: v})
				})
				if err != nil {
					return err
				}
				if err := a.confirmDiscards(ctx, c, cmd, args[0], got.GetRuleSet(), false); err != nil {
					return err
				}
			}
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ActivateRuleSetResponse, error) {
				return c.Routes.ActivateRuleSet(ctx, &v1.ActivateRuleSetRequest{Tenant: args[0], Receiver: args[1], Version: v,
					Force: force, ForceReason: forceReason, AllowIdentifyingLabels: allowIdentifying})
			})
			if err != nil {
				return err
			}
			if res.GetRuleSet() == nil {
				return messageOut(a, res, func(w io.Writer) error {
					_, err := fmt.Fprintf(w, "The receiver %s runs no rule set: every study goes as the receiver says.\n", output.Clean(args[1]))
					return err
				})
			}
			return a.ruleSetOut(res.GetRuleSet())
		}),
	}
	cmd.Flags().BoolVar(&yes, "yes", false, discardUsage)
	cmd.Flags().BoolVar(&force, "force", false, "run a profile version that was not tried or whose trial held files; needs --force-reason")
	cmd.Flags().BoolVar(&allowIdentifying, "allow-identifying-labels", false, "keep an archive rule's naming rule that puts a value identifying a person (a plain {PatientID}, {PatientName}, {AccessionNumber}...) into the labels of a receiver that archives as received; labels are never withheld, so every key, log, event and webhook reads them")
	cmd.Flags().StringVar(&forceReason, "force-reason", "", "why the activation is forced; audited")
	return cmd
}

// newRouteExport builds "route export".
func (a *app) newRouteExport() *cobra.Command {
	var version int64
	var to string
	cmd := &cobra.Command{
		Use:   "export <tenant> <receiver> [--version N] [--out FILE]",
		Short: "Write a receiver's rule set to a file, to edit and give to create",
		Long: `Write a receiver's rule set, the version it runs or --version N, as the JSON
file "route create" reads: its rules, its default and its comment, without what
the server answers (its version and times). To standard output, or --out.`,
		Example: `  nopacs route export lab1 scanner1 --out rules.json`,
		Args:    exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			v, err := boundedInt32("version", version, 0, 1000000)
			if err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetRuleSetResponse, error) {
				return c.Routes.GetRuleSet(ctx, &v1.GetRuleSetRequest{Tenant: args[0], Receiver: args[1], Version: v})
			})
			if err != nil {
				return err
			}
			rs := res.GetRuleSet()
			edit := &v1.RuleSet{DiscardRules: rs.GetDiscardRules(), ArchiveRules: rs.GetArchiveRules(), QuarantineUnmatched: rs.GetQuarantineUnmatched(),
				ForwardRules: rs.GetForwardRules(), Comment: rs.GetComment()}
			// Only what is set, so the file holds what create reads and
			// nothing the server answers.
			text, err := protojson.MarshalOptions{Multiline: true, Indent: "  "}.Marshal(edit)
			if err != nil {
				return fault.Wrap(fault.Internal, err, "writing the rule set")
			}
			b := bytes.NewBuffer(append(text, '\n'))
			if to == "" {
				return a.write(func(w io.Writer) error { _, err := w.Write(b.Bytes()); return err })
			}
			if err := os.WriteFile(to, b.Bytes(), 0o600); err != nil {
				return fault.Wrap(fault.Invalid, err, "cannot write --out "+to)
			}
			return nil
		}),
	}
	versionFlag(cmd, &version, "the version to write; 0, the default, for the one the receiver runs")
	cmd.Flags().StringVar(&to, "out", "", "the file to write; standard output when not given")
	a.renameFlags(cmd, "to", "out")
	return cmd
}
