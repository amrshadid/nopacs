// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"time"
)

// stepOutcome is how one step of a test ended.
type stepOutcome int

// The ways a step of a test ends.
const (
	stepPassed stepOutcome = iota + 1
	stepFailed
	stepSkipped
)

// word is the outcome as the steps panel says it; its tone colors the dot.
func (o stepOutcome) word() string {
	switch o {
	case stepPassed:
		return "passed"
	case stepFailed:
		return "failed"
	case stepSkipped:
		return "skipped"
	}
	return "unknown"
}

// trialStep is one step of a test the server ran on a thing not yet saved
// (validate_only): what it did, how it ended, the server's own phrase for it
// and how long it took.
type trialStep struct {
	name    string
	outcome stepOutcome
	phrase  string
	took    time.Duration
}

// trialResult is a whole test: its steps in order and the warnings the server
// added, which do not fail it.
type trialResult struct {
	steps    []trialStep
	warnings []string
}

// failed is the first step that failed, when one did.
func (r trialResult) failed() (trialStep, bool) {
	for _, s := range r.steps {
		if s.outcome == stepFailed {
			return s, true
		}
	}
	return trialStep{}, false
}

// passed says no step failed.
func (r trialResult) passed() bool {
	_, bad := r.failed()
	return !bad
}

// stepsLines draws a test's steps within w cells: each with its dot and
// outcome word (the word is always there, so the color is never the only
// signal), its name, the server's phrase and the time it took, then the
// warnings under a heading.
func stepsLines(st styler, r trialResult, w int) []string {
	w = max(w, 20)
	nameW := 0
	for _, s := range r.steps {
		nameW = max(nameW, width(clean(s.name)))
	}
	nameW = min(nameW, w/3)
	var lines []string
	for _, s := range r.steps {
		word := s.outcome.word()
		_, tone := wordTone(word)
		head := st.paint(tone, dotGlyph(tone)+" "+padRight(word, len("skipped"))) + "  " + padRight(trunc(clean(s.name), nameW), nameW) + "  "
		text := clean(s.phrase)
		if s.took > 0 {
			if text != "" {
				text += ", "
			}
			text += s.took.Round(time.Millisecond).String()
		}
		lines = append(lines, hangLines(head, text, w)...)
	}
	if len(r.steps) == 0 {
		lines = append(lines, st.faint("the server named no steps"))
	}
	if len(r.warnings) > 0 {
		lines = append(lines, "", st.bold("Warnings"))
		for _, wn := range r.warnings {
			lines = append(lines, hangLines(st.warn("! "), clean(wn), w)...)
		}
	}
	return lines
}

// stepChoice is one choice of the arrow list under a test's steps: its words
// and a short line saying what it does.
type stepChoice struct {
	label, what string
}

// choiceLines draws an arrow list within w cells, the cursor's item between
// "> " and in bold, each item's line of what it does beside it, faint.
func choiceLines(st styler, items []stepChoice, cursor, w int) []string {
	labelW := 0
	for _, it := range items {
		labelW = max(labelW, width(it.label))
	}
	out := make([]string, 0, len(items))
	for i, it := range items {
		prefix := "  "
		if i == cursor {
			prefix = "> "
		}
		line := prefix + padRight(it.label, labelW)
		if i == cursor {
			line = st.bold(line)
		}
		if rest := w - width(prefix) - labelW - 2; it.what != "" && rest > 4 {
			line += "  " + st.faint(trunc(it.what, rest))
		}
		out = append(out, line)
	}
	return out
}
