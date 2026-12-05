// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"io"
	"os"
	"strings"

	tea "charm.land/bubbletea/v2"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
	tenantrules "github.com/amrshadid/nopacs/internal/tenant"
)

// maxStepBytes is the longest a step's DICOM JSON is, the server's own bound,
// so a document past it is refused here before it is sent.
const maxStepBytes = tenantrules.MaxWorklistStepBytes

// This file is a tenant's worklist: the procedure steps scheduled on its
// modalities, which a DICOM receiver with a worklist block answers by
// Modality Worklist C-FIND (PS3.4 Annex K). The list never holds a step's
// values (a patient's name, identifiers and the scheduled start, as the order
// holds them, never de-identified): the server answers them to an operator
// alone, by GetStep, never to a masked key, and the program asks for them
// only when the person presses the key that shows them, behind a warning.

// worklistStatuses are the statuses the filter steps through, every status
// first.
var worklistStatuses = []v1.WorklistStepStatus{
	v1.WorklistStepStatus_WORKLIST_STEP_STATUS_UNSPECIFIED,
	v1.WorklistStepStatus_WORKLIST_STEP_STATUS_SCHEDULED,
	v1.WorklistStepStatus_WORKLIST_STEP_STATUS_IN_PROGRESS,
	v1.WorklistStepStatus_WORKLIST_STEP_STATUS_COMPLETED,
	v1.WorklistStepStatus_WORKLIST_STEP_STATUS_DISCONTINUED,
	v1.WorklistStepStatus_WORKLIST_STEP_STATUS_CANCELED,
}

// worklistEvents are the events that change what the worklist shows: a step
// made, changed, canceled or removed, an MPPS that moves its status, and a
// study completed by one.
var worklistEvents = []v1.EventType{
	v1.EventType_EVENT_TYPE_WORKLIST_STEP_CREATED, v1.EventType_EVENT_TYPE_WORKLIST_STEP_UPDATED,
	v1.EventType_EVENT_TYPE_WORKLIST_STEP_CANCELED, v1.EventType_EVENT_TYPE_WORKLIST_STEP_REMOVED,
	v1.EventType_EVENT_TYPE_MPPS_IN_PROGRESS, v1.EventType_EVENT_TYPE_MPPS_COMPLETED, v1.EventType_EVENT_TYPE_MPPS_DISCONTINUED, v1.EventType_EVENT_TYPE_MPPS_EXPIRED,
	v1.EventType_EVENT_TYPE_STUDY_COMPLETED, v1.EventType_EVENT_TYPE_WORKLIST_REFUSED,
}

// maxWorklistLines is how many of the latest worklist events the pane says.
const maxWorklistLines = 2

// statusFlag is a status as the command's --status takes it.
func statusFlag(s v1.WorklistStepStatus) string {
	return strings.ReplaceAll(output.StepStatus(s), " ", "-")
}

// wlParams is what the worklist asks for and what its last page said: the
// status it is filtered to and how many steps are at each status.
type wlParams struct {
	status v1.WorklistStepStatus
	counts []*v1.WorklistStatusCount
	// latest are the lines of the latest worklist and MPPS events seen
	// while the screen is open, newest first.
	latest []string
}

// paramsOf is a worklist's parameters.
func wlParamsOf(l listScreen) wlParams {
	p, _ := l.params.(wlParams)
	return p
}

// stepsPageMsg is a page of steps with the counts the server gave beside it.
type stepsPageMsg struct {
	page   pageMsg
	counts []*v1.WorklistStatusCount
}

// wlFilterMsg tells the worklist to show the next status.
type wlFilterMsg struct{}

// stepTime is a time a step is answered with, or a dash where the server
// left it out (to a caller below operator, or a masked key, since it tells
// when the patient is seen).
func stepTime(c *ctx, ts *timestamppb.Timestamp) string {
	if !ts.IsValid() {
		return "-"
	}
	return listTime(ts, c.loc)
}

// stepRow is one step's cells; never a value of its order.
func stepRow(c *ctx, s *v1.WorklistStep) row {
	return row{cells: []string{s.GetId(), output.StepStatus(s.GetStatus()), s.GetModality(), output.Stations(s.GetStationAeTitles()),
		yesNoWord(s.GetArrived()), stepTime(c, s.GetCreateTime()), stepTime(c, s.GetRemoveTime())}, ref: s}
}

// stepsPage reads a page of a tenant's steps at a status.
func stepsPage(c *ctx, owner, gen int, token, tenant string, status v1.WorklistStepStatus) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "worklist list", func(ctx context.Context) (*v1.ListStepsResponse, error) {
			return cl.Worklist.ListSteps(ctx, &v1.ListStepsRequest{Tenant: tenant, Status: status, PageSize: pageSize, PageToken: token})
		})
		return answer(res, err, func(r *v1.ListStepsResponse) tea.Msg {
			rows := make([]row, 0, len(r.GetSteps()))
			for _, s := range r.GetSteps() {
				rows = append(rows, stepRow(c, s))
			}
			return stepsPageMsg{page: pageMsg{gen: gen, rows: rows, next: r.GetNextPageToken()}, counts: r.GetCounts()}
		})
	})
}

// countsText says how many steps of the tenant are at each status.
func countsText(counts []*v1.WorklistStatusCount) string {
	if len(counts) == 0 {
		return "no step"
	}
	parts := make([]string, 0, len(counts))
	for _, n := range counts {
		parts = append(parts, num(n.GetSteps())+" "+output.StepStatus(n.GetStatus()))
	}
	return strings.Join(parts, ", ")
}

// filterWords names what the worklist is filtered to.
func filterWords(s v1.WorklistStepStatus) string {
	if s == v1.WorklistStepStatus_WORKLIST_STEP_STATUS_UNSPECIFIED {
		return "every status"
	}
	return output.StepStatus(s) + " only"
}

// worklistOnMsg takes a page with its counts, and steps the filter.
func worklistOnMsg(c *ctx, l listScreen, msg tea.Msg) (listScreen, tea.Cmd, bool) {
	switch msg := msg.(type) {
	case stepsPageMsg:
		p := wlParamsOf(l)
		if msg.page.gen == l.gen {
			p.counts = msg.counts
			l.params = p
		}
		next, cmd := l.page(c, msg.page)
		nl, _ := next.(listScreen)
		return nl, cmd, true
	case eventSeenMsg:
		// The line of what happened is kept for the pane; the list reads
		// its rows again as every list does on an event.
		if line := output.WorklistEventLine(msg.ev); line != "" {
			p := wlParamsOf(l)
			if t := msg.ev.GetTime(); t.IsValid() {
				line = output.Moment(t.AsTime(), c.loc) + " " + line
			}
			p.latest = append([]string{line}, p.latest...)
			if len(p.latest) > maxWorklistLines {
				p.latest = p.latest[:maxWorklistLines]
			}
			l.params = p
		}
		self := l.onMsg
		l.onMsg = nil
		next, cmd := l.update(c, msg)
		nl, _ := next.(listScreen)
		nl.onMsg = self
		return nl, cmd, true
	case wlFilterMsg:
		p := wlParamsOf(l)
		at := 0
		for i, s := range worklistStatuses {
			if s == p.status {
				at = i
			}
		}
		p.status = worklistStatuses[(at+1)%len(worklistStatuses)]
		l.params = p
		nl, cmd := l.start(c)
		return nl, tea.Batch(cmd, say("the worklist shows "+filterWords(p.status))), true
	}
	return l, nil, false
}

// worklistPane says under the list what the selected step is, how many steps
// are at each status, and what the keys do.
func worklistPane(c *ctx, l listScreen, sel *row) []string {
	p := wlParamsOf(l)
	ps := []pair{{"Shown", filterWords(p.status) + " (tab, then status shown, changes it)"}, {"Steps", countsText(p.counts)}}
	title := "worklist"
	if sel != nil {
		s, _ := sel.ref.(*v1.WorklistStep)
		title = s.GetId()
		when := "withheld: only an operator whose key is not masked is told when it was made and leaves"
		if s.GetRemoveTime().IsValid() {
			when = "made " + listTime(s.GetCreateTime(), c.loc) + ", removed " + whenText(c, s.GetRemoveTime())
		}
		ps = append(ps, pair{"Step", output.StepStatus(s.GetStatus()) + ", " + clean(s.GetModality()) + " on " + output.Stations(s.GetStationAeTitles()) +
			", arrived " + yesNoWord(s.GetArrived())}, pair{"Times", when})
	}
	ps = append(ps, pair{"Values", "never in this list; choose values to see one step's, as an operator whose key is not masked"})
	for i, line := range p.latest {
		label := "Before"
		if i == 0 {
			label = "Latest"
		}
		ps = append(ps, pair{label, line})
	}
	return paneCard(c, l.paneRoom(c), title, ps)
}

// newWorklist makes a tenant's worklist screen: its steps without their
// values, filtered by status, followed from the tenant's events.
func newWorklist(c *ctx, tenant string) (screen, tea.Cmd) {
	l := newList(c, topicWorklist, "Worklist of "+clean(tenant), []column{{"STEP ID", 7, 28}, {"STATUS", 9, 14}, {"MODALITY", 8, 8},
		{"STATIONS", 8, 30}, {"ARRIVED", 7, 7}, {"MADE", 10, 19}, {"REMOVED AT", 10, 19}},
		"no step: a platform schedules one as its order is placed (a makes one here from its DICOM JSON)")
	l.params = wlParams{}
	l.live = true
	l.watch = tenant
	l.watchTypes = worklistEvents
	l.crumbText = "worklist"
	l.openWhat = "step"
	l.cmdOf = func(l listScreen) string {
		cmd := "nopacs worklist list " + clean(tenant)
		if st := wlParamsOf(l).status; st != v1.WorklistStepStatus_WORKLIST_STEP_STATUS_UNSPECIFIED {
			cmd += " --status " + statusFlag(st)
		}
		return cmd + "     (tab, then status shown, changes it)"
	}
	l.paneRows, l.pane = 9, worklistPane
	l.onMsg = worklistOnMsg
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd {
		return stepsPage(c, l.id, l.gen, token, tenant, wlParamsOf(l).status)
	}
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		s, _ := r.ref.(*v1.WorklistStep)
		return push(newStepDetail(c, tenant, s), nil)
	}
	l.actions = append([]action{
		{key: "f", help: "status shown", do: func(_ *ctx, self screen, _ any) tea.Cmd {
			id := self.sid()
			return func() tea.Msg { return deliverMsg{to: id, msg: wlFilterMsg{}} }
		}},
		{key: "a", help: "schedule", need: v1.Role_ROLE_WRITER, do: func(c *ctx, _ screen, _ any) tea.Cmd {
			return newStepFieldsFlow(c, tenant)
		}},
		{key: "J", help: "schedule from DICOM JSON", need: v1.Role_ROLE_WRITER, do: func(c *ctx, _ screen, _ any) tea.Cmd {
			return push(newStepForm(c, tenant, nil), nil)
		}},
	}, stepActions(tenant, true)...)
	l.actions = allowed(c, tenant, l.actions)
	nl, cmd := l.start(c)
	return nl, cmd
}

// stepActions are the keys that act on one step, on its row or its screen:
// change and cancel (writer), and show its values (operator, never a masked
// key, since they are a patient's originals).
func stepActions(tenant string, onRow bool) []action {
	act := func(key, help, group string, need v1.Role, plain bool, do func(c *ctx, s *v1.WorklistStep) tea.Cmd) action {
		return action{key: key, help: help, group: group, needsRow: onRow, need: need, plain: plain, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			s, _ := ref.(*v1.WorklistStep)
			if s == nil {
				return nil
			}
			return do(c, s)
		}}
	}
	pop := 1
	if !onRow {
		pop = 2
	}
	return []action{
		act("v", "show values", "Open", v1.Role_ROLE_OPERATOR, true, func(c *ctx, s *v1.WorklistStep) tea.Cmd {
			sc, cmd := newStepValues(c, tenant, s.GetId())
			return push(sc, cmd)
		}),
		act("c", "change", "Change", v1.Role_ROLE_WRITER, false, func(c *ctx, s *v1.WorklistStep) tea.Cmd {
			if stepOver(s) {
				return say("step " + clean(s.GetId()) + " is " + output.StepStatus(s.GetStatus()) + ": it is changed no more")
			}
			f := newStepForm(c, tenant, s)
			f.pop = pop
			return push(f, nil)
		}),
		act("x", "cancel", "Change", v1.Role_ROLE_WRITER, false, func(c *ctx, s *v1.WorklistStep) tea.Cmd {
			return push(newCancelStep(c, tenant, s.GetId(), pop), nil)
		}),
	}
}

// stepOver says whether a step is changed no more: completed, discontinued
// or canceled.
func stepOver(s *v1.WorklistStep) bool {
	switch s.GetStatus() {
	case v1.WorklistStepStatus_WORKLIST_STEP_STATUS_COMPLETED, v1.WorklistStepStatus_WORKLIST_STEP_STATUS_DISCONTINUED,
		v1.WorklistStepStatus_WORKLIST_STEP_STATUS_CANCELED:
		return true
	}
	return false
}

// newStepDetail makes the screen of one step without its values.
func newStepDetail(c *ctx, tenant string, s *v1.WorklistStep) screen {
	d := detailScreen{base: base{c.newID()}, heading: "Step " + clean(s.GetId()), ref: s, topic: topicWorklist}
	d.crumbText = s.GetId()
	d.cmd = "nopacs worklist list " + clean(tenant) + "     (show values: nopacs worklist show " + clean(tenant) + " " + clean(s.GetId()) + ")"
	d.panels = func(c *ctx, ref any) []panelSpec {
		s, _ := ref.(*v1.WorklistStep)
		when := []pair{{"Made", whenText(c, s.GetCreateTime())}, {"Changed", whenText(c, s.GetUpdateTime())}, {"Removed at", whenText(c, s.GetRemoveTime())}}
		if !s.GetRemoveTime().IsValid() {
			when = append(when, pair{"Note", "when it was made and when it leaves are told only to an operator whose key is not masked"})
		}
		return []panelSpec{
			rowsPanel(c, "Step", []pair{{"Status", output.StepStatus(s.GetStatus())}, {"Modality", s.GetModality()},
				{"Stations", output.Stations(s.GetStationAeTitles())}, {"Arrived", arrivedWords(s)}}),
			rowsPanel(c, "When", when),
		}
	}
	d.actions = allowed(c, tenant, stepActions(tenant, false))
	return d
}

// arrivedWords says whether the step's study has arrived.
func arrivedWords(s *v1.WorklistStep) string {
	if s.GetArrived() {
		return "yes: the first reception of its study has settled"
	}
	return "not yet"
}

// stepValues is a step read with its values.
type stepValues struct {
	id   string
	step *v1.WorklistStep
}

// newStepValues makes the screen that reads one step with its values and
// shows them under a warning: they are a patient's, as the order holds them.
// The read is audited by the server; nothing of it is kept once the screen
// is left.
func newStepValues(c *ctx, tenant, id string) (screen, tea.Cmd) {
	d := detailScreen{base: base{c.newID()}, heading: "Values of step " + clean(id), ref: stepValues{id: id}, topic: topicWorklist, loading: true}
	d.crumbText = "values"
	d.cmd = "nopacs worklist show " + clean(tenant) + " " + clean(id)
	d.panels = func(c *ctx, ref any) []panelSpec {
		v, _ := ref.(stepValues)
		warn := rowsPanel(c, "Warning", nil, func(inner int) []string {
			return dotted(c, toneBad, "these are a patient's values as the order holds them, not de-identified; do not copy them anywhere else. "+
				"The read is in the tenant's audit log.", inner)
		})
		warn.wide = true
		if v.step == nil {
			return []panelSpec{warn}
		}
		s := v.step
		attrs := rowsPanel(c, "Attributes (DICOM JSON)", nil, func(inner int) []string { return wrap(clean(s.GetAttributes()), inner) })
		attrs.wide = true
		return []panelSpec{warn,
			rowsPanel(c, "Step", []pair{{"Status", output.StepStatus(s.GetStatus())}, {"Modality", s.GetModality()},
				{"Stations", output.Stations(s.GetStationAeTitles())}, {"Scheduled", strings.TrimSpace(s.GetScheduledStartDate() + " " + s.GetScheduledStartTime())},
				{"Arrived", arrivedWords(s)}, {"Removed at", whenText(c, s.GetRemoveTime())}}),
			rowsPanel(c, "Study", []pair{{"Study Instance UID", s.GetStudyInstanceUid()}}),
			attrs,
		}
	}
	cl := c.client
	d.refetch = func(c *ctx, owner int, _ any) tea.Cmd {
		return c.call(owner, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "worklist show", func(ctx context.Context) (*v1.GetStepResponse, error) {
				return cl.Worklist.GetStep(ctx, &v1.GetStepRequest{Tenant: tenant, Id: id})
			})
			return answer(res, err, func(r *v1.GetStepResponse) tea.Msg { return detailMsg{ref: stepValues{id: id, step: r.GetStep()}} })
		})
	}
	return d, d.refetch(c, d.id, nil)
}

// The labels of the step form's fields.
const (
	lblStepDoc  = "Document"
	lblStepFile = "Or a file"
)

// readStepFile reads a step's DICOM JSON from a file the person names, under
// the rule the command line's --file follows: at most a step's 32 KiB.
func readStepFile(path string) (string, error) {
	f, err := os.Open(path) // #nosec G304 -- the person names the step to read.
	if err != nil {
		return "", fault.Wrap(fault.Invalid, err, "cannot read the file "+path)
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, maxStepBytes+1))
	if err != nil {
		return "", fault.Wrap(fault.Invalid, err, "cannot read the file "+path)
	}
	if len(b) > maxStepBytes {
		return "", fault.New(fault.Invalid, "a step is at most 32 KiB of DICOM JSON")
	}
	return string(b), nil
}

// stepDocument is the DICOM JSON a step form holds: the document typed or
// pasted, or the file named, one of the two.
func stepDocument(f formScreen) (string, error) {
	doc, path := f.valueOf(lblStepDoc), f.valueOf(lblStepFile)
	switch {
	case doc != "" && path != "":
		return "", fault.New(fault.Invalid, "give the document or a file, not both")
	case path != "":
		return readStepFile(path)
	case doc == "":
		return "", fault.New(fault.Invalid, "paste or type the step's DICOM JSON, or name a file that holds it")
	case len(doc) > maxStepBytes:
		return "", fault.New(fault.Invalid, "a step is at most 32 KiB of DICOM JSON")
	}
	return doc, nil
}

// stepDocRows is how many lines the document field takes: more where the
// terminal has them.
func stepDocRows(c *ctx) int {
	return max(min(c.bodyHeight()-14, 8), 2)
}

// newStepForm asks for a step's DICOM JSON, pasted or typed, or a file that
// holds it, then makes the step (old nil) or replaces old's attributes whole.
func newStepForm(c *ctx, tenantName string, old *v1.WorklistStep) formScreen {
	heading, verb, cmd := "Schedule a step in "+clean(tenantName)+" from DICOM JSON", "schedule", "nopacs worklist create "+clean(tenantName)+" --file STEP.json"
	intro := []string{
		"A step is the attributes of PS3.4 Table K.6-1 as DICOM JSON (PS3.18 F.2): Patient's Name, Patient ID, Requested Procedure ID, and one Scheduled Procedure Step Sequence item with the Modality, the Scheduled Station AE Titles, the start date and time and the SPS ID.",
		"These are a patient's values, kept sealed and answered to the modality and to an operator only. One with no Study Instance UID is given one.",
	}
	if old != nil {
		heading, verb = "Change step "+clean(old.GetId()), "replace"
		cmd = "nopacs worklist update " + clean(tenantName) + " " + clean(old.GetId()) + " --file STEP.json"
		intro = append([]string{"The document given replaces the step's attributes whole; its status and its place in the worklist stay."}, intro...)
	}
	f := formScreen{
		base:    base{c.newID()},
		heading: heading,
		intro:   intro,
		fields: []formField{
			documentField(lblStepDoc, "paste or type the DICOM JSON here (line breaks become spaces); or leave it empty and name a file", maxStepBytes, stepDocRows(c)),
			{label: lblStepFile, hint: "a path on this computer, read as the command line's --file reads it: at most 32 KiB"},
		},
		verb:    verb,
		refusal: true,
		cmd:     cmd,
		topic:   topicWorklist,
	}
	cl := c.client
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		doc, err := stepDocument(f)
		if err != nil {
			return nil, err
		}
		if old != nil {
			id := old.GetId()
			return c.call(f.id, func(ctx context.Context) tea.Msg {
				res, err := client.Call(ctx, cl, "worklist update", func(ctx context.Context) (*v1.UpdateStepResponse, error) {
					return cl.Worklist.UpdateStep(ctx, &v1.UpdateStepRequest{Tenant: tenantName, Id: id, Attributes: doc})
				})
				return answer(res, err, func(r *v1.UpdateStepResponse) tea.Msg {
					return actionDoneMsg{note: "step " + clean(r.GetStep().GetId()) + " changed: " + clean(r.GetStep().GetModality()) + " on " +
						output.Stations(r.GetStep().GetStationAeTitles()), seek: r.GetStep().GetId()}
				})
			}), nil
		}
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "worklist create", func(ctx context.Context) (*v1.CreateStepResponse, error) {
				return cl.Worklist.CreateStep(ctx, &v1.CreateStepRequest{Tenant: tenantName, Attributes: doc})
			})
			return answer(res, err, func(r *v1.CreateStepResponse) tea.Msg {
				// The Study Instance UID is the order's value: it stays out of
				// the bottom line, which any passer-by reads; v shows it.
				note := "step " + clean(r.GetStep().GetId()) + " scheduled: " + clean(r.GetStep().GetModality()) + " on " + output.Stations(r.GetStep().GetStationAeTitles())
				return actionDoneMsg{note: note, seek: r.GetStep().GetId()}
			})
		}), nil
	}
	return f
}

// newCancelStep asks for the step's id to be typed, then cancels it: no
// modality is answered it again.
func newCancelStep(c *ctx, tenant, id string, pop int) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Cancel step " + clean(id),
		intro: []string{
			"A canceled step is answered to no modality again, and removed with its values worklist.keep later. A step completed or discontinued cannot be canceled.",
		},
		fields:   []formField{{label: "Type the step", hint: id}},
		want:     id,
		confirms: true,
		verb:     "cancel it",
		pop:      pop,
		refusal:  true,
		cmd:      "nopacs worklist cancel " + clean(tenant) + " " + clean(id),
		topic:    topicWorklist,
	}
	cl := c.client
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "worklist cancel", func(ctx context.Context) (*v1.CancelStepResponse, error) {
				return cl.Worklist.CancelStep(ctx, &v1.CancelStepRequest{Tenant: tenant, Id: id})
			})
			return answer(res, err, func(r *v1.CancelStepResponse) tea.Msg {
				return actionDoneMsg{note: "step " + clean(id) + " is " + output.StepStatus(r.GetStep().GetStatus()), seek: id}
			})
		}), nil
	}
	return f
}
