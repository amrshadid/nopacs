// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"

	tea "charm.land/bubbletea/v2"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// This file is the screens of a tenant's prepared studies and patients, the
// records made before any file of theirs arrives: the two lists and one
// record of either. prepared_form.go makes, changes and removes them. No
// screen here shows a Study Instance UID: the server answers one only when it
// makes it.

// preparedStates are the states a list's filter steps through, every one
// first.
var preparedStates = []v1.PreparedState{
	v1.PreparedState_PREPARED_STATE_UNSPECIFIED,
	v1.PreparedState_PREPARED_STATE_WAITING,
	v1.PreparedState_PREPARED_STATE_FILLED,
	v1.PreparedState_PREPARED_STATE_EXPIRED,
}

// preparedEvents are the events that change what the two lists show.
var preparedEvents = []v1.EventType{
	v1.EventType_EVENT_TYPE_STUDY_PREPARED, v1.EventType_EVENT_TYPE_PREPARED_CHANGED, v1.EventType_EVENT_TYPE_STUDY_FILLED,
	v1.EventType_EVENT_TYPE_PREPARED_EXPIRED, v1.EventType_EVENT_TYPE_PREPARED_REMOVED,
}

// preparedFilterMsg tells a list to show the next state.
type preparedFilterMsg struct{}

// preparedStateOf is the state a list is filtered to.
func preparedStateOf(l listScreen) v1.PreparedState {
	s, _ := l.params.(v1.PreparedState)
	return s
}

// preparedFilterWords names what a list is filtered to.
func preparedFilterWords(s v1.PreparedState) string {
	if s == v1.PreparedState_PREPARED_STATE_UNSPECIFIED {
		return "every state"
	}
	return output.PreparedState(s) + " only"
}

// preparedOnMsg steps a list's state filter.
func preparedOnMsg(c *ctx, l listScreen, msg tea.Msg) (listScreen, tea.Cmd, bool) {
	if _, ok := msg.(preparedFilterMsg); !ok {
		return l, nil, false
	}
	at := 0
	for i, s := range preparedStates {
		if s == preparedStateOf(l) {
			at = i
		}
	}
	next := preparedStates[(at+1)%len(preparedStates)]
	l.params = next
	nl, cmd := l.start(c)
	return nl, tea.Batch(cmd, say("the list shows "+preparedFilterWords(next))), true
}

// preparedCommand is the command that lists what a list shows.
func preparedCommand(kind, tenant string, l listScreen) string {
	cmd := "nopacs prepared " + kind + " list " + clean(tenant)
	if s := preparedStateOf(l); s != v1.PreparedState_PREPARED_STATE_UNSPECIFIED {
		cmd += " --state " + output.PreparedState(s)
	}
	return cmd
}

// preparedList sets on a list what both lists share: the state filter and the
// tenant's events, so a record filled by an arrival shows without a reload.
func preparedList(l listScreen, kind, plural, tenant string) listScreen {
	l.params = v1.PreparedState_PREPARED_STATE_UNSPECIFIED
	l.live, l.watch, l.watchTypes = true, tenant, preparedEvents
	l.crumbText = "prepared " + plural
	l.onMsg = preparedOnMsg
	l.cmdOf = func(l listScreen) string { return preparedCommand(kind, tenant, l) }
	return l
}

// preparedFilterAction is the action that steps the state filter.
var preparedFilterAction = action{key: "f", help: "state shown", do: func(*ctx, screen, any) tea.Cmd {
	return func() tea.Msg { return preparedFilterMsg{} }
}}

// preparedWriter says whether the caller may make, change and remove prepared
// records of the tenant.
func preparedWriter(c *ctx, tenant string) bool { return c.acc.onTenant(tenant, v1.Role_ROLE_WRITER) }

// preparedEnd is the day a record is removed if nothing arrives; a record that
// no longer waits has none.
func preparedEnd(c *ctx, s v1.PreparedState, at *timestamppb.Timestamp) string {
	if s != v1.PreparedState_PREPARED_STATE_WAITING {
		return "-"
	}
	return listDate(at, c.loc, "-")
}

// preparedStudyRow is one row of the list of prepared studies.
func preparedStudyRow(c *ctx, s *v1.PreparedStudy) row {
	return row{cells: []string{s.GetId(), output.PreparedState(s.GetState()), clean(s.GetPatientLabel()), output.Dash(clean(s.GetStudyLabel())),
		output.PreparedUID(s.GetUidGiven()), preparedEnd(c, s.GetState(), s.GetExpireTime())}, ref: s}
}

// preparedPatientRow is one row of the list of prepared patients.
func preparedPatientRow(c *ctx, p *v1.PreparedPatient) row {
	return row{cells: []string{p.GetId(), output.PreparedState(p.GetState()), clean(p.GetLabel()), preparedEnd(c, p.GetState(), p.GetExpireTime())}, ref: p}
}

// newPreparedStudyList makes the list of a tenant's prepared studies, newest
// first.
func newPreparedStudyList(c *ctx, tenant string) (screen, tea.Cmd) {
	l := newList(c, topicPrepared, "Prepared studies of "+clean(tenant),
		[]column{{"ID", 8, 20}, {"STATE", 7, 8}, {"PATIENT", 7, 30}, {"STUDY", 5, 30}, {"UID", 5, 18}, {"EXPIRES", 8, 10}},
		"no prepared study: prepare one before its images are made, so you know its labels and its ids now")
	l = preparedList(l, "study", "studies", tenant)
	l.openWhat = "study"
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd {
		cl, gen, state := c.client, l.gen, preparedStateOf(l)
		return c.call(l.id, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "prepared study list", func(ctx context.Context) (*v1.ListPreparedStudiesResponse, error) {
				return cl.Prepared.ListPreparedStudies(ctx, &v1.ListPreparedStudiesRequest{Tenant: tenant, State: state, PageSize: pageSize, PageToken: token})
			})
			return answer(res, err, func(r *v1.ListPreparedStudiesResponse) tea.Msg {
				rows := make([]row, 0, len(r.GetStudies()))
				for _, s := range r.GetStudies() {
					rows = append(rows, preparedStudyRow(c, s))
				}
				return pageMsg{gen: gen, rows: rows, next: r.GetNextPageToken()}
			})
		})
	}
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		s, _ := r.ref.(*v1.PreparedStudy)
		sc, cmd := newPreparedStudyScreen(c, tenant, s)
		return push(sc, cmd)
	}
	if preparedWriter(c, tenant) {
		l.actions = []action{
			{key: "a", help: "prepare a study", do: func(c *ctx, _ screen, _ any) tea.Cmd { return newPreparedStudyFlow(c, tenant) }},
			{key: "e", help: "change", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
				s, _ := ref.(*v1.PreparedStudy)
				return changePreparedStudyAsk(c, tenant, s)
			}},
			{key: "d", help: "remove", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
				s, _ := ref.(*v1.PreparedStudy)
				return removePreparedAsk(c, tenant, "study", s.GetId(), s.GetState(), 1)
			}},
		}
	}
	l.actions = append(l.actions, preparedFilterAction,
		action{key: "p", help: "prepared patients", do: func(c *ctx, _ screen, _ any) tea.Cmd {
			sc, cmd := newPreparedPatientList(c, tenant)
			return push(sc, cmd)
		}})
	nl, cmd := l.start(c)
	return nl, cmd
}

// newPreparedPatientList makes the list of a tenant's prepared patients,
// newest first.
func newPreparedPatientList(c *ctx, tenant string) (screen, tea.Cmd) {
	l := newList(c, topicPrepared, "Prepared patients of "+clean(tenant),
		[]column{{"ID", 8, 20}, {"STATE", 7, 8}, {"PATIENT", 7, 40}, {"EXPIRES", 8, 10}},
		"no prepared patient: preparing a study makes its patient too")
	l = preparedList(l, "patient", "patients", tenant)
	l.openWhat = "patient"
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd {
		cl, gen, state := c.client, l.gen, preparedStateOf(l)
		return c.call(l.id, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "prepared patient list", func(ctx context.Context) (*v1.ListPreparedPatientsResponse, error) {
				return cl.Prepared.ListPreparedPatients(ctx, &v1.ListPreparedPatientsRequest{Tenant: tenant, State: state, PageSize: pageSize, PageToken: token})
			})
			return answer(res, err, func(r *v1.ListPreparedPatientsResponse) tea.Msg {
				rows := make([]row, 0, len(r.GetPatients()))
				for _, p := range r.GetPatients() {
					rows = append(rows, preparedPatientRow(c, p))
				}
				return pageMsg{gen: gen, rows: rows, next: r.GetNextPageToken()}
			})
		})
	}
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		p, _ := r.ref.(*v1.PreparedPatient)
		sc, cmd := newPreparedPatientScreen(c, tenant, p)
		return push(sc, cmd)
	}
	if preparedWriter(c, tenant) {
		l.actions = []action{
			{key: "a", help: "prepare a patient", do: func(c *ctx, _ screen, _ any) tea.Cmd { return push(newPreparedPatientForm(c, tenant), nil) }},
			{key: "e", help: "change", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
				p, _ := ref.(*v1.PreparedPatient)
				return changePreparedPatientAsk(c, tenant, p)
			}},
			{key: "d", help: "remove", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
				p, _ := ref.(*v1.PreparedPatient)
				return removePreparedAsk(c, tenant, "patient", p.GetId(), p.GetState(), 1)
			}},
		}
	}
	l.actions = append(l.actions, preparedFilterAction)
	nl, cmd := l.start(c)
	return nl, cmd
}

// newPreparedStudyScreen shows one prepared study and reads it again, so what
// a change or an arrival made shows at once.
func newPreparedStudyScreen(c *ctx, tenant string, s *v1.PreparedStudy) (screen, tea.Cmd) {
	id := s.GetId()
	d := detailScreen{base: base{c.newID()}, heading: "Prepared study " + clean(id), ref: s, topic: topicPrepared, crumbText: "prepared study " + clean(id), loading: true,
		cmd: "nopacs prepared study show " + clean(tenant) + " " + clean(id),
		panels: func(c *ctx, ref any) []panelSpec {
			s, _ := ref.(*v1.PreparedStudy)
			return preparedStudyPanels(c, s)
		}}
	d.refetch = func(c *ctx, owner int, _ any) tea.Cmd {
		cl := c.client
		return c.call(owner, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "prepared study show", func(ctx context.Context) (*v1.GetPreparedStudyResponse, error) {
				return cl.Prepared.GetPreparedStudy(ctx, &v1.GetPreparedStudyRequest{Tenant: tenant, Id: id})
			})
			return answer(res, err, func(r *v1.GetPreparedStudyResponse) tea.Msg { return detailMsg{ref: r.GetStudy()} })
		})
	}
	if preparedWriter(c, tenant) {
		d.actions = []action{
			{key: "e", help: "change", group: "Change", do: func(c *ctx, _ screen, ref any) tea.Cmd {
				s, _ := ref.(*v1.PreparedStudy)
				return changePreparedStudyAsk(c, tenant, s)
			}},
			{key: "d", help: "remove", group: "Change", do: func(c *ctx, _ screen, ref any) tea.Cmd {
				s, _ := ref.(*v1.PreparedStudy)
				return removePreparedAsk(c, tenant, "study", s.GetId(), s.GetState(), 2)
			}},
		}
	}
	return d, d.refetch(c, d.id, s)
}

// newPreparedPatientScreen shows one prepared patient and reads it again.
func newPreparedPatientScreen(c *ctx, tenant string, p *v1.PreparedPatient) (screen, tea.Cmd) {
	id := p.GetId()
	d := detailScreen{base: base{c.newID()}, heading: "Prepared patient " + clean(id), ref: p, topic: topicPrepared, crumbText: "prepared patient " + clean(id), loading: true,
		cmd: "nopacs prepared patient show " + clean(tenant) + " " + clean(id),
		panels: func(c *ctx, ref any) []panelSpec {
			p, _ := ref.(*v1.PreparedPatient)
			return preparedPatientPanels(c, p)
		}}
	d.refetch = func(c *ctx, owner int, _ any) tea.Cmd {
		cl := c.client
		return c.call(owner, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "prepared patient show", func(ctx context.Context) (*v1.GetPreparedPatientResponse, error) {
				return cl.Prepared.GetPreparedPatient(ctx, &v1.GetPreparedPatientRequest{Tenant: tenant, Id: id})
			})
			return answer(res, err, func(r *v1.GetPreparedPatientResponse) tea.Msg { return detailMsg{ref: r.GetPatient()} })
		})
	}
	if preparedWriter(c, tenant) {
		d.actions = []action{
			{key: "e", help: "change", group: "Change", do: func(c *ctx, _ screen, ref any) tea.Cmd {
				p, _ := ref.(*v1.PreparedPatient)
				return changePreparedPatientAsk(c, tenant, p)
			}},
			{key: "d", help: "remove", group: "Change", do: func(c *ctx, _ screen, ref any) tea.Cmd {
				p, _ := ref.(*v1.PreparedPatient)
				return removePreparedAsk(c, tenant, "patient", p.GetId(), p.GetState(), 2)
			}},
		}
	}
	return d, d.refetch(c, d.id, p)
}

// preparedLife is the panel of a record's times.
func preparedLife(c *ctx, state v1.PreparedState, made, ends, filled *timestamppb.Timestamp) panelSpec {
	life := []pair{{"Made", whenText(c, made)}}
	if state == v1.PreparedState_PREPARED_STATE_WAITING {
		life = append(life, pair{"Removed", whenText(c, ends) + ", if nothing arrived"})
	}
	if filled != nil {
		life = append(life, pair{"Filled", whenText(c, filled)})
	}
	return rowsPanel(c, "Its life", life)
}

// preparedStudyPanels are the panels of a prepared study: where it stands,
// what it is filed under and its life.
func preparedStudyPanels(c *ctx, s *v1.PreparedStudy) []panelSpec {
	standing := []pair{{"ID", s.GetId()}, {"State", output.PreparedState(s.GetState())}, {"Means", output.PreparedStateNote(s.GetState(), s.GetCause())}}
	filed := []pair{{"Patient", s.GetPatientLabel()}}
	// A masked key is told no patient id: the patient may be another's.
	if s.GetPatientId() != "" {
		filed = append(filed, pair{"Patient id", s.GetPatientId()})
	}
	filed = append(filed, pair{"Study", output.PreparedStudyLabel(s.GetStudyLabel())}, pair{"Study UID", output.PreparedUID(s.GetUidGiven()) + ", not shown"})
	return []panelSpec{rowsPanel(c, "Prepared study", standing), rowsPanel(c, "Filed under", filed),
		preparedLife(c, s.GetState(), s.GetCreateTime(), s.GetExpireTime(), s.GetFillTime())}
}

// preparedPatientPanels are the panels of a prepared patient.
func preparedPatientPanels(c *ctx, p *v1.PreparedPatient) []panelSpec {
	standing := []pair{{"ID", p.GetId()}, {"Patient", p.GetLabel()}, {"State", output.PreparedState(p.GetState())},
		{"Means", output.PreparedStateNote(p.GetState(), p.GetCause())}}
	return []panelSpec{rowsPanel(c, "Prepared patient", standing), preparedLife(c, p.GetState(), p.GetCreateTime(), p.GetExpireTime(), p.GetFillTime())}
}
