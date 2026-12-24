// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/fault"
)

// Every name of a rejection's title, state and target outcome starts with
// one of these.
const (
	rejectionTitlePrefix   = "REJECTION_TITLE_"
	rejectionStatePrefix   = "REJECTION_STATE_"
	rejectionOutcomePrefix = "REJECTION_OUTCOME_"
)

// rejectionCounts writes a rejection's targets by outcome.
func rejectionCounts(r *v1.Rejection) string {
	parts := make([]string, 0, len(r.GetCounts()))
	for _, n := range r.GetCounts() {
		parts = append(parts, correctionWord(n.GetOutcome().String(), rejectionOutcomePrefix)+" "+num(n.GetCount()))
	}
	return strings.Join(parts, ", ")
}

// rejectionsPage asks for one page of a tenant's rejection notes, newest
// first.
func rejectionsPage(c *ctx, owner, gen int, token, tenant string) tea.Cmd {
	cl, loc := c.client, c.loc
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "rejection list", func(ctx context.Context) (*v1.ListRejectionsResponse, error) {
			return cl.Rejections.ListRejections(ctx, &v1.ListRejectionsRequest{Tenant: tenant, PageSize: pageSize, PageToken: token})
		})
		return answer(res, err, func(r *v1.ListRejectionsResponse) tea.Msg {
			rows := make([]row, 0, len(r.GetRejections()))
			for _, rj := range r.GetRejections() {
				rows = append(rows, row{cells: []string{rj.GetId(), correctionWord(rj.GetTitle().String(), rejectionTitlePrefix),
					correctionWord(rj.GetState().String(), rejectionStatePrefix), rj.GetReceiver(), rejectionCounts(rj),
					listDate(rj.GetReceived(), loc, "-")}, ref: rj})
			}
			return pageMsg{gen: gen, rows: rows, next: r.GetNextPageToken()}
		})
	})
}

// newRejectionList makes the list of a tenant's rejection notes.
func newRejectionList(c *ctx, tenant string) (screen, tea.Cmd) {
	l := newList(c, topicCorrections, "Rejection notes of "+clean(tenant),
		[]column{{"ID", 8, 26}, {"TITLE", 5, 24}, {"STATE", 5, 10}, {"RECEIVER", 8, 20}, {"TARGETS", 7, 40}, {"RECEIVED", 8, 10}},
		"no rejection note yet: a receiver applies them only from the callers its rejection policy lists")
	l.crumbText = "rejections"
	l.cmd = "nopacs rejection list " + clean(tenant)
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd {
		return rejectionsPage(c, l.id, l.gen, token, tenant)
	}
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		rj, _ := r.ref.(*v1.Rejection)
		s, cmd := newRejectionDetail(c, tenant, rj)
		return push(s, cmd)
	}
	if c.acc.onTenant(tenant, v1.Role_ROLE_WRITER) {
		l.actions = []action{{key: "u", help: "undo", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			rj, _ := ref.(*v1.Rejection)
			return push(newRejectionUndoForm(c, tenant, rj.GetId()), nil)
		}}}
	}
	return l.start(c)
}

// rejectionShown is what the screen of one rejection holds: the rejection
// and the first page of its targets.
type rejectionShown struct {
	r       *v1.Rejection
	targets []*v1.RejectionTarget
}

// newRejectionDetail makes the screen of one rejection note and reads it
// with the first page of its targets.
func newRejectionDetail(c *ctx, tenant string, rj *v1.Rejection) (screen, tea.Cmd) {
	d := detailScreen{base: base{c.newID()}, heading: "Rejection " + clean(rj.GetId()), ref: rejectionShown{r: rj}, topic: topicCorrections,
		cmd:    "nopacs rejection show " + clean(tenant) + " " + clean(rj.GetId()),
		panels: rejectionPanels}
	d.refetch = func(c *ctx, id int, ref any) tea.Cmd {
		s, _ := ref.(rejectionShown)
		return getRejection(c, id, tenant, s.r.GetId())
	}
	d.actions = allowed(c, tenant, []action{{key: "u", help: "undo", need: v1.Role_ROLE_WRITER, group: "Change", do: func(c *ctx, _ screen, ref any) tea.Cmd {
		s, _ := ref.(rejectionShown)
		return push(newRejectionUndoForm(c, tenant, s.r.GetId()), nil)
	}}})
	d.loading = true
	return d, d.refetch(c, d.id, d.ref)
}

// getRejection reads one rejection note and the first page of its targets.
func getRejection(c *ctx, owner int, tenant, id string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "rejection show", func(ctx context.Context) (*v1.GetRejectionResponse, error) {
			return cl.Rejections.GetRejection(ctx, &v1.GetRejectionRequest{Tenant: tenant, Id: id})
		})
		return answer(res, err, func(r *v1.GetRejectionResponse) tea.Msg {
			return detailMsg{ref: rejectionShown{r: r.GetRejection(), targets: r.GetTargets()}}
		})
	})
}

// rejectionPanels draws a rejection note: what it is, who sent it, and what
// it did to each instance it names, with the correction that hid it.
func rejectionPanels(c *ctx, ref any) []panelSpec {
	s, _ := ref.(rejectionShown)
	r := s.r
	caller := r.GetCallerAeTitle()
	if r.GetCallerKeyId() != "" {
		caller = "key " + r.GetCallerKeyId()
	}
	what := []pair{
		{"Title", correctionWord(r.GetTitle().String(), rejectionTitlePrefix)},
		{"State", correctionWord(r.GetState().String(), rejectionStatePrefix)},
		{"Why", r.GetIgnoredReason()},
		{"Targets", rejectionCounts(r)},
		{"Corrections", strings.Join(r.GetCorrectionIds(), ", ")},
	}
	cert := ""
	if r.GetCallerCertificateSha256() != "" {
		cert = "sha256:" + r.GetCallerCertificateSha256()
	}
	from := []pair{
		{"Receiver", r.GetReceiver()}, {"Caller", caller}, {"Address", r.GetCallerAddress()}, {"Certificate", cert},
		{"Note", r.GetNoteInstanceUid()},
		{"Received", whenText(c, r.GetReceived())}, {"Changed", whenText(c, r.GetChanged())},
	}
	targets := make([]pair, 0, len(s.targets))
	for _, t := range s.targets {
		where := strings.Join(nonEmptyWords(t.GetPatientLabel(), t.GetStudyLabel(), t.GetSeriesLabel()), "/")
		v := correctionWord(t.GetOutcome().String(), rejectionOutcomePrefix)
		if where != "" {
			v += " in " + where
		}
		if t.GetCorrectionId() != "" {
			v += ", correction " + t.GetCorrectionId()
		}
		targets = append(targets, pair{t.GetLevel() + " " + t.GetUid(), v})
	}
	p := rowsPanel(c, "What it named", targets)
	p.wide = true
	return []panelSpec{rowsPanel(c, "The note", what), rowsPanel(c, "Where it came from", from), p}
}

// rejectionGroup says, on a correction a rejection note made, which note
// made it and that its deletes are undone together; "" for any other.
func rejectionGroup(id string) string {
	if id == "" {
		return ""
	}
	return id + ": made by a rejection note with the other deletes it lists; nopacs rejection undo undoes them together"
}

// nonEmptyWords returns the words given that are not empty, in order.
func nonEmptyWords(words ...string) []string {
	out := make([]string, 0, len(words))
	for _, w := range words {
		if w != "" {
			out = append(out, w)
		}
	}
	return out
}

// newRejectionUndoForm asks for the rejection's id typed and a reason
// before every delete the note made is undone.
func newRejectionUndoForm(c *ctx, tenant, id string) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Undo rejection " + clean(id),
		intro: []string{
			"Every delete the rejection note made shows its data again, as it was, and the note reads undone.",
			"A note whose deletes have started to purge cannot be undone.",
		},
		fields:   []formField{{label: lblTypeID, hint: id}, {label: lblReason, hint: lblWhyCorrected}},
		want:     id,
		confirms: true,
		verb:     "undo",
		pop:      1,
		topic:    topicCorrections,
		cmd:      "nopacs rejection undo " + clean(tenant) + " " + clean(id) + " --reason TEXT",
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		if f.value(1) == "" {
			return nil, fault.New(fault.Invalid, "say why it is undone")
		}
		return undoRejection(c, f.id, tenant, id, f.value(1)), nil
	}
	return f
}

// undoRejection undoes every delete a rejection note made.
func undoRejection(c *ctx, owner int, tenant, id, reason string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "rejection undo", func(ctx context.Context) (*v1.UndoRejectionResponse, error) {
			return cl.Rejections.UndoRejection(ctx, &v1.UndoRejectionRequest{Tenant: tenant, Id: id, Reason: reason})
		})
		return answer(res, err, func(r *v1.UndoRejectionResponse) tea.Msg {
			return actionDoneMsg{note: "rejection " + r.GetRejection().GetId() + " is " + correctionWord(r.GetRejection().GetState().String(), rejectionStatePrefix)}
		})
	})
}
