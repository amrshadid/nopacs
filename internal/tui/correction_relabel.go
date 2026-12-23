// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file builds the relabel steps. The server has no preview of a
// relabel, so the preview is made here: the label before and after, and what
// is under it, counted from the catalog. Nothing is relabeled until the
// confirmation.

// newRelabelForm asks which patient, study or series gets which new label,
// picked from the catalog (preset to a row's path when one is known); its
// answer is the before and after preview.
func newRelabelForm(c *ctx, tenant, target string) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Relabel data in " + clean(tenant),
		intro: []string{
			"The data is copied under the new label, then switched; nothing is lost, and undo stops a relabel still copying.",
			"A hold on the data follows it to the new label. The next screen shows the label before and after and what is under it; nothing is relabeled until you confirm it there.",
		},
		fields: []formField{
			targetField(tenant, target, levelSeries),
			{label: lblNewLabel, hint: "the label that replaces the last part of the target"},
			{label: lblReason, hint: lblWhyCorrected},
		},
		verb:  "preview",
		pop:   1,
		topic: topicCorrections,
	}
	f.cmdOf = func(f formScreen) string {
		return relabelCommand(tenant, f.valueOf(lblCorrTarget), f.valueOf(lblNewLabel))
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		t, err := parsePicked(f.valueOf(lblCorrTarget))
		if err != nil {
			return nil, err
		}
		if f.valueOf(lblNewLabel) == "" || f.valueOf(lblReason) == "" {
			return nil, fault.New(fault.Invalid, "give the new label and say why")
		}
		return previewRelabel(c, f.id, tenant, f.valueOf(lblCorrTarget), t, f.valueOf(lblNewLabel), f.valueOf(lblReason)), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(relabelPreviewMsg)
		if !ok {
			return nil, nil, false
		}
		return newRelabelPreview(c, m), nil, true
	}
	return f
}

// relabelCommand is the command that relabels what is picked, with
// placeholders for what is not picked or typed yet.
func relabelCommand(tenant, target, to string) string {
	if to == "" {
		to = "LABEL"
	}
	return "nopacs correction relabel " + clean(tenant) + " " + targetArgs(target) + " --label " + clean(to) + " --reason TEXT"
}

// relabelPreviewMsg is the before and after of a relabel, with what is under
// the target, counted from the catalog.
type relabelPreviewMsg struct {
	tenant, path, to, reason string
	target                   *v1.CorrectionTarget
	level                    string
	studies, instances       int64
	bytes                    int64
	// withheld says the catalog withheld the target's counts from the key
	// (counts_withheld), so they are no count.
	withheld bool
}

// afterPath is the path with its last label replaced by to.
func afterPath(path, to string) string {
	parts := strings.Split(path, "/")
	parts[len(parts)-1] = to
	return strings.Join(parts, "/")
}

// previewRelabel counts what is under the target in the catalog, the only
// facts a relabel has beforehand.
func previewRelabel(c *ctx, owner int, tenant, path string, t *v1.CorrectionTarget, to, reason string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		cv, err := holdCovers(ctx, cl, tenant,
			&v1.HoldTarget{PatientLabel: t.GetPatientLabel(), StudyLabel: t.GetStudyLabel(), SeriesLabel: t.GetSeriesLabel()})
		if err != nil {
			return failMsg{err}
		}
		return relabelPreviewMsg{tenant: tenant, path: path, to: to, reason: reason, target: t, level: cv.level, studies: cv.studies, instances: cv.instances, bytes: cv.bytes, withheld: cv.withheld}
	})
}

// newRelabelPreview shows a relabel's before and after; c goes on to the
// confirmation.
func newRelabelPreview(c *ctx, m relabelPreviewMsg) screen {
	d := detailScreen{base: base{c.newID()}, heading: "Relabel " + clean(m.path) + " as " + clean(m.to), ref: m, topic: topicCorrections, crumbText: "preview",
		cmd: relabelCommand(m.tenant, m.path, m.to),
		panels: func(c *ctx, ref any) []panelSpec {
			m, _ := ref.(relabelPreviewMsg)
			plan := planView{computedHere: true,
				sample: [][]string{{"BEFORE", "AFTER"}, {m.path, afterPath(m.path, m.to)}},
				notes:  []string{"the data is copied under the new label, then switched; undo stops a relabel still copying"}}
			plan.counts = []planCount{{"Studies", m.studies, ""}, {"Instances", m.instances, ""}}
			plan.bytes, plan.hasBytes = m.bytes, true
			if m.withheld {
				plan.counts, plan.hasBytes = nil, false
				plan.notes = append([]string{"what it changes is " + output.CountsWithheld}, plan.notes...)
			}
			return []panelSpec{
				rowsPanel(c, "The relabel", []pair{{"Level", m.level}, {"Reason", m.reason}}),
				{title: "What it would change", wide: true, lines: func(inner int) []string { return planLines(c.st, plan, inner) }},
			}
		}}
	d.actions = []action{{key: "c", help: "confirm", do: func(c *ctx, _ screen, _ any) tea.Cmd { return push(newRelabelConfirm(c, m), nil) }}}
	return d
}

// newRelabelConfirm asks for the target to be typed again, then relabels.
func newRelabelConfirm(c *ctx, m relabelPreviewMsg) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Relabel " + clean(m.path),
		intro: []string{
			"This relabels " + clean(m.path) + " as " + clean(afterPath(m.path, m.to)) + ": " + relabelCopied(m) + " copied, then switched.",
		},
		fields:   []formField{{label: lblTypeTarget, hint: m.path}},
		want:     m.path,
		confirms: true,
		verb:     "relabel",
		pop:      2,
		topic:    topicCorrections,
		cmd:      relabelCommand(m.tenant, m.path, m.to),
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		return relabelData(c, f.id, m.tenant, m.target, m.to, m.reason), nil
	}
	return f
}

// relabelCopied words what a relabel copies: its instances, counted, or
// "its instances" when the catalog withheld the count from the key.
func relabelCopied(m relabelPreviewMsg) string {
	if m.withheld {
		return "its instances are"
	}
	return num(m.instances) + " instances are"
}
