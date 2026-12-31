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

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// maxExplainFile is the largest file "route explain" sends: the server's
// bound.
const maxExplainFile = 64 << 20

// newRouteExplain builds "route explain".
func (a *app) newRouteExplain() *cobra.Command {
	var version int64
	var file, instance, calling, called string
	var show bool
	cmd := &cobra.Command{
		Use:   "explain <tenant> <receiver> (--file FILE.dcm [--calling-aet AE] [--called-aet AE] | --instance PATIENT/STUDY/SERIES[/UID]) [--version N] [--show-values]",
		Short: "Show what a rule set decides for one file, rule by rule",
		Long: `Show what a receiver's rule set (the version it runs, or --version N) decides
for one file (a file a discard rule drops is judged by no other rule): a DICOM file read from --file, as the receiver would receive it
from --calling-aet, or an instance the archive holds (--instance, its series'
first instance without a UID). For each rule: its result (true, false, unknown
or unusable) and the comparison that decided it, with the attribute's tag, VR
and whether the file holds it. The values the comparison saw are hidden unless
--show-values, which is recorded in the audit log and refused to a masked key.
An archived header is de-identified, so a comparison on an attribute its profile
removed is unknown. Needs the operator role on the tenant.`,
		Example: `  nopacs route explain lab1 scanner1 --file study/0001.dcm --calling-aet SCANNER1
  nopacs route explain lab1 scanner1 --instance pat-01/stu-01/ser-01 --json`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			v, err := boundedInt32("version", version, 0, 1000000)
			if err != nil {
				return err
			}
			req := &v1.ExplainRouteRequest{Tenant: args[0], Receiver: args[1], Version: v, ShowValues: show,
				CallingAeTitle: calling, CalledAeTitle: called}
			switch {
			case (file == "") == (instance == ""):
				return fault.New(fault.Invalid, "give one of --file and --instance")
			case file != "":
				b, err := readExplained(file, maxExplainFile)
				if err != nil {
					return err
				}
				req.Source = &v1.ExplainRouteRequest_File{File: b}
			default:
				parts := strings.Split(instance, "/")
				if len(parts) < 3 || len(parts) > 4 {
					return fault.New(fault.Invalid, "--instance is PATIENT/STUDY/SERIES or PATIENT/STUDY/SERIES/UID")
				}
				in := &v1.RouteInstance{PatientLabel: parts[0], StudyLabel: parts[1], SeriesLabel: parts[2]}
				if len(parts) == 4 {
					in.InstanceId = parts[3]
				}
				req.Source = &v1.ExplainRouteRequest_Instance{Instance: in}
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ExplainRouteResponse, error) {
				return c.Routes.ExplainRoute(ctx, req)
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error { return a.explainTable(w, res, show) })
		}),
	}
	versionFlag(cmd, &version, "the version to explain; 0, the default, for the one the receiver runs")
	cmd.Flags().StringVar(&file, "file", "", "a DICOM file to explain, as the receiver would receive it")
	cmd.Flags().StringVar(&instance, "instance", "", "an archived instance: PATIENT/STUDY/SERIES, or with /UID")
	cmd.Flags().StringVar(&calling, "calling-aet", "", "the calling AE title --file is explained as received from")
	cmd.Flags().StringVar(&called, "called-aet", "", "the called AE title --file is explained as received with")
	cmd.Flags().BoolVar(&show, "show-values", false, "show the values each deciding comparison saw (audited; refused to a masked key)")
	return cmd
}

// readExplained reads the file an explanation sends, at most limit bytes.
func readExplained(path string, limit int64) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fault.Wrap(fault.Invalid, err, "cannot read "+path)
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, fault.New(fault.Invalid, path+" is not a file of at most "+strconv.FormatInt(limit>>20, 10)+"MiB")
	}
	return readBounded(path, info.Size())
}

// truthWord names a condition's result.
func truthWord(t v1.RouteTruth) string {
	return strings.ToLower(strings.TrimPrefix(t.String(), "ROUTE_TRUTH_"))
}

// phaseWord names a rule's phase.
func phaseWord(p v1.RulePhase) string {
	return strings.ToLower(strings.TrimPrefix(p.String(), "RULE_PHASE_"))
}

// explainTable writes an explanation: the decision, then each rule's
// result and the comparison that decided it.
func (a *app) explainTable(w io.Writer, res *v1.ExplainRouteResponse, show bool) error {
	d := res.GetDecision()
	var verdict string
	switch {
	case d.GetDiscardRule() != "":
		_, err := fmt.Fprintf(w, "Version %d: dropped by discard rule %s: never archived\n\n", res.GetVersion(), output.Clean(d.GetDiscardRule()))
		if err != nil {
			return err
		}
		return a.explainRules(w, res, show)
	case d.GetUnrouted() != "":
		verdict = "held as unrouted (" + d.GetUnrouted() + ")"
		if d.GetArchiveRule() != "" {
			verdict += ", at rule " + output.Clean(d.GetArchiveRule())
		}
	case d.GetArchiveUnknown():
		verdict = "unknown: a rule before any that holds reads a value the header does not keep"
	case d.GetArchiveRule() != "":
		verdict = "archive rule " + output.Clean(d.GetArchiveRule()) + " to " + d.GetStorage() + ", profile " + profileText(d.GetProfile(), "receiver's")
	default:
		verdict = "no archive rule: the receiver's storage " + output.Dash(d.GetStorage())
	}
	forward := output.Dash(strings.Join(d.GetForwardRules(), ", "))
	if len(d.GetForwardUnknown()) > 0 {
		forward += " (unknown: " + strings.Join(d.GetForwardUnknown(), ", ") + ")"
	}
	if _, err := fmt.Fprintf(w, "Version %d: %s\nForward rules that hold: %s\n\n", res.GetVersion(), verdict, forward); err != nil {
		return err
	}
	if n := d.GetDiscardUnknown(); len(n) > 0 {
		if _, err := fmt.Fprintf(w, "Discard rules that cannot be judged over it, so they keep it: %s\n\n", output.Clean(strings.Join(n, ", "))); err != nil {
			return err
		}
	}
	return a.explainRules(w, res, show)
}

// explainRules writes each rule's result and the comparison that decided it.
func (a *app) explainRules(w io.Writer, res *v1.ExplainRouteResponse, show bool) error {
	header := []string{"PHASE", "RULE", "RESULT", "DECIDED BY", "TAG", "VR", "PRESENT"}
	if show {
		header = append(header, "VALUES")
	}
	rows := make([][]string, 0, len(res.GetRules()))
	for _, r := range res.GetRules() {
		dc := r.GetDecidedBy()
		by := "no condition"
		switch {
		case r.GetUnusable() != "":
			by = r.GetUnusable()
		case dc != nil:
			by = dc.GetComparison()
		}
		present := ""
		if dc != nil {
			present = "no"
			if dc.GetPresent() {
				present = "yes"
			}
		}
		row := []string{phaseWord(r.GetPhase()), r.GetRule(), truthWord(r.GetTruth()), by, output.Dash(dc.GetTag()), output.Dash(dc.GetVr()), output.Dash(present)}
		if show {
			row = append(row, strings.Join(dc.GetValues(), `\`))
		}
		rows = append(rows, row)
	}
	if err := output.Table(w, a.style(), header, rows); err != nil {
		return err
	}
	if !show {
		_, err := fmt.Fprintln(w, "Values are hidden; --show-values shows them (audited).")
		return err
	}
	return nil
}

// newRouteDryRun builds "route dry-run".
func (a *app) newRouteDryRun() *cobra.Command {
	var version, studies int64
	cmd := &cobra.Command{
		Use:   "dry-run <tenant> <receiver> [--version N] [--studies N]",
		Short: "Try a rule set version on a receiver's latest studies",
		Long: `Try a rule set version (the one the receiver runs, or --version N) on the
receiver's latest studies (--studies, 100 by default, at most 1000), and show
for each the rules that routed it beside the rules the version would choose:
same, changed, or unknown. It reads one metadata file per series and the
study's AE titles, and changes nothing. The archive's headers are
de-identified, so a study whose result depends on a value its profile removed
is unknown, never counted as matching or not. A version with discard rules is
tried on every instance of those studies: how many each rule would have dropped,
and for how many that cannot be known. Needs the operator role.`,
		Example: `  nopacs route create lab1 scanner1 new.json
  nopacs route dry-run lab1 scanner1 --version 4 --studies 200`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			v, err := boundedInt32("version", version, 0, 1000000)
			if err != nil {
				return err
			}
			n, err := boundedInt32("studies", studies, 1, 1000)
			if err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.DryRunRoutesResponse, error) {
				return c.Routes.DryRunRoutes(ctx, &v1.DryRunRoutesRequest{Tenant: args[0], Receiver: args[1], Version: v, Studies: n})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error {
				rows := make([][]string, 0, len(res.GetStudies()))
				for _, s := range res.GetStudies() {
					would := output.Dash(s.GetArchiveRule())
					if s.GetArchiveUnknown() {
						would = "unknown"
					}
					fwd := strings.Join(s.GetForwardRules(), ", ")
					if len(s.GetForwardUnknown()) > 0 {
						fwd += " ?" + strings.Join(s.GetForwardUnknown(), ", ?")
					}
					outcome := strings.ToLower(strings.TrimPrefix(s.GetOutcome().String(), "DRY_RUN_OUTCOME_"))
					if n := s.GetDroppedInstances(); n > 0 {
						outcome += fmt.Sprintf(", %d of %d instances dropped", n, s.GetInstances())
					}
					if s.GetUnreadable() != "" {
						outcome += ": " + s.GetUnreadable()
					}
					rows = append(rows, []string{s.GetPatientLabel() + "/" + s.GetStudyLabel(),
						output.Dash(s.GetRecordedArchiveRule()) + " @" + strconv.Itoa(int(s.GetRecordedVersion())),
						output.Dash(strings.Join(s.GetRecordedForwardRules(), ", ")), would, output.Dash(fwd), outcome})
				}
				if err := output.Table(w, a.style(), []string{"STUDY", "WENT BY", "FORWARDED BY", "WOULD GO BY", "WOULD FORWARD BY", "OUTCOME"}, rows); err != nil {
					return err
				}
				if _, err := fmt.Fprintf(w, "Version %d: %d the same, %d changed, %d unknown\n", res.GetVersion(), res.GetSame(), res.GetChanged(), res.GetUnknown()); err != nil {
					return err
				}
				return a.dryRunDiscards(w, res)
			})
		}),
	}
	versionFlag(cmd, &version, "the version to try; 0, the default, for the one the receiver runs")
	cmd.Flags().Int64Var(&studies, "studies", 100, "how many of the latest studies to try it on, 1 to 1000")
	return cmd
}

// newRouteHits builds "route hits".
func (a *app) newRouteHits() *cobra.Command {
	var version int64
	var study string
	cmd := &cobra.Command{
		Use:   "hits <tenant> <receiver> [--version N] [--study PATIENT/STUDY]",
		Short: "Count the receptions each rule routed and the files each dropped",
		Long: `Count, for each rule of a receiver's rule sets (every version, or --version
N), the receptions it routed and the series its forwards sent, and when it last
routed one, from the record each reception keeps. "(default)" is a reception no
archive rule chose. For each discard rule: the files it dropped, the studies they
are of, and the files kept because the rule could not be judged over them, a
sign that its condition reads a value the files do not hold as it expects. A
file sent again is dropped and counted again: no list of the files dropped is
kept. --study counts what the discard rules dropped of one study alone, so a
missing image is told from a lost one.`,
		Example: `  nopacs route hits lab1 scanner1 --version 3
  nopacs route hits lab1 scanner1 --study pat-01/stu-01`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			v, err := boundedInt32("version", version, 0, 1000000)
			if err != nil {
				return err
			}
			req := &v1.GetRouteHitsRequest{Tenant: args[0], Receiver: args[1], Version: v}
			if cmd.Flags().Changed("study") {
				if req.PatientLabel, req.StudyLabel, err = parsePatientStudy("study", study); err != nil {
					return err
				}
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetRouteHitsResponse, error) {
				return c.Routes.GetRouteHits(ctx, req)
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error {
				rows := make([][]string, 0, len(res.GetHits()))
				for _, h := range res.GetHits() {
					rows = append(rows, a.routeHitRow(h))
				}
				return output.Table(w, a.style(), []string{"VERSION", "PHASE", "RULE", "RECEPTIONS", "SERIES", "DROPPED", "SIZE", "OF STUDIES", "NOT JUDGED", "LAST"}, rows)
			})
		}),
	}
	versionFlag(cmd, &version, "the version to count; 0, the default, for every version")
	cmd.Flags().StringVar(&study, "study", "", "count only what the discard rules dropped of this study: PATIENT/STUDY")
	return cmd
}

// routeHitRow is the row of h in "route hits": counts the server withheld
// (counts_withheld) read "withheld", never 0.
func (a *app) routeHitRow(h *v1.RouteHit) []string {
	rule := h.GetRule()
	if rule == "" {
		rule = "(default)"
	}
	n := func(v int64) string { return output.Count(v, h.GetCountsWithheld()) }
	row := []string{strconv.Itoa(int(h.GetVersion())), phaseWord(h.GetPhase()), rule}
	if h.GetPhase() == v1.RulePhase_RULE_PHASE_DISCARD {
		size := output.Human(h.GetBytes())
		if h.GetCountsWithheld() {
			size = output.Withheld
		}
		row = append(row, "-", "-", n(h.GetFiles()), size, n(h.GetStudies()), n(h.GetUnjudgedFiles()))
	} else {
		row = append(row, n(h.GetReceptions()), n(h.GetSeries()), "-", "-", "-", "-")
	}
	return append(row, a.when(h.GetLastTime()))
}
