// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file holds what is done with a failed reception, run again or its
// files discarded, and the screen that says how a study arrived: each of its
// receptions in order, with what each archived.

// receptionFailed says whether a reception failed and still holds its files,
// so it may be run again or discarded.
func receptionFailed(rc *v1.Reception) bool {
	return rc.GetStep() == v1.ReceptionStep_RECEPTION_STEP_FAILED && rc.GetDiscardTime() == nil && rc.GetRetryReception() == ""
}

// receptionActions are the keys that run a failed reception again or discard
// its files, on its row or its screen; both are an operator's.
func receptionActions(tenant string, onRow bool) []action {
	pop := 1
	if !onRow {
		pop = 2
	}
	return []action{
		{key: "r", help: "retry", group: "Failed", needsRow: onRow, need: v1.Role_ROLE_OPERATOR, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			rc, _ := ref.(*v1.Reception)
			if !receptionFailed(rc) {
				return say("only a failed reception that still holds its files is run again; this one is " + output.ReceptionStep(rc.GetStep()))
			}
			return withChoices(c, tenant, "Retry reception "+clean(rc.GetId()), "nopacs reception retry "+clean(tenant)+" "+clean(rc.GetId()),
				choiceWant{receivers: true}, func(c *ctx, set choiceSet) screen { return newRetryReception(c, tenant, rc, set, pop) })
		}},
		{key: "d", help: "discard", group: "Failed", needsRow: onRow, need: v1.Role_ROLE_OPERATOR, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			rc, _ := ref.(*v1.Reception)
			if !receptionFailed(rc) {
				return say("only a failed reception that still holds its files is discarded; this one is " + output.ReceptionStep(rc.GetStep()))
			}
			return push(newDiscardReception(c, tenant, rc.GetId(), pop), nil)
		}},
	}
}

// newRetryReception asks which receiver a failed reception's files run by,
// then runs them again; the new reception's screen opens after.
func newRetryReception(c *ctx, tenant string, rc *v1.Reception, set choiceSet, pop int) screen {
	id := rc.GetId()
	origin := originReceiver + " (" + orWords(rc.GetReceiver(), "removed") + ")"
	receivers := []pickItem{{word: origin, desc: "the receiver it came to, as it is configured now"}}
	for _, it := range set.picks[pickReceiver] {
		if it.word != rc.GetReceiver() && slices.Contains(set.receivers, it.word) {
			receivers = append(receivers, it)
		}
	}
	f := formScreen{
		base:    base{c.newID()},
		heading: "Retry reception " + clean(id),
		intro: []string{
			"Its files are run again as a new reception, from complete through every step, once the cause is mended: " + orWords(rc.GetFailure(), "see its screen") + ".",
			"The failed reception stays as it was and names the new one. Its receiver's configuration (storage, naming, de-identification) applies; choose another when it was removed.",
		},
		fields:  []formField{pickerField("Receiver", "the receiver whose configuration the files run by", "receiver", receivers, origin)},
		verb:    "retry",
		refusal: true,
		cmd:     "nopacs reception retry " + clean(tenant) + " " + clean(id) + " [--receiver R]",
		topic:   topicReceptions,
	}
	cl := c.client
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		receiver := ""
		if r := f.value(0); !strings.HasPrefix(r, originReceiver) {
			receiver = r
		} else if rc.GetReceiver() == "" {
			return nil, fault.New(fault.Invalid, "the receiver it came to was removed: choose one its files run by")
		}
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "reception retry", func(ctx context.Context) (*v1.RetryReceptionResponse, error) {
				return cl.Receptions.RetryReception(ctx, &v1.RetryReceptionRequest{Tenant: tenant, Id: id, Receiver: receiver})
			})
			return answer(res, err, func(r *v1.RetryReceptionResponse) tea.Msg { return retriedMsg{retry: r.GetRetry()} })
		}), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(retriedMsg)
		if !ok {
			return f, nil, false
		}
		next := newReceptionDetail(c, tenant, m.retry)
		return f, backThen(pop, "reception "+clean(id)+" runs again as "+clean(m.retry.GetId()), push(next, nil)), true
	}
	return f
}

// retriedMsg is the answer of a retry: the reception that runs the files
// again.
type retriedMsg struct{ retry *v1.Reception }

// newDiscardReception asks for the reception's id typed and a reason, then
// removes its files that were not archived; it stays failed, with the reason.
func newDiscardReception(c *ctx, tenant, id string, pop int) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Discard reception " + clean(id),
		intro: []string{
			"This removes the files of the failed reception that were not archived, for good. The reception stays failed, with the reason and the time on its record; it can no longer be run again.",
		},
		fields:   []formField{{label: "Type the id", hint: id}, {label: lblReason, hint: "why, kept with the reception"}},
		want:     id,
		confirms: true,
		verb:     "discard",
		pop:      pop,
		refusal:  true,
		cmd:      "nopacs reception discard " + clean(tenant) + " " + clean(id) + " --reason TEXT --yes",
	}
	cl := c.client
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		reason := f.value(1)
		if reason == "" {
			return nil, fault.New(fault.Invalid, "say why the files are discarded")
		}
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "reception discard", func(ctx context.Context) (*v1.DiscardReceptionResponse, error) {
				return cl.Receptions.DiscardReception(ctx, &v1.DiscardReceptionRequest{Tenant: tenant, Id: id, Reason: reason})
			})
			return answer(res, err, func(*v1.DiscardReceptionResponse) tea.Msg {
				return actionDoneMsg{note: "the files of reception " + clean(id) + " that were not archived are discarded"}
			})
		}), nil
	}
	return f
}

// newReceptionDetail makes the screen of one reception, with the keys that
// run a failed one again or discard its files.
func newReceptionDetail(c *ctx, tenant string, rc *v1.Reception) detailScreen {
	d := detailScreen{base: base{c.newID()}, heading: "Reception " + clean(rc.GetId()), ref: rc, panels: func(c *ctx, ref any) []panelSpec {
		rc, _ := ref.(*v1.Reception)
		return receptionPanels(c, rc)
	}}
	d.topic = topicReceptions
	d.cmd = "nopacs reception show " + clean(tenant) + " " + clean(rc.GetId())
	cl := c.client
	d.refetch = func(c *ctx, owner int, ref any) tea.Cmd {
		rc, _ := ref.(*v1.Reception)
		return c.call(owner, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "reception show", func(ctx context.Context) (*v1.GetReceptionResponse, error) {
				return cl.Receptions.GetReception(ctx, &v1.GetReceptionRequest{Tenant: tenant, Id: rc.GetId()})
			})
			return answer(res, err, func(r *v1.GetReceptionResponse) tea.Msg { return detailMsg{ref: r.GetReception()} })
		})
	}
	d.actions = allowed(c, tenant, receptionActions(tenant, false))
	return d
}

// ingest is how a study arrived, as the server answered it.
type ingest struct {
	patient, study string
	res            *v1.GetStudyIngestResponse
}

// newStudyIngest makes the screen that says how a study arrived: each
// reception of its study in order, by which receiver, how far it went and
// what it archived, and whether the study has settled.
func newStudyIngest(c *ctx, tenant, patient, study string) (screen, tea.Cmd) {
	d := detailScreen{base: base{c.newID()}, heading: "How " + clean(patient) + "/" + clean(study) + " arrived", ref: ingest{patient: patient, study: study}, loading: true}
	d.topic = topicReceptions
	d.crumbText = "arrivals"
	d.cmd = "nopacs study ingest " + clean(tenant) + " " + clean(patient) + "/" + clean(study)
	d.panels = ingestPanels
	cl := c.client
	d.refetch = func(c *ctx, owner int, _ any) tea.Cmd {
		return c.call(owner, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "study ingest", func(ctx context.Context) (*v1.GetStudyIngestResponse, error) {
				return cl.Receptions.GetStudyIngest(ctx, &v1.GetStudyIngestRequest{Tenant: tenant, PatientLabel: patient, StudyLabel: study})
			})
			return answer(res, err, func(r *v1.GetStudyIngestResponse) tea.Msg {
				return detailMsg{ref: ingest{patient: patient, study: study, res: r}}
			})
		})
	}
	d.actions = []action{{key: "o", help: "open a reception", group: "Open", do: func(c *ctx, _ screen, ref any) tea.Cmd {
		in, _ := ref.(ingest)
		arrivals := in.res.GetArrivals()
		switch len(arrivals) {
		case 0:
			return nil
		case 1:
			rd := newReceptionDetail(c, tenant, &v1.Reception{Id: arrivals[0].GetReception()})
			rd.loading = true
			return push(rd, rd.refetch(c, rd.id, rd.ref))
		}
		return push(newPickArrival(c, tenant, in), nil)
	}}}
	return d, d.refetch(c, d.id, nil)
}

// newPickArrival asks which arrival of a study to open, the last one
// chosen first: a study that came in several receptions has one to open for
// each, and the one that failed or held files is often not the last.
func newPickArrival(c *ctx, tenant string, in ingest) screen {
	arrivals := in.res.GetArrivals()
	words := make([]string, len(arrivals))
	for i, a := range arrivals {
		words[i] = "arrival " + itoa(int64(a.GetArrival())) + ": " + clean(a.GetReception()) + ", by " + orWords(clean(a.GetReceiver()), "a removed receiver") + ", " + output.ReceptionStep(a.GetStep())
	}
	f := formScreen{
		base:    base{c.newID()},
		heading: "Open an arrival of " + clean(in.patient) + "/" + clean(in.study),
		intro:   []string{"Each arrival is one reception of the study's Study Instance UID; left and right choose which to open."},
		fields:  []formField{{label: "Arrival", choices: words, sel: len(words) - 1}},
		verb:    "open",
		topic:   topicReceptions,
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		rd := newReceptionDetail(c, tenant, &v1.Reception{Id: arrivals[f.fields[0].sel].GetReception()})
		rd.loading = true
		return func() tea.Msg { return replaceMsg{s: rd, cmd: rd.refetch(c, rd.id, rd.ref)} }, nil
	}
	return f
}

// mppsWords says what a study's latest MPPS (PS3.4 Annex F) said and how much
// of it has arrived: a platform that receives MPPS waits for the study to
// be complete by it; empty when nothing is known.
func mppsWords(m *v1.MppsSummary) string {
	switch m.GetState() {
	case v1.MppsState_MPPS_STATE_NONE:
		return "none names the study: it is complete when it settles (its quiet period)"
	case v1.MppsState_MPPS_STATE_IN_PROGRESS:
		return "in progress: " + num(m.GetArrived()) + " of " + num(m.GetExpected()) + " instance(s) it names arrived so far" + droppedWords(m.GetDropped())
	case v1.MppsState_MPPS_STATE_COMPLETED:
		return "completed: " + num(m.GetArrived()) + " of " + num(m.GetExpected()) + " instance(s) it names arrived; the event study-completed says when every one is archived or quarantined" + droppedWords(m.GetDropped())
	case v1.MppsState_MPPS_STATE_DISCONTINUED:
		return "discontinued: " + num(m.GetArrived()) + " of " + num(m.GetExpected()) + " instance(s) it names arrived" + droppedWords(m.GetDropped())
	}
	return ""
}

// ingestPanels draws how a study arrived: whether its study settled, then
// one panel per arrival.
func ingestPanels(c *ctx, ref any) []panelSpec {
	in, _ := ref.(ingest)
	if in.res == nil {
		return nil
	}
	settled := "yes: no reception of it is still on its way"
	if !in.res.GetSettled() {
		settled = "not yet: a reception of it is still on its way"
	}
	more := ""
	if in.res.GetArrivalsTruncated() {
		more = "the first arrivals are not listed; the command line lists them all"
	}
	// The study's latest MPPS is what its last arrival's summary read.
	var mpps *v1.MppsSummary
	for _, a := range in.res.GetArrivals() {
		if m := a.GetSummary().GetMpps(); m.GetState() != v1.MppsState_MPPS_STATE_UNSPECIFIED {
			mpps = m
		}
	}
	panels := []panelSpec{rowsPanel(c, "Study", []pair{{"Settled", settled}, {"MPPS", mppsWords(mpps)}, {"Arrivals", num(int64(len(in.res.GetArrivals())))},
		{"Note", more}})}
	for _, a := range in.res.GetArrivals() {
		title := "Arrival " + itoa(int64(a.GetArrival()))
		if a.GetFirstArrival() {
			title += " (first)"
		}
		ps := []pair{
			{"Reception", a.GetReception()},
			{"Receiver", a.GetReceiver()},
			{"Step", output.ReceptionStep(a.GetStep())},
			{"Files", receptionFiles(a.GetCounts())},
			{"Started", whenText(c, a.GetStartTime())},
			{"Ended", whenText(c, a.GetEndTime())},
			{"Failure", a.GetFailure()},
			{"Retry of", a.GetRetryOf()},
		}
		sum := a.GetSummary()
		if p := sum.GetProfile(); p != "" {
			ps = append(ps, pair{"Profile", p + "@" + itoa(int64(sum.GetProfileVersion()))})
		}
		for _, s := range sum.GetSeries() {
			ps = append(ps, pair{"Series " + s.GetLabel(), num(s.GetInstancesArchivedNow()) + " archived now, " + num(s.GetInstancesInSeriesNow()) + " in the series, " + output.Human(s.GetBytes())})
		}
		if m := sum.GetMpps(); m.GetState() != v1.MppsState_MPPS_STATE_UNSPECIFIED {
			ps = append(ps, pair{"MPPS", mppsWords(m)})
		}
		if n := len(sum.GetQuarantined()); n > 0 {
			ps = append(ps, pair{"Quarantined", plural(n, "reason") + " of holding; the quarantine screen lists the files"})
		}
		panels = append(panels, rowsPanel(c, title, ps))
	}
	return panels
}

// newReceptionList makes the list of a tenant's receptions, newest first.
func newReceptionList(c *ctx, tenant string) (screen, tea.Cmd) {
	return newReceptionListOf(c, tenant, "")
}

// newReceptionListOf makes the list of a tenant's receptions, newest first,
// of one receiver when one is named: the server filters them, so a node with
// few receptions among many shows all of its own, not only those on the first
// pages.
func newReceptionListOf(c *ctx, tenant, receiver string) (screen, tea.Cmd) {
	heading, empty := "Receptions of "+clean(tenant), "no reception yet"
	if receiver != "" {
		heading, empty = "Receptions of "+clean(tenant)+" by "+clean(receiver), "receiver "+clean(receiver)+" has no reception yet"
	}
	l := newList(c, topicReceptions, heading, []column{{"ID", 8, 26}, {"RECEIVER", 8, 40}, {"STEP", 8, 12},
		{"RECEIVED", 8, 8}, {"ARCHIVED", 8, 8}, {"QUARANTINED", 11, 11}, {"STARTED", 8, 19}},
		empty)
	l.live = true
	l.watch = tenant
	l.crumbText = "receptions"
	l.cmd = "nopacs reception list " + clean(tenant)
	if receiver != "" {
		l.cmd += " --receiver " + clean(receiver)
	}
	l.paneRows, l.pane = 7, receptionPane
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd {
		return receptionsPage(c, l.id, l.gen, token, tenant, receiver)
	}
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		rc, _ := r.ref.(*v1.Reception)
		return push(newReceptionDetail(c, tenant, rc), nil)
	}
	l.actions = allowed(c, tenant, receptionActions(tenant, true))
	nl, cmd := l.start(c)
	return nl, cmd
}

// receptionPanels are the panels of a reception.
func receptionPanels(c *ctx, rc *v1.Reception) []panelSpec {
	n := rc.GetCounts()
	bar := meter{"Progress", percentBar(n.GetFilesArchived(), n.GetFilesReceived(), barCells),
		num(n.GetFilesArchived()) + " of " + num(n.GetFilesReceived()) + " files archived", toneNone}
	counts := []pair{{"Received", countAndBytes(n.GetFilesReceived(), n.GetBytesReceived())}, {"Archived", countAndBytes(n.GetFilesArchived(), n.GetBytesArchived())}}
	if n.GetFilesDuplicate() > 0 {
		counts = append(counts, pair{"Duplicate", countAndBytes(n.GetFilesDuplicate(), n.GetBytesDuplicate())})
	}
	if n.GetFilesQuarantined() > 0 {
		counts = append(counts, pair{"Quarantined", countAndBytes(n.GetFilesQuarantined(), n.GetBytesQuarantined())})
	}
	if n.GetFilesReleased() > 0 {
		counts = append(counts, pair{"Released", num(n.GetFilesReleased())})
	}
	discarded := ""
	if rc.GetDiscardReason() != "" {
		discarded = rc.GetDiscardReason()
		if w := whenText(c, rc.GetDiscardTime()); w != "" {
			discarded += ", " + w
		}
	}
	timing := []pair{{"Started", whenText(c, rc.GetStartTime())}, {"Last file", whenText(c, rc.GetLastFileTime())}, {"Ended", whenText(c, rc.GetEndTime())}}
	if rc.GetStartTime() != nil {
		end, label := c.now(), "Open for"
		if rc.GetEndTime() != nil {
			end, label = rc.GetEndTime().AsTime(), "Took"
		}
		timing = append(timing, pair{label, orWords(spanWords(end.Sub(rc.GetStartTime().AsTime())), "under a second")})
	}
	callers := ""
	if len(rc.GetCallingAeTitles()) > 0 {
		callers = joinWords(rc.GetCallingAeTitles())
		if rc.GetCallingAeTitlesTruncated() {
			callers += " and more"
		}
	}
	assoc := ""
	if a := rc.GetAssociations(); a > 0 {
		assoc = num(a)
	}
	return []panelSpec{
		rowsPanel(c, "Files", nil, func(inner int) []string { return measureRows(c, []meter{bar}, counts, inner) }),
		rowsPanel(c, "Steps", []pair{{"Step", output.ReceptionStep(rc.GetStep())}, {"Since", whenText(c, rc.GetStepTime())},
			{"Failure", rc.GetFailure()}, {"Discarded", discarded}, {"Retry of", rc.GetRetryOf()}, {"Retried as", rc.GetRetryReception()}}),
		rowsPanel(c, "Timing", timing),
		rowsPanel(c, "Source", []pair{{"Receiver", rc.GetReceiver()}, {"Calling AE", callers}, {"Associations", assoc},
			{"Patient", rc.GetPatientLabel()}, {"Study", rc.GetStudyLabel()}, {"Storage", rc.GetStorage()}}),
	}
}

// joinWords joins names with commas, each cleaned.
func joinWords(items []string) string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = clean(it)
	}
	return strings.Join(out, ", ")
}
