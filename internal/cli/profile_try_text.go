// SPDX-License-Identifier: Apache-2.0

// What a trial run's answer looks like: its elements, verdicts and pixels,
// with no value shown unless asked.

package cli

import (
	"fmt"
	"io"
	"strconv"
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// ruleText names the rule an element was decided by: its name or its
// position, with its base; "default" when no rule decided.
func ruleText(rule int32, name, origin string) string { return output.RuleText(rule, name, origin) }

// trialRow is one element of a trial's table: with showValues its values
// before and after; without, its VR, the lengths of its values and whether
// it changed, and no value, since what this command prints may leave the
// site (an AI agent sends it to its vendor).
func trialRow(e *v1.TrialElement, held, showValues bool) []string {
	rule := ruleText(e.GetRule(), e.GetRuleName(), e.GetOrigin())
	if !showValues {
		length := strconv.Itoa(int(e.GetBeforeLength())) + " -> "
		switch {
		case held:
			length += "-"
		case !e.GetPresentAfter():
			length += "(absent)"
		default:
			length += strconv.Itoa(int(e.GetAfterLength()))
		}
		changed := "no"
		if e.GetChanged() {
			changed = "yes"
		}
		return []string{e.GetPath(), output.Dash(e.GetKeyword()), output.Dash(e.GetVr()), e.GetAction(), length, changed, rule}
	}
	after := output.Clean(e.GetAfter())
	if !e.GetPresentAfter() {
		after = "(absent)"
	}
	if held {
		after = "-"
	}
	return []string{e.GetPath(), output.Dash(e.GetKeyword()), e.GetAction(), output.Dash(output.Clean(e.GetBefore())), output.Dash(after), rule}
}

// trialText writes a trial run for a person: per file its verdict, then a
// table of its elements, then the summary.
func (a *app) trialText(w io.Writer, res *v1.TryProfileResponse, changedOnly, showValues bool) error {
	head := []output.Pair{{Label: "Checksum", Value: res.GetChecksum()}}
	if v := res.GetVersion(); v != nil {
		head = append([]output.Pair{{Label: "Profile", Value: v.GetName() + "@" + strconv.Itoa(int(v.GetVersion()))}}, head...)
	} else {
		head = append([]output.Pair{{Label: "Profile", Value: "unsaved document"}}, head...)
	}
	if r := res.GetReceptionRefusal(); r != "" {
		head = append(head, output.Pair{Label: "A receiver refuses it", Value: output.Clean(r)})
	}
	if err := output.Details(w, a.style(), head); err != nil {
		return err
	}
	for _, r := range res.GetResults() {
		name := output.Clean(r.GetName())
		if r.GetQuarantineRecord() != "" {
			name = "record " + r.GetQuarantineRecord()
		}
		verdict := "passed"
		if r.GetDeidentificationOnly() {
			verdict += " (de-identification only: no receiver's checks ran)"
		} else if r.GetReceiver() != "" {
			verdict += " at receiver " + r.GetReceiver()
		}
		if r.GetVerdict() == v1.TrialVerdict_TRIAL_VERDICT_UNDECIDED {
			verdict = "undecided: depends on a lookup table the trial does not read"
		}
		if r.GetVerdict() == v1.TrialVerdict_TRIAL_VERDICT_HELD {
			verdict = holdText(r)
		}
		_, _ = fmt.Fprintf(w, "\n%s: %s\n", a.style().Bold(name), verdict)
		rows := [][]string{}
		held := r.GetVerdict() == v1.TrialVerdict_TRIAL_VERDICT_HELD
		for _, e := range r.GetElements() {
			if changedOnly && !e.GetChanged() {
				continue
			}
			rows = append(rows, trialRow(e, held, showValues))
		}
		if len(rows) > 0 {
			head := []string{"PATH", "KEYWORD", "VR", "ACTION", "LENGTH", "CHANGED", "RULE"}
			if showValues {
				head = []string{"PATH", "KEYWORD", "ACTION", "BEFORE", "AFTER", "RULE"}
			}
			if err := output.Table(w, a.style(), head, rows); err != nil {
				return err
			}
		}
		if n := r.GetElementsOmitted(); n > 0 {
			_, _ = fmt.Fprintf(w, "(%d more elements not shown; the answer is bounded)\n", n)
		}
		if n := r.GetLookupsUnassigned(); n > 0 {
			_, _ = fmt.Fprintf(w, "(%d lookup(s) UNASSIGNED: a receiver would assign the table's next code)\n", n)
		}
		if p := r.GetPixels(); p != nil {
			_, _ = fmt.Fprintln(w, pixelsText(p))
		}
	}
	s := res.GetSummary()
	_, _ = fmt.Fprintf(w, "\n%d file(s): %d passed, %d held, %d undecided\n", s.GetFiles(), s.GetPassed(), s.GetHeld(), s.GetUndecided())
	for _, c := range s.GetByReason() {
		_, _ = fmt.Fprintf(w, "  held %s: %d\n", c.GetKey(), c.GetCount())
	}
	_, _ = fmt.Fprintln(w, "Keyed values (remapped UIDs, hashes, shifted dates, codes) come from keys made for this trial, never the archive's.")
	return nil
}

// holdText words why a tried file is held: the reason, cause, place and
// rule, never a value.
func holdText(r *v1.TrialResult) string {
	text := "held: " + r.GetReason() + " (" + r.GetCause()
	if r.GetPath() != "" {
		text += " at " + r.GetPath()
	}
	if r.GetRule() != "" {
		text += ", rule " + r.GetRule()
	}
	return text + ")"
}

// pixelsText words the work on a tried file's pixels: the frame's size,
// whether it is at risk of burned-in text, the rule and what it does, the
// template it matched, the rectangles filled and the embedded overlays
// cleared; never a value of the file.
func pixelsText(p *v1.TrialPixels) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Pixels: %dx%d (rows x columns), %d frame(s)", p.GetRows(), p.GetColumns(), p.GetFrames())
	if p.GetAtRisk() {
		b.WriteString(", at risk of burned-in text (" + output.Clean(p.GetRiskCause()) + ")")
	}
	if p.GetRule() != "" {
		b.WriteString("; rule " + output.Clean(p.GetRule()) + " " + output.Clean(p.GetAction()))
	}
	if t := p.GetTemplate(); t != nil {
		class := "any class"
		if t.GetSopClass() != "" {
			class = t.GetSopClass()
		}
		fmt.Fprintf(&b, "; template %s / %s %dx%d (%s)", output.Clean(t.GetManufacturer()), output.Clean(t.GetModel()), t.GetRows(), t.GetColumns(), class)
	}
	if len(p.GetRegions()) > 0 {
		b.WriteString("; filled " + rectsText(p.GetRegions()))
	}
	if o := p.GetOverlaysCleared(); len(o) > 0 {
		parts := make([]string, 0, len(o))
		for _, c := range o {
			parts = append(parts, output.Clean(c.GetGroup())+" at bit "+strconv.Itoa(int(c.GetBit())))
		}
		b.WriteString("; overlays cleared " + strings.Join(parts, ", "))
	}
	return b.String()
}

// hideAnswered hides the values of a server's answer unless they were asked
// for, keeping the lengths the server gave. A value the server did answer, when
// it should not have, gives its own length first. The lengths are never taken
// from values already hidden: trial.HideValues does that for results that still
// hold them, and run on a server's answer it set every length to 0.
func hideAnswered(results []*v1.TrialResult, show bool) {
	for _, r := range results {
		for _, el := range r.GetElements() {
			if el.GetBefore() != "" || el.GetAfter() != "" {
				el.BeforeLength = int32(len(el.GetBefore())) // #nosec G115 -- a value is far below 2 GiB.
				el.AfterLength = int32(len(el.GetAfter()))   // #nosec G115 -- as above.
			}
			if !show {
				el.Before, el.After = "", ""
			}
		}
	}
}
