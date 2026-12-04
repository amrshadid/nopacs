// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// addRuleTestOnly registers --test-only on a change of retention rules,
// which asks the server what the change would make due and saves nothing.
func addRuleTestOnly(cmd *cobra.Command, b *bool) {
	cmd.Flags().BoolVar(b, "test-only", false, "check the change and show what it would make due now and over the next 12 months, by month, "+
		"and the first studies whose due time it moves; save nothing")
}

// rulePreviewOut prints the answer of a change of rules asked with
// --test-only: the rule as it would stand and what the change would make
// due, then the command that makes the change.
func (a *app) rulePreviewOut(res proto.Message, rule *v1.RetentionRule, p *v1.RetentionRulePreview, what, again string) error {
	return messageOut(a, res, func(w io.Writer) error {
		if _, err := fmt.Fprintf(w, "test only: %s was checked, and nothing was saved\n", what); err != nil {
			return err
		}
		if rule != nil {
			if err := output.Details(w, a.style(), a.ruleDetails(rule)); err != nil {
				return err
			}
			if _, err := fmt.Fprintln(w); err != nil {
				return err
			}
		}
		if err := a.rulePreviewText(w, p); err != nil {
			return err
		}
		_, err := fmt.Fprintf(w, "\nto make the change: %s\n", again)
		return err
	})
}

// rulePreviewText writes what a change of rules would make due: due now,
// held back by the notice, by month, and the first studies it moves, each
// beside the same as the rules stand.
func (a *app) rulePreviewText(w io.Writer, p *v1.RetentionRulePreview) error {
	count := func(n, b int64) string { return strconv.FormatInt(n, 10) + " (" + output.Bytes(b) + ")" }
	held := "none"
	if p.GetStudiesHeldBack() > 0 {
		held = strconv.FormatInt(p.GetStudiesHeldBack(), 10) + " studies, until " + a.when(p.GetNoticeUntil())
	}
	if err := output.Details(w, a.style(), []output.Pair{
		{Label: "Due now after the change", Value: count(p.GetStudiesDueNow(), p.GetBytesDueNow())},
		{Label: "Due now as the rules stand", Value: count(p.GetStudiesDueNowBefore(), p.GetBytesDueNowBefore())},
		{Label: "Held back by the notice", Value: held},
		{Label: "Studies whose due time moves", Value: strconv.FormatInt(p.GetStudiesChanged(), 10)},
	}); err != nil {
		return err
	}
	rows := make([][]string, 0, len(p.GetMonths()))
	for _, m := range p.GetMonths() {
		rows = append(rows, []string{m.GetEndTime().AsTime().Add(-time.Nanosecond).UTC().Format("2006-01"), count(m.GetStudies(), m.GetBytes()),
			count(m.GetStudiesBefore(), m.GetBytesBefore())})
	}
	if _, err := fmt.Fprintln(w, "\nComing due by month (UTC):"); err != nil {
		return err
	}
	if err := output.Table(w, a.style(), []string{"MONTH", "AFTER THE CHANGE", "AS THE RULES STAND"}, rows); err != nil {
		return err
	}
	if len(p.GetStudies()) == 0 {
		return nil
	}
	moved := make([][]string, 0, len(p.GetStudies()))
	for _, s := range p.GetStudies() {
		note := ""
		if s.GetHeld() {
			note = "held"
		}
		moved = append(moved, []string{output.Clean(s.GetPatientLabel()) + "/" + output.Clean(s.GetStudyLabel()), a.whenOr(s.GetDueTimeBefore(), "never"),
			a.whenOr(s.GetDueTime(), "never"), output.Dash(output.Clean(s.GetRule())), output.Human(s.GetBytes()), output.Dash(note)})
	}
	if _, err := fmt.Fprintf(w, "\nThe first %d studies whose due time moves:\n", len(moved)); err != nil {
		return err
	}
	return output.Table(w, a.style(), []string{"STUDY", "DUE NOW", "DUE AFTER", "RULE", "SIZE", "NOTE"}, moved)
}

// parseDueBefore reads "retention due --before": a span from now (90d, 1y,
// 1y30d, as a rule's periods are written), a date (2027-01-01, its first
// instant in UTC) or a time with its offset (RFC 3339).
func parseDueBefore(s string, now time.Time) (*timestamppb.Timestamp, error) {
	s = strings.TrimSpace(s)
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return timestamppb.New(t), nil
	}
	if t, err := time.Parse(time.DateOnly, s); err == nil {
		return timestamppb.New(t), nil
	}
	if p, err := output.ParseRetentionPeriod(s); err == nil {
		return timestamppb.New(now.UTC().AddDate(int(p.GetYears()), 0, int(p.GetDays()))), nil
	}
	return nil, fault.New(fault.Invalid, fmt.Sprintf("--before %q is not a span from now (90d, 1y), a date (2027-01-01) or a time with its offset",
		output.Clean(s)))
}

// parseChosenStudies reads "retention dispose --study": each a study's
// stable id, or PATIENT/STUDY by labels.
func parseChosenStudies(values []string) ([]*v1.ChosenStudy, error) {
	out := make([]*v1.ChosenStudy, 0, len(values))
	for _, v := range values {
		patient, study, labels := strings.Cut(v, "/")
		switch {
		case labels && patient != "" && study != "" && !strings.Contains(study, "/"):
			out = append(out, &v1.ChosenStudy{PatientLabel: patient, StudyLabel: study})
		case !labels && v != "":
			out = append(out, &v1.ChosenStudy{Id: v})
		default:
			return nil, fault.New(fault.Invalid, fmt.Sprintf("--study %q is not PATIENT/STUDY or a study's id", output.Clean(v)))
		}
	}
	return out, nil
}
