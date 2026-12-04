// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file is the lookup of the codes the archive gives one original value:
// a Patient ID, from a person who withdraws consent, to where that patient's
// data is. The value is the patient's own: it is typed into a field drawn as
// stars, sent once, and gone with the form, which the answer replaces. It is
// never in a command line, a note or a log; the audit entry holds no value.

// The labels of the code form.
const (
	lblCodeAttribute = "Attribute"
	lblCodeValue     = "Value"
	lblCodeIssuer    = "Issuer"
	lblCodeNamespace = "Namespace"
)

// codeMsg is the answer of a code lookup.
type codeMsg struct{ res *v1.CodeResponse }

// newCodeForm asks for the attribute and the value to find the codes of.
func newCodeForm(c *ctx, tenant string) screen {
	value := formField{label: lblCodeValue, hint: "the original value, such as the Patient ID: shown as stars, sent once, then dropped", hidden: true}
	f := formScreen{
		base:    base{c.newID()},
		heading: "Find the codes of a value in " + clean(tenant),
		intro: []string{
			"The archive keeps no way back from a code to a value; this goes forward only, from a value you already hold to where its data is. Each answer joins an identity to its pseudonym, so it is an admin's, one value at a time, at most 60 a minute, and every call is in the audit log without the value.",
		},
		fields: []formField{
			filled(lblCodeAttribute, "a keyword such as PatientID, or a tag", "PatientID"),
			value,
			{label: lblCodeIssuer, hint: "a Patient ID's Issuer of Patient ID as the files give it; empty: none"},
			{label: lblCodeNamespace, hint: "a Patient ID with no issuer: the receiver namespace; empty: the default"},
		},
		verb:    "find",
		topic:   topicLookup,
		refusal: true,
		cmd:     "nopacs deid code " + clean(tenant) + " --attribute NAME --value -     (the value is read from standard input)",
	}
	cl := c.client
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		if f.valueOf(lblCodeAttribute) == "" || f.valueOf(lblCodeValue) == "" {
			return nil, fault.New(fault.Invalid, "give the attribute and the value")
		}
		req := &v1.CodeRequest{Tenant: tenant, Attribute: f.valueOf(lblCodeAttribute), Value: f.valueOf(lblCodeValue), Namespace: f.valueOf(lblCodeNamespace)}
		if is := f.valueOf(lblCodeIssuer); is != "" {
			req.Issuer = &v1.PatientIDIssuer{Issuer: is}
		}
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "deid code", func(ctx context.Context) (*v1.CodeResponse, error) { return cl.Deid.Code(ctx, req) })
			if err != nil {
				return failMsg{err}
			}
			return codeMsg{res: res}
		}), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(codeMsg)
		if !ok {
			return nil, nil, false
		}
		// The form, which holds the value, is replaced by the answer.
		return f, func() tea.Msg { return replaceMsg{s: newCodeResult(c, tenant, m.res)} }, true
	}
	return f
}

// newCodeResult shows the codes the archive gives a value: the code itself,
// each receiver whose patient label it makes (and whether the catalog holds
// that patient), and each lookup table's code. The value is not on it.
func newCodeResult(c *ctx, tenant string, res *v1.CodeResponse) screen {
	d := detailScreen{base: base{c.newID()}, heading: "Codes of the value", ref: res, topic: topicLookup, crumbText: "codes",
		cmd: "nopacs deid code " + clean(tenant) + " --attribute NAME --value -"}
	d.panels = func(c *ctx, ref any) []panelSpec {
		r, _ := ref.(*v1.CodeResponse)
		panels := []panelSpec{rowsPanel(c, "The value", []pair{{"Attribute", r.GetAttribute()}, {"Code", r.GetCode()}, {"Shown", "the value itself is not kept on this screen; leaving it drops everything here"}})}
		var pats []string
		for _, p := range r.GetPatients() {
			held := "no patient of that label in the catalog"
			if p.GetHeld() {
				held = "the catalog holds it"
			}
			pats = append(pats, p.GetReceiver()+": "+p.GetPatientLabel()+" ("+held+")")
		}
		panels = append(panels, rowsPanel(c, "Patient labels", nil, listRows(c, "by receiver", pats, "no receiver's naming rule makes a patient label from this value alone")))
		var lookups []string
		for _, l := range r.GetLookups() {
			lookups = append(lookups, l.GetTable()+": "+l.GetCode())
		}
		return append(panels, rowsPanel(c, "Lookup tables", nil, listRows(c, "codes", lookups, "no lookup table holds a code for it")))
	}
	return d
}
