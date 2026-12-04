// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file holds what a purged delete lets happen: data it named arriving
// again, one held value at a time, so a withdrawal is never lifted wider than
// meant.

// heldKindWords name what a held value stands for.
var heldKindWords = map[v1.HeldValueKind]string{
	v1.HeldValueKind_HELD_VALUE_KIND_PATIENT:  "patient",
	v1.HeldValueKind_HELD_VALUE_KIND_STUDY:    "study",
	v1.HeldValueKind_HELD_VALUE_KIND_SERIES:   "series",
	v1.HeldValueKind_HELD_VALUE_KIND_INSTANCE: "instance",
}

// heldValueWord words one held value: its kind and the value as the tenant
// holds it.
func heldValueWord(v *v1.HeldValue) string {
	return orWords(heldKindWords[v.GetKind()], "value") + " " + v.GetValue()
}

// heldValuesPanel says which values a delete still holds arrivals by, or that
// they are all allowed; it has nothing to say about a correction that is not a
// delete.
func heldValuesPanel(c *ctx, cr *v1.Correction) panelSpec {
	if cr.GetKind() != v1.CorrectionKind_CORRECTION_KIND_DELETE {
		return rowsPanel(c, "Arrivals held", nil)
	}
	var items []string
	for _, v := range cr.GetHolds() {
		items = append(items, heldValueWord(v))
	}
	none := ""
	switch {
	case cr.GetArrivalsAllowed():
		none = "none: every value may arrive again"
	case cr.GetState() == v1.CorrectionState_CORRECTION_STATE_UNDONE || cr.GetState() == v1.CorrectionState_CORRECTION_STATE_ABANDONED:
		none = "none: the delete ended, nothing is held by it"
	}
	p := rowsPanel(c, "Arrivals held", nil, listRows(c, "Files naming these are quarantined as deleted", items, none))
	p.wide = true
	return p
}

// getCorrection reads one correction whole, with the values it holds.
func getCorrection(c *ctx, owner int, tenant, id string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "correction show", func(ctx context.Context) (*v1.GetCorrectionResponse, error) {
			return cl.Corrections.GetCorrection(ctx, &v1.GetCorrectionRequest{Tenant: tenant, Id: id})
		})
		return answer(res, err, func(r *v1.GetCorrectionResponse) tea.Msg { return detailMsg{ref: r.GetCorrection()} })
	})
}

// newAllowArrivalsForm lets one value a purged delete holds arrive again: the
// value is chosen among those the delete holds, the correction's id is typed,
// and a reason is kept with the correction. The server audits the reason and the
// kind of value and never the value, which may be a UID.
func newAllowArrivalsForm(c *ctx, tenant string, cr *v1.Correction) screen {
	id := cr.GetId()
	words := make([]string, 0, len(cr.GetHolds()))
	for _, v := range cr.GetHolds() {
		words = append(words, heldValueWord(v))
	}
	f := formScreen{
		base:    base{c.newID()},
		heading: "Allow arrivals of " + clean(id),
		intro: []string{
			"A file naming the chosen value is archived from then on instead of quarantined as deleted, as when a consent withdrawn is given again, unless another value this delete holds still matches it. A file quarantined as deleted kept none of its bytes: the sender sends it again.",
			"One value at a time, so a withdrawal is never lifted wider than meant. The audit entry names the reason and the kind of value, never the value.",
		},
		fields:   []formField{{label: "Type the id", hint: id}, {label: "Value", choices: words}, {label: lblReason, hint: "why, kept with the correction"}},
		want:     id,
		confirms: true,
		verb:     "allow",
		pop:      1,
		refusal:  true,
		cmd:      "nopacs correction allow " + clean(tenant) + " " + clean(id) + " --patient LABEL | --study UID | --series UID | --instance UID --reason TEXT",
		topic:    topicCorrections,
	}
	cl := c.client
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		if len(cr.GetHolds()) == 0 {
			return nil, fault.New(fault.Precondition, "this delete holds no value to allow")
		}
		if f.valueOf(lblReason) == "" {
			return nil, fault.New(fault.Invalid, "say why the value may arrive again")
		}
		v := cr.GetHolds()[f.fields[1].sel]
		reason := f.valueOf(lblReason)
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "correction allow", func(ctx context.Context) (*v1.AllowArrivalsResponse, error) {
				return cl.Corrections.AllowArrivals(ctx, &v1.AllowArrivalsRequest{Tenant: tenant, Id: id, Reason: reason, Value: v})
			})
			return answer(res, err, func(*v1.AllowArrivalsResponse) tea.Msg {
				return actionDoneMsg{note: "a " + heldKindWords[v.GetKind()] + " may arrive again: files naming it are archived from now on"}
			})
		}), nil
	}
	return f
}
