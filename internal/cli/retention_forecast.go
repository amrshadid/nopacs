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
		"and the first sessions whose due time it moves; save nothing")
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
// held back by the notice, by month, and the first sessions it moves, each
// beside the same as the rules stand.
func (a *app) rulePreviewText(w io.Writer, p *v1.RetentionRulePreview) error {
	count := func(n, b int64) string { return strconv.FormatInt(n, 10) + " (" + output.Bytes(b) + ")" }
	held := "none"
	if p.GetSessionsHeldBack() > 0 {
		held = strconv.FormatInt(p.GetSessionsHeldBack(), 10) + " session(s), until " + a.when(p.GetNoticeUntil())
	}
	if err := output.Details(w, a.style(), []output.Pair{
		{Label: "Due now after the change", Value: count(p.GetSessionsDueNow(), p.GetBytesDueNow())},
		{Label: "Due now as the rules stand", Value: count(p.GetSessionsDueNowBefore(), p.GetBytesDueNowBefore())},
		{Label: "Held back by the notice", Value: held},
		{Label: "Sessions whose due time moves", Value: strconv.FormatInt(p.GetSessionsChanged(), 10)},
	}); err != nil {
		return err
	}
	rows := make([][]string, 0, len(p.GetMonths()))
	for _, m := range p.GetMonths() {
		rows = append(rows, []string{m.GetEndTime().AsTime().Add(-time.Nanosecond).UTC().Format("2006-01"), count(m.GetSessions(), m.GetBytes()),
			count(m.GetSessionsBefore(), m.GetBytesBefore())})
	}
	if _, err := fmt.Fprintln(w, "\nComing due by month (UTC):"); err != nil {
		return err
	}
	if err := output.Table(w, a.style(), []string{"MONTH", "AFTER THE CHANGE", "AS THE RULES STAND"}, rows); err != nil {
		return err
	}
	if len(p.GetSessions()) == 0 {
		return nil
	}
	moved := make([][]string, 0, len(p.GetSessions()))
	for _, s := range p.GetSessions() {
		note := ""
		if s.GetHeld() {
			note = "held"
		}
		moved = append(moved, []string{output.Clean(s.GetSubjectLabel()) + "/" + output.Clean(s.GetSessionLabel()), a.whenOr(s.GetDueTimeBefore(), "never"),
			a.whenOr(s.GetDueTime(), "never"), output.Dash(output.Clean(s.GetRule())), output.Human(s.GetBytes()), output.Dash(note)})
	}
	if _, err := fmt.Fprintf(w, "\nThe first %d session(s) whose due time moves:\n", len(moved)); err != nil {
		return err
	}
	return output.Table(w, a.style(), []string{"SESSION", "DUE NOW", "DUE AFTER", "RULE", "SIZE", "NOTE"}, moved)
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

// parseChosenSessions reads "retention dispose --session": each a session's
// stable id, or SUBJECT/SESSION by labels.
func parseChosenSessions(values []string) ([]*v1.ChosenSession, error) {
	out := make([]*v1.ChosenSession, 0, len(values))
	for _, v := range values {
		subject, session, labels := strings.Cut(v, "/")
		switch {
		case labels && subject != "" && session != "" && !strings.Contains(session, "/"):
			out = append(out, &v1.ChosenSession{SubjectLabel: subject, SessionLabel: session})
		case !labels && v != "":
			out = append(out, &v1.ChosenSession{Id: v})
		default:
			return nil, fault.New(fault.Invalid, fmt.Sprintf("--session %q is not SUBJECT/SESSION or a session's id", output.Clean(v)))
		}
	}
	return out, nil
}
