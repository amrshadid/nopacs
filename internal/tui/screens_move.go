// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
)

// labelOf returns text as a patient's or a study's label, or why it is not
// one; the server judges the labels again.
func labelOf(text, what string) (string, error) {
	if err := label.Check(text); err != nil {
		return "", fault.New(fault.Invalid, fmt.Sprintf("%s %q is not a label: %s", what, clean(text), fault.Message(err)))
	}
	return text, nil
}

// The labels of the move and merge forms' fields.
const (
	lblMoveStudy    = "Study"
	lblToPatient    = "To patient"
	lblMergePatient = "Patient"
	lblIntoPatient  = "Into patient"
	lblRewrite      = "Rewrite identity"
)

// moveCommand is the command that moves a study under another patient,
// previewing it or, with confirmed, making the move.
func moveCommand(tenant, study, to string, rewrite, confirmed bool) string {
	if study == "" {
		study = "PATIENT/STUDY"
	}
	if to == "" {
		to = "PATIENT"
	}
	cmd := "nopacs correction move " + clean(tenant) + " " + clean(study) + " --to " + clean(to) + " --reason TEXT"
	if rewrite {
		cmd += " --rewrite-identity"
	}
	if confirmed {
		return cmd
	}
	return cmd + " --preview"
}

// mergeCommand is the command that merges a patient into another.
func mergeCommand(tenant, from, into string, rewrite, confirmed bool) string {
	if from == "" {
		from = "PATIENT"
	}
	if into == "" {
		into = "PATIENT"
	}
	cmd := "nopacs correction merge " + clean(tenant) + " " + clean(from) + " --into " + clean(into) + " --reason TEXT"
	if rewrite {
		cmd += " --rewrite-identity"
	}
	if confirmed {
		return cmd
	}
	return cmd + " --preview"
}

// askCommand is the command of a move's or a merge's ask.
func askCommand(a moveAsk, confirmed bool) string {
	if a.merge {
		return mergeCommand(a.tenant, a.what, a.to, a.rewrite, confirmed)
	}
	return moveCommand(a.tenant, a.what, a.to, a.rewrite, confirmed)
}

// newMoveForm asks which study goes under which patient, and why. Its answer
// is the preview of the move, which says what moves and what refuses it.
func newMoveForm(c *ctx, tenant, study string) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Move a study in " + clean(tenant),
		intro: []string{
			"The study, with its series, is filed under another patient the tenant holds: a study filed under the wrong patient.",
			"Every object is copied to its key under the other patient and checked; the study switches at once and the old objects stay until the correction is purged. Undo files it back until then.",
			"Refused: a study label the other patient holds, a hold, a correction not ended, a reception in progress, a patient's last study (merge it) and a masked key.",
		},
		fields: []formField{
			catalogField(lblMoveStudy, "the study that moves: enter walks the catalog", catalogSpec{tenant: tenant, shallowest: levelStudy, deepest: levelStudy}, study),
			catalogField(lblToPatient, "the patient the study goes under", catalogSpec{tenant: tenant, shallowest: levelPatient, deepest: levelPatient}, ""),
			{label: lblReason, hint: lblWhyCorrected},
			{label: lblRewrite, choices: []string{"no", "yes"}, hint: "yes: give the moved instances the other patient's archived Patient ID and issuer"},
		},
		verb:    "preview",
		pop:     1,
		refusal: true,
		topic:   topicCorrections,
	}
	f.cmdOf = func(f formScreen) string {
		return moveCommand(tenant, f.valueOf(lblMoveStudy), f.valueOf(lblToPatient), f.valueOf(lblRewrite) == "yes", false)
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		parts := strings.Split(f.valueOf(lblMoveStudy), "/")
		if len(parts) != 2 {
			return nil, fault.New(fault.Invalid, "a study is patient/study")
		}
		for _, p := range parts {
			if _, err := labelOf(p, "the label"); err != nil {
				return nil, err
			}
		}
		to, err := labelOf(f.valueOf(lblToPatient), "the patient")
		if err != nil {
			return nil, err
		}
		if f.valueOf(lblReason) == "" {
			return nil, fault.New(fault.Invalid, "say why the study is moved")
		}
		return previewMove(c, f.id, moveAsk{tenant: tenant, what: f.valueOf(lblMoveStudy), to: to, reason: f.valueOf(lblReason), rewrite: f.valueOf(lblRewrite) == "yes"}), nil
	}
	f.result = moveResultHandler
	return f
}

// newMergeForm asks which patient merges into which, and why. Its answer is
// the preview of the merge.
func newMergeForm(c *ctx, tenant, patient string) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Merge a patient in " + clean(tenant),
		intro: []string{
			"A whole patient is merged into another the tenant holds: one patient archived under two patients. Every study moves as a move moves one, in one correction.",
			"The emptied patient is hidden and its label is held for arrivals until the merge is purged; undo makes it again with every study until then.",
			"Refused as a move is: a study label the other patient holds, a hold, a correction not ended, a reception in progress and a masked key.",
		},
		fields: []formField{
			catalogField(lblMergePatient, "the patient that is merged: enter walks the catalog", catalogSpec{tenant: tenant, shallowest: levelPatient, deepest: levelPatient}, patient),
			catalogField(lblIntoPatient, "the patient it merges into", catalogSpec{tenant: tenant, shallowest: levelPatient, deepest: levelPatient}, ""),
			{label: lblReason, hint: lblWhyCorrected},
			{label: lblRewrite, choices: []string{"no", "yes"}, hint: "yes: give the moved instances the other patient's archived Patient ID and issuer"},
		},
		verb:    "preview",
		pop:     1,
		refusal: true,
		topic:   topicCorrections,
	}
	f.cmdOf = func(f formScreen) string {
		return mergeCommand(tenant, f.valueOf(lblMergePatient), f.valueOf(lblIntoPatient), f.valueOf(lblRewrite) == "yes", false)
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		from, err := labelOf(f.valueOf(lblMergePatient), "the patient")
		if err != nil {
			return nil, err
		}
		into, err := labelOf(f.valueOf(lblIntoPatient), "the patient")
		if err != nil {
			return nil, err
		}
		if f.valueOf(lblReason) == "" {
			return nil, fault.New(fault.Invalid, "say why the patient is merged")
		}
		return previewMove(c, f.id, moveAsk{tenant: tenant, what: from, to: into, reason: f.valueOf(lblReason), rewrite: f.valueOf(lblRewrite) == "yes", merge: true}), nil
	}
	f.result = moveResultHandler
	return f
}

// moveResultHandler takes the preview a move's or a merge's form asked for.
func moveResultHandler(c *ctx, _ formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
	m, ok := msg.(movePreviewMsg)
	if !ok {
		return nil, nil, false
	}
	return newMovePreview(c, m), nil, true
}

// newMovePreview shows what a move or a merge would do, with the key that goes
// on to the confirmation.
func newMovePreview(c *ctx, m movePreviewMsg) screen {
	word := "Move"
	if m.ask.merge {
		word = "Merge"
	}
	d := detailScreen{base: base{c.newID()}, heading: word + " " + clean(m.ask.what) + " under " + clean(m.ask.to), ref: m, panels: movePreviewPanels, topic: topicCorrections, cmd: askCommand(m.ask, false)}
	d.actions = []action{{key: "c", help: "confirm", do: func(c *ctx, _ screen, _ any) tea.Cmd {
		if m.prev.GetConfirm() == "" {
			return nil
		}
		return push(newMoveConfirm(c, m), nil)
	}}}
	return d
}

// newMoveConfirm asks for what moves to be typed again, then makes the move or
// the merge with the preview's token and shows the correction it made, with the
// state of its identity rewrite.
func newMoveConfirm(c *ctx, m movePreviewMsg) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Move " + clean(m.ask.what) + " under " + clean(m.ask.to),
		intro: []string{
			"This files " + itoa(m.prev.GetCounts().GetInstances()) + " instances under " + clean(m.ask.to) + ". The copies are made in the background; the old objects stay until the purge.",
			"If anything changed since the preview, the server refuses and you preview again.",
		},
		fields:   []formField{{label: "Type the name", hint: m.ask.what}},
		want:     m.ask.what,
		confirms: true,
		verb:     "move",
		pop:      2,
		refusal:  true,
		topic:    topicCorrections,
		cmd:      askCommand(m.ask, true),
	}
	if m.ask.merge {
		f.heading = "Merge " + clean(m.ask.what) + " into " + clean(m.ask.to)
		f.verb = "merge"
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) { return makeMove(c, f.id, m.ask, m.prev.GetConfirm()), nil }
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		done, ok := msg.(moveDoneMsg)
		if !ok {
			return nil, nil, false
		}
		d := detailScreen{base: base{c.newID()}, heading: "Correction " + clean(done.cor.GetId()), ref: moveResult{cor: done.cor, rewrite: done.ask.rewrite}, panels: moveResultPanels, topic: topicCorrections,
			cmd: "nopacs correction show " + clean(done.ask.tenant) + " " + clean(done.cor.GetId())}
		note := correctionWord(done.cor.GetKind().String(), correctionKindPrefix) + " " + done.cor.GetId() + " is " + correctionWord(done.cor.GetState().String(), correctionStatePrefix)
		return f, backThen(f.pop, note, push(d, nil)), true
	}
	return f
}
