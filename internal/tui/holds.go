// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file builds the screens of a tenant's holds: the list, one hold with
// the key that releases it, and the steps that place one: what it covers
// (picked from the catalog), a summary of what that is, counted by the
// server, and only then the hold.

// newHoldList makes the list of a tenant's holds, newest first. a places a
// hold and r releases the one under the cursor, each after asking; a server
// that does not serve either yet says so.
func newHoldList(c *ctx, tenant string) (screen, tea.Cmd) {
	l := newList(c, topicHolds, "Holds of "+clean(tenant), []column{{"ID", 8, 26}, {"COVERS", 8, 50}, {"STATE", 5, 8}, {"PLACED", 8, 10}, {"REASON", 8, 60}},
		"no hold; a: place one")
	l.crumbText = "holds"
	l.cmd = "nopacs hold list " + clean(tenant)
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd { return holdsPage(c, l.id, l.gen, token, tenant) }
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		h, _ := r.ref.(*v1.Hold)
		s, cmd := newHoldScreen(c, tenant, h)
		return push(s, cmd)
	}
	if c.acc.onTenant(tenant, v1.Role_ROLE_ADMIN) {
		l.actions = []action{
			{key: "a", help: "place a hold", do: func(c *ctx, _ screen, _ any) tea.Cmd { return push(newPlaceHold(c, tenant), nil) }},
			{key: "r", help: "release", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
				h, _ := ref.(*v1.Hold)
				return push(newReleaseHold(c, tenant, h.GetId()), nil)
			}},
		}
	}
	nl, cmd := l.start(c)
	return nl, cmd
}

// newHoldScreen shows one hold and reads it again, so what a release made
// shows at once. An admin releases it from here.
func newHoldScreen(c *ctx, tenant string, h *v1.Hold) (screen, tea.Cmd) {
	id := h.GetId()
	d := detailScreen{base: base{c.newID()}, heading: "Hold " + clean(id), ref: h, topic: topicHolds, crumbText: "hold " + clean(id), loading: true,
		cmd: "nopacs hold show " + clean(tenant) + " " + clean(id),
		panels: func(c *ctx, ref any) []panelSpec {
			h, _ := ref.(*v1.Hold)
			return holdPanels(c, h)
		}}
	d.refetch = func(c *ctx, owner int, _ any) tea.Cmd { return getHold(c, owner, tenant, id) }
	d.actions = allowed(c, tenant, []action{{key: "r", help: "release", group: "Change", need: v1.Role_ROLE_ADMIN, do: func(c *ctx, _ screen, ref any) tea.Cmd {
		h, _ := ref.(*v1.Hold)
		if h.GetState() == v1.HoldState_HOLD_STATE_RELEASED {
			return say("hold " + clean(id) + " is released already")
		}
		return push(newReleaseHold(c, tenant, id), nil)
	}}})
	return d, d.refetch(c, d.id, h)
}

// getHold reads one hold whole.
func getHold(c *ctx, owner int, tenant, id string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "hold show", func(ctx context.Context) (*v1.GetHoldResponse, error) {
			return cl.Retention.GetHold(ctx, &v1.GetHoldRequest{Tenant: tenant, Id: id})
		})
		return answer(res, err, func(r *v1.GetHoldResponse) tea.Msg { return detailMsg{ref: r.GetHold()} })
	})
}

// The labels of the hold form's fields.
const (
	lblHoldCovers = "Covers"
	lblHoldTarget = "Target"
	lblHoldReason = "Reason"
)

// The two things a hold covers.
const (
	coversCatalog = "a patient, study or series"
	coversTenant  = "the whole tenant"
)

// newPlaceHold asks what to hold and why: a patient, a study or a series
// picked from the catalog, or the whole tenant.
func newPlaceHold(c *ctx, tenant string) screen {
	return newHoldForm(c, tenant, "")
}

// newHoldRowsForm places a hold on a row of the catalog and, when chosen, on
// each row marked there, one hold each with one reason: what a hold covers is
// a patient, a study or a series, so each is released on its own.
func newHoldRowsForm(c *ctx, tenant, target string) screen {
	return newHoldForm(c, tenant, target)
}

// newHoldForm is the first step of a hold: what it covers and why. With
// target given (a row of the catalog) it covers that, and the marked rows may
// come along; without it a choice says whether it covers a catalog entry,
// picked by walking the catalog, or the whole tenant.
func newHoldForm(c *ctx, tenant, target string) screen {
	var fields []formField
	if target == "" {
		fields = append(fields, formField{label: lblHoldCovers, choices: []string{coversCatalog, coversTenant}})
	}
	fields = append(fields,
		catalogField(lblHoldTarget, "the patient, study or series to hold; ignored for the whole tenant", catalogSpec{tenant: tenant, shallowest: levelPatient, deepest: levelSeries}, target),
		formField{label: lblHoldReason, hint: "why, kept with each hold"})
	if others := othersMarked(c, tenant, target); target != "" && others > 0 {
		fields = append(fields, markedChoice(others, "one hold each"))
	}
	heading := "Place a hold in " + clean(tenant)
	if target != "" {
		heading = "Hold " + clean(target)
	}
	f := formScreen{
		base: base{c.newID()}, heading: heading, verb: "summarize", topic: topicHolds, refusal: true, fields: fields,
		intro: []string{
			"A hold stops a delete, a purge and a retention disposal of what it covers, now and for what arrives under it later, until it is released.",
			"The next screen shows what it covers, as the server counts it. Nothing is held until you choose to there.",
		},
	}
	f.cmdOf = func(f formScreen) string {
		return holdCommand(tenant, holdRefs(c, tenant, f), f.valueOf(lblHoldCovers) == coversTenant)
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		if f.valueOf(lblHoldReason) == "" {
			return nil, fault.New(fault.Invalid, "say why the hold is placed")
		}
		whole := f.valueOf(lblHoldCovers) == coversTenant
		refs := holdRefs(c, tenant, f)
		if !whole && len(refs) == 0 {
			return nil, fault.New(fault.Invalid, "pick what the hold covers: enter opens the catalog")
		}
		targets := make([]*v1.HoldTarget, 0, len(refs))
		if whole {
			refs, targets = []string{"the whole tenant"}, []*v1.HoldTarget{{WholeTenant: true}}
		} else {
			for _, r := range refs {
				t, err := holdTargetOf(r)
				if err != nil {
					return nil, err
				}
				targets = append(targets, t)
			}
		}
		return holdSummary(c, f.id, tenant, refs, targets, f.valueOf(lblHoldReason), whole), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(holdSummaryMsg)
		if !ok {
			return nil, nil, false
		}
		f.busy = false
		return f, push(newHoldSummary(c, m, f), nil), true
	}
	return f
}

// holdRefs are the references the form's hold covers: the target, and the
// marked rows when the person chose to take them along.
func holdRefs(c *ctx, tenant string, f formScreen) []string {
	var refs []string
	if t := f.valueOf(lblHoldTarget); t != "" {
		refs = append(refs, t)
	}
	if markedWanted(f) {
		for _, m := range c.marked.marked(tenant) {
			if !containsString(refs, m) {
				refs = append(refs, m)
			}
		}
	}
	return refs
}

// containsString says s is among list.
func containsString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// holdCommand is the command that places the hold, with a placeholder for
// what is not picked yet; with several references, the one command for the
// first and a line each for the others is not one command, so the hint names
// the first.
func holdCommand(tenant string, refs []string, whole bool) string {
	cmd := "nopacs hold place " + clean(tenant)
	switch {
	case whole:
		cmd += " --whole-tenant"
	case len(refs) > 0:
		cmd += " " + clean(refs[0])
	default:
		cmd += " TARGET"
	}
	return cmd + " --reason TEXT"
}

// holdSummaryMsg is what the hold would cover as the server counted it: one
// row for each target, and the totals.
type holdSummaryMsg struct {
	tenant, reason string
	refs           []string
	targets        []*v1.HoldTarget
	whole          bool
	rows           [][]string
	series         int64
	instances      int64
	bytes          int64
	// withheld says the server withheld a target's counts from the key
	// (HoldPreview.counts_withheld), so the totals are no count.
	withheld bool
}

// holdSummary asks the server what a hold covers, a placing with validate_only
// for each target: its series, instances and bytes, which place nothing.
func holdSummary(c *ctx, owner int, tenant string, refs []string, targets []*v1.HoldTarget, reason string, whole bool) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		m := holdSummaryMsg{tenant: tenant, reason: reason, refs: refs, targets: targets, whole: whole}
		m.rows = [][]string{{"TARGET", "LEVEL", "SERIES", "INSTANCES", "SIZE"}}
		for i, t := range targets {
			res, err := client.Call(ctx, cl, "hold place", func(ctx context.Context) (*v1.PlaceHoldResponse, error) {
				return cl.Retention.PlaceHold(ctx, &v1.PlaceHoldRequest{Tenant: tenant, Target: t, Reason: reason, ValidateOnly: true})
			})
			if err != nil {
				return failMsg{err}
			}
			p := res.GetPreview()
			w := p.GetCountsWithheld()
			m.withheld = m.withheld || w
			m.series += p.GetSeries()
			m.instances += p.GetInstances()
			m.bytes += p.GetBytes()
			size := sizeText(p.GetBytes())
			if w {
				size = output.Withheld
			}
			m.rows = append(m.rows, []string{refs[i], holdLevel(t), heldCount(p.GetSeries(), w), heldCount(p.GetInstances(), w), size})
		}
		return m
	})
}

// holdLevel is the level a hold target is at, in words.
func holdLevel(t *v1.HoldTarget) string {
	switch {
	case t.GetWholeTenant():
		return "tenant"
	case t.GetSeriesLabel() != "":
		return "series"
	case t.GetStudyLabel() != "":
		return "study"
	}
	return "patient"
}

// holdCovers reads what one hold target covers from the catalog: its studies,
// instances and bytes, the level it is at, and whether the server withheld
// the counts from the key (counts_withheld), when they are no count.
func holdCovers(ctx context.Context, cl *client.Client, tenant string, t *v1.HoldTarget) (c covered, err error) {
	switch {
	case t.GetSeriesLabel() != "":
		res, e := client.Call(ctx, cl, "series show", func(ctx context.Context) (*v1.GetSeriesResponse, error) {
			return cl.Catalog.GetSeries(ctx, &v1.GetSeriesRequest{Tenant: tenant, PatientLabel: t.GetPatientLabel(), StudyLabel: t.GetStudyLabel(), SeriesLabel: t.GetSeriesLabel()})
		})
		s := res.GetSeries()
		return covered{1, s.GetInstanceCount(), s.GetSizeBytes(), "series", s.GetCountsWithheld()}, e
	case t.GetStudyLabel() != "":
		res, e := client.Call(ctx, cl, "study show", func(ctx context.Context) (*v1.GetStudyResponse, error) {
			return cl.Catalog.GetStudy(ctx, &v1.GetStudyRequest{Tenant: tenant, PatientLabel: t.GetPatientLabel(), StudyLabel: t.GetStudyLabel()})
		})
		s := res.GetStudy()
		return covered{1, s.GetInstanceCount(), s.GetSizeBytes(), "study", s.GetCountsWithheld()}, e
	}
	res, e := client.Call(ctx, cl, "patient show", func(ctx context.Context) (*v1.GetPatientResponse, error) {
		return cl.Catalog.GetPatient(ctx, &v1.GetPatientRequest{Tenant: tenant, PatientLabel: t.GetPatientLabel()})
	})
	p := res.GetPatient()
	return covered{p.GetStudyCount(), p.GetInstanceCount(), p.GetSizeBytes(), "patient", p.GetCountsWithheld()}, e
}

// covered is what one target covers, as holdCovers reads it.
type covered struct {
	studies, instances, bytes int64
	level                     string
	withheld                  bool
}

// holdSummaryScreen is the summary of a hold before it is placed: what it
// covers, counted by the server. s places it, e goes back to the values,
// x leaves, and nothing is held until s.
type holdSummaryScreen struct {
	detailScreen
	m    holdSummaryMsg
	form formScreen
	msg  string
	busy bool
}

// holdPlaceMsg tells the summary to place the hold.
type holdPlaceMsg struct{}

// newHoldSummary builds the summary screen of a hold.
func newHoldSummary(c *ctx, m holdSummaryMsg, form formScreen) screen {
	d := detailScreen{base: base{c.newID()}, heading: "Hold: what it would cover", ref: m, topic: topicHolds, crumbText: "summary",
		cmd: holdCommand(m.tenant, m.refs, m.whole),
		panels: func(c *ctx, ref any) []panelSpec {
			m, _ := ref.(holdSummaryMsg)
			return holdSummaryPanels(c, m)
		}}
	s := holdSummaryScreen{detailScreen: d, m: m, form: form}
	// The change of the values stands first, so the cursor starts on a key
	// that places nothing: an enter pressed twice must not place a hold.
	s.actions = []action{
		{key: "e", help: "change the values", group: "Hold", do: func(c *ctx, _ screen, _ any) tea.Cmd { return back(false, "") }},
		{key: "s", help: "place the hold", group: "Hold", do: func(c *ctx, _ screen, _ any) tea.Cmd {
			return func() tea.Msg { return deliverMsg{to: s.id, msg: holdPlaceMsg{}} }
		}},
		{key: "x", help: "cancel, holding nothing", group: "Hold", do: func(c *ctx, _ screen, _ any) tea.Cmd {
			return func() tea.Msg { return backMsg{n: 2} }
		}},
	}
	return s
}

// holdSummaryPanels are the panels of the summary: why, what is covered as
// the server counted it, and what a hold does.
func holdSummaryPanels(c *ctx, m holdSummaryMsg) []panelSpec {
	plan := planView{notes: []string{"a hold stops a delete, a purge and a retention disposal of what it covers, and covers what arrives under it later"}}
	if m.whole {
		plan.notes = append([]string{"every study of the tenant, those archived later too; the counts are what is archived now"}, plan.notes...)
	}
	plan.counts = []planCount{{"Holds placed", int64(len(m.targets)), "one for each target"}, {"Series covered", m.series, ""}, {"Instances covered", m.instances, ""}}
	plan.bytes, plan.hasBytes = m.bytes, true
	if m.withheld {
		plan.counts, plan.hasBytes = plan.counts[:1], false
		plan.notes = append([]string{"what it covers is " + output.CountsWithheld}, plan.notes...)
	}
	if !m.whole {
		plan.sample = m.rows
	}
	return []panelSpec{
		rowsPanel(c, "The hold", []pair{{"Reason", m.reason}}),
		{title: "What it would cover", wide: true, lines: func(inner int) []string { return planLines(c.st, plan, inner) }},
	}
}

// update places the hold on its own message and takes the answer.
func (s holdSummaryScreen) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case holdPlaceMsg:
		if s.busy {
			return s, nil
		}
		s.busy, s.msg = true, ""
		return s, placeHolds(c, s.id, s.m.tenant, s.m.refs, s.m.targets, s.m.reason)
	case actionDoneMsg:
		s.busy = false
		return s, backThen(2, msg.note, nil)
	case partialMsg:
		s.busy = false
		return s, partialResult(c, formScreen{pop: 2}, msg)
	case failMsg:
		s.busy = false
		s.msg = refusalLine(msg.err)
		return s, nil
	case canceledMsg:
		s.busy = false
		return s, nil
	}
	next, cmd := s.detailScreen.update(c, msg)
	if d, ok := next.(detailScreen); ok {
		s.detailScreen = d
		return s, cmd
	}
	return next, cmd
}

// view is the detail screen's, with why the last attempt was refused, or that
// it is under way, at the foot.
func (s holdSummaryScreen) view(c *ctx) []string {
	lines := s.detailScreen.view(c)
	switch {
	case s.busy:
		lines = append(lines, c.st.faint("placing; esc cancels"))
	case s.msg != "":
		for _, l := range wrap(clean(s.msg), c.w) {
			lines = append(lines, c.st.bad(l))
		}
	}
	return lines
}

// newReleaseHold asks for the hold's id to be typed and a reason: releasing
// lets what it held be deleted and purged again.
func newReleaseHold(c *ctx, tenant, id string) screen {
	f := formScreen{
		base:     base{c.newID()},
		heading:  "Release hold " + clean(id),
		intro:    []string{"What the hold covers may then be deleted, purged and disposed of again, as other holds allow."},
		fields:   []formField{{label: "Type the id", hint: id}, {label: "Reason", hint: "why, kept in the audit log"}},
		want:     id,
		confirms: true,
		verb:     "release",
		pop:      1,
		topic:    topicHolds,
		cmd:      "nopacs hold release " + clean(tenant) + " " + clean(id) + " --reason TEXT --yes",
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		if f.value(1) == "" {
			return nil, fault.New(fault.Invalid, "say why the hold is released")
		}
		return releaseHold(c, f.id, tenant, id, f.value(1)), nil
	}
	return f
}

// holdAction is the key of a catalog list that places a hold on what the row
// stands for, with the rows marked in the catalog; ref says the patient, then
// the study and series when they apply. It is the admin's, as placing a hold is.
func holdAction(tenant string, ref func(any) []string) action {
	return action{key: "H", help: "hold", needsRow: true, need: v1.Role_ROLE_ADMIN, do: func(c *ctx, _ screen, r any) tea.Cmd {
		target := strings.Join(ref(r), "/")
		return settledFlow(c, tenant, "Hold "+clean(target), "nopacs hold place "+clean(tenant)+" "+clean(target)+" --reason TEXT",
			func(c *ctx) screen { return newHoldRowsForm(c, tenant, target) })
	}}
}

// holdTargetOf reads patient, patient/study or patient/study/series as what a
// hold covers.
func holdTargetOf(ref string) (*v1.HoldTarget, error) {
	parts := strings.Split(ref, "/")
	for _, p := range parts {
		if p == "" || len(parts) > 3 {
			return nil, fault.New(fault.Invalid, "type patient, patient/study or patient/study/series")
		}
	}
	t := &v1.HoldTarget{PatientLabel: parts[0]}
	if len(parts) > 1 {
		t.StudyLabel = parts[1]
	}
	if len(parts) > 2 {
		t.SeriesLabel = parts[2]
	}
	return t, nil
}
