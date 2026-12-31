// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/upload"
)

// This file is an upload as it runs and after: a live screen with one row
// for each study (sent, answered, what the archive did), then the review,
// which opens a held file, the study in the catalog or the reception's
// record. The recent uploads list opens the same review for a reception
// made earlier.

// uploadTick is how often the live screen draws the upload's progress.
const uploadTick = 500 * time.Millisecond

// recentLimit is how many receptions the recent uploads list reads.
const recentLimit = 50

// upState is what the upload's goroutine writes and the live screen reads:
// the send's progress, the report of the send once it ended, and the
// receptions as the follow reads them.
type upState struct {
	mu         sync.Mutex
	prog       upload.Progress
	sent       *upload.Report
	receptions []upload.Reception
}

// snapshot is a copy of the state.
func (s *upState) snapshot() (upload.Progress, *upload.Report, []upload.Reception) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.prog, s.sent, append([]upload.Reception(nil), s.receptions...)
}

// uploadDoneMsg is the end of an upload: its report, and the error that
// ended it early, if one did.
type uploadDoneMsg struct {
	rep *upload.Report
	err error
}

// uploadLive is the screen of an upload that runs. The upload is a call
// the screen follows, so leaving the screen stops it: the request in
// flight finishes and what was sent stays.
type uploadLive struct {
	base
	m  uploadPlanMsg
	rc upload.Receiver
	st *upState
}

// newUploadLive makes the live screen and starts the upload.
func newUploadLive(c *ctx, m uploadPlanMsg, rc upload.Receiver) (screen, tea.Cmd) {
	s := uploadLive{base: base{c.newID()}, m: m, rc: rc, st: &upState{}}
	st, cl := s.st, c.client
	o := upload.RunOptions{Tenant: m.tenant, Receiver: rc, Caller: m.who,
		Send: upload.SendOptions{OnProgress: func(p upload.Progress) {
			st.mu.Lock()
			st.prog = p
			st.mu.Unlock()
		}},
		OnSent: func(r *upload.Report) {
			st.mu.Lock()
			st.sent = r
			st.mu.Unlock()
		},
		Follow: upload.FollowOptions{OnUpdate: func(rs []upload.Reception) {
			st.mu.Lock()
			st.receptions = rs
			st.mu.Unlock()
		}},
	}
	cmd := c.follow(s.id, func(ctx context.Context) tea.Msg {
		rep, err := upload.Run(ctx, cl, m.store, m.plan, o)
		return uploadDoneMsg{rep: rep, err: err}
	})
	if c.refresh > 0 {
		id := s.id
		cmd = tea.Batch(cmd, tea.Tick(uploadTick, func(time.Time) tea.Msg { return tickMsg{to: id} }))
	}
	return s, cmd
}

// update applies a message: the end opens the review in the screen's place.
func (s uploadLive) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case uploadDoneMsg:
		if msg.rep == nil {
			return s, back(false, "upload stopped: "+fault.Message(msg.err))
		}
		r := newUploadReview(c, s.m.tenant, s.m.dir, msg.rep, msg.err)
		return s, func() tea.Msg { return replaceMsg{s: r} }
	case tickMsg:
		id := s.id
		return s, tea.Tick(uploadTick, func(time.Time) tea.Msg { return tickMsg{to: id} })
	case tea.KeyPressMsg:
		if msg.String() == "esc" {
			return s, back(false, "upload stopped: what was sent stays; the same upload again sends the rest")
		}
	}
	return s, nil
}

// title names the screen.
func (s uploadLive) title(*ctx) string {
	return "Uploading to " + clean(s.m.tenant) + " through " + clean(s.rc.Name)
}

// command is the command of the command line that does the same upload.
func (s uploadLive) command(*ctx) string {
	return uploadCommand(s.m.tenant, s.m.dir, s.rc.Name, false)
}

// helpTopic is the upload's help page.
func (uploadLive) helpTopic() topic { return topicUpload }

// editing is false.
func (uploadLive) editing() bool { return false }

// keys lists the keys.
func (uploadLive) keys() []keyHelp { return []keyHelp{{"esc", "stop and go back"}} }

// view draws the upload's progress: the whole, then one row a study.
func (s uploadLive) view(c *ctx) []string {
	p, sent, recs := s.st.snapshot()
	lines := []string{
		c.st.bold("Receiver:") + " " + clean(s.rc.Name) + ", " + s.rc.Deidentification(),
		"",
	}
	if sent == nil {
		text := fmt.Sprintf("Sending: %d of %d files answered, %s of %s", p.FilesDone, p.FilesTotal, output.Human(p.BytesDone), output.Human(p.BytesTotal))
		if p.Rate > 0 {
			text += ", " + output.Human(int64(p.Rate)) + "/s"
		}
		lines = append(lines, text)
		if p.Waiting != "" {
			lines = append(lines, c.st.faint("waiting: "+clean(p.Waiting)))
		}
	} else {
		t := sent.Totals
		lines = append(lines, fmt.Sprintf("Sent: %d of %d files taken by the server; following what the archive does with them (%s so far)", t.Stored, t.Files, plural(len(recs), "reception")))
	}
	// Receptions are tied to studies by UID only where the receiver keeps
	// the UIDs as sent; a receiver that de-identifies remaps them.
	matchUID := s.rc.AsReceived && !s.m.who.Masked
	rows := [][]string{{"STUDY", "FILES", "SENT", "ANSWER", "ARCHIVE"}}
	byUID := receptionsByStudy(recs, matchUID)
	for i, st := range s.m.plan.Studies {
		if i == maxPlanRows {
			break
		}
		name := upload.StudyDate(st.Date) + " " + orWords(strings.Join(st.Modalities, ","), "-") + " " + st.Description
		done := 0
		if i < len(p.Studies) {
			done = p.Studies[i].Done
		}
		answer := "-"
		if sent != nil && i < len(sent.Studies) {
			answer = studyAnswer(sent.Studies[i])
		} else if i < len(p.Studies) && p.Studies[i].Done > 0 {
			answer = fmt.Sprintf("%d stored", p.Studies[i].Stored)
		}
		rows = append(rows, []string{strings.TrimSpace(name), itoa(int64(len(st.Files))), fmt.Sprintf("%d/%d", done, len(st.Files)), answer, receptionWords(byUID[st.UID])})
	}
	lines = append(lines, "")
	lines = append(lines, sampleTable(c.st, rows, c.w)...)
	if !matchUID && len(recs) > 0 {
		lines = append(lines, "", c.st.bold("Receptions"))
		for _, r := range recs {
			lines = append(lines, trunc(clean(r.ID)+": "+receptionWords([]upload.Reception{r}), c.w))
		}
	}
	lines = append(lines, "", c.st.faint("esc stops it: the request in flight finishes, what was sent stays, and the same upload again sends the rest"))
	var out []string
	for _, l := range lines {
		out = append(out, wrap(l, c.w)...)
	}
	return out
}

// receptionsByStudy groups receptions by their Study Instance UID when they
// can be matched to the plan's studies by it (a receiver that archives as
// received); otherwise none is.
func receptionsByStudy(recs []upload.Reception, match bool) map[string][]upload.Reception {
	out := map[string][]upload.Reception{}
	if !match {
		return out
	}
	for _, r := range recs {
		out[r.StudyUID] = append(out[r.StudyUID], r)
	}
	return out
}

// studyAnswer says what the server's answers took of one study.
func studyAnswer(s upload.StudyReport) string {
	var parts []string
	if s.Stored > 0 {
		parts = append(parts, fmt.Sprintf("%d stored", s.Stored))
	}
	if s.Refused > 0 {
		parts = append(parts, fmt.Sprintf("%d refused", s.Refused))
	}
	if s.Dropped > 0 {
		parts = append(parts, fmt.Sprintf("%d dropped by a rule", s.Dropped))
	}
	if s.Unconfirmed > 0 {
		parts = append(parts, fmt.Sprintf("%d unconfirmed", s.Unconfirmed))
	}
	if s.NotSent > 0 {
		parts = append(parts, fmt.Sprintf("%d not sent", s.NotSent))
	}
	return orWords(strings.Join(parts, ", "), "-")
}

// receptionWords says what the archive did in the receptions of a study:
// each one's step and counts.
func receptionWords(recs []upload.Reception) string {
	if len(recs) == 0 {
		return "-"
	}
	var parts []string
	for _, r := range recs {
		w := r.Step
		var n []string
		if r.Archived > 0 {
			n = append(n, fmt.Sprintf("%d archived", r.Archived))
		}
		if r.Duplicate > 0 {
			n = append(n, fmt.Sprintf("%d duplicate", r.Duplicate))
		}
		if r.Quarantined > 0 {
			n = append(n, fmt.Sprintf("%d held", r.Quarantined))
		}
		if len(n) > 0 {
			w += ": " + strings.Join(n, ", ")
		}
		parts = append(parts, w)
	}
	return strings.Join(parts, "; ")
}

// uploadReview is what the review shows: the report of an upload just
// made, or one reception read back later (rep is nil then).
type uploadReview struct {
	tenant, dir string
	rep         *upload.Report
	err         error
	receptions  []upload.Reception
}

// held are the held files of every reception, with the reception of each.
func (r uploadReview) held() []upload.Held {
	var out []upload.Held
	for _, rc := range r.receptions {
		out = append(out, rc.Held...)
	}
	return out
}

// filed are the receptions that say where their study was filed.
func (r uploadReview) filed() []upload.Reception {
	var out []upload.Reception
	for _, rc := range r.receptions {
		if rc.PatientLabel != "" && rc.StudyLabel != "" {
			out = append(out, rc)
		}
	}
	return out
}

// newUploadReview shows the outcome of an upload just made, err being what
// ended it early, if anything did.
func newUploadReview(c *ctx, tenant, dir string, rep *upload.Report, err error) screen {
	rv := uploadReview{tenant: tenant, dir: dir, rep: rep, err: err, receptions: rep.Receptions}
	d := detailScreen{base: base{c.newID()}, heading: "Upload to " + clean(tenant) + ": review", ref: rv, crumbText: "review",
		cmd: uploadCommand(tenant, dir, rep.Receiver.Name, false), topic: topicUpload}
	d.panels = reviewPanels
	d.actions = allowed(c, tenant, reviewActions(tenant))
	return d
}

// newReceptionReview shows one reception of a STOW-RS receiver read back
// later, by its id: what it archived and the files it holds.
func newReceptionReview(c *ctx, tenant, id string) (screen, tea.Cmd) {
	d := detailScreen{base: base{c.newID()}, heading: "Upload " + clean(id) + ": review", ref: uploadReview{tenant: tenant}, crumbText: id, loading: true,
		cmd: "nopacs reception show " + clean(tenant) + " " + clean(id), topic: topicUpload}
	d.panels = reviewPanels
	cl := c.client
	d.refetch = func(c *ctx, owner int, _ any) tea.Cmd {
		return c.call(owner, func(ctx context.Context) tea.Msg {
			r, err := upload.Review(ctx, cl, tenant, id)
			if err != nil {
				return failMsg{err}
			}
			return detailMsg{ref: uploadReview{tenant: tenant, receptions: []upload.Reception{r}}}
		})
	}
	d.actions = allowed(c, tenant, reviewActions(tenant))
	return d, d.refetch(c, d.id, nil)
}

// reviewPanels draw a review: the outcome and its next step, the studies,
// the files the server did not take, the receptions and the held files.
func reviewPanels(c *ctx, ref any) []panelSpec {
	rv, _ := ref.(uploadReview)
	var specs []panelSpec
	if rep := rv.rep; rep != nil {
		t := rep.Totals
		outcome := "every file sent was archived or is a duplicate: nothing is left to do"
		if t.Dropped > 0 {
			outcome = "every file sent was archived, is a duplicate or was dropped by a rule: nothing is left to do"
		}
		if !rep.Whole() {
			outcome = "needs a decision: see below"
		}
		if rv.err != nil {
			outcome = "stopped early: " + fault.Message(rv.err)
		}
		ps := []pair{
			{"Outcome", outcome},
			{"Receiver", rep.Receiver.Name + ", " + rep.Receiver.Deidentification()},
			{"Sent", fmt.Sprintf("%d of %d files taken by the server (%s); %d left out by the scan", t.Stored, t.Files, output.Human(t.Bytes), t.Skipped)},
		}
		if rep.Followed {
			ps = append(ps, pair{"Archive", fmt.Sprintf("%d archived, %d duplicate, %d held in quarantine", t.Archived, t.Duplicate, t.Quarantined)})
		}
		if n := t.Refused + t.Unconfirmed + t.NotSent; n > 0 {
			ps = append(ps, pair{"Not taken", fmt.Sprintf("%d refused, %d unconfirmed, %d not sent: send them again, or see why below", t.Refused, t.Unconfirmed, t.NotSent)})
		}
		if t.Dropped > 0 {
			ps = append(ps, pair{"Dropped", plural(t.Dropped, "file") + " dropped by a rule of the receiver, not stored; sending again changes nothing. The receiver's rules say why"})
		}
		if rep.TimedOut || t.Pending > 0 {
			ps = append(ps, pair{"Still running", "a reception was still being handled when the follow ended: its record says how it ends"})
		}
		if t.Failed > 0 {
			ps = append(ps, pair{"Failed", plural(t.Failed, "reception") + " failed: open its record to run it again"})
		}
		specs = append(specs, panelSpec{title: "Result", wide: true, lines: func(inner int) []string { return labeledLines(c, ps, inner) }})
		rows := [][]string{{"DATE", "MODALITY", "DESCRIPTION", "FILES", "TAKEN", "DROPPED", "NOT TAKEN"}}
		var issues []string
		for i, s := range rep.Studies {
			if i < maxPlanRows {
				rows = append(rows, []string{upload.StudyDate(s.Date), orWords(strings.Join(s.Modalities, ","), "-"), orWords(s.Description, "-"),
					itoa(int64(s.Files)), itoa(int64(s.Stored)), itoa(int64(s.Dropped)), itoa(int64(s.Refused + s.Unconfirmed + s.NotSent))})
			}
			for _, is := range s.Issues {
				issues = append(issues, is.Path+": "+string(is.Outcome)+", "+is.Detail)
			}
		}
		specs = append(specs, panelSpec{title: "Studies", wide: true, lines: func(inner int) []string { return sampleTable(c.st, rows, inner) }})
		if len(issues) > 0 {
			specs = append(specs, panelSpec{title: "Not taken by the server", wide: true, lines: func(inner int) []string {
				var out []string
				for _, is := range issues {
					out = append(out, hangLines("- ", clean(is), inner)...)
				}
				return out
			}})
		}
	}
	if len(rv.receptions) > 0 {
		specs = append(specs, panelSpec{title: "What the archive did", wide: true, lines: func(inner int) []string {
			var out []string
			for _, r := range rv.receptions {
				text := r.ID + ": " + receptionWords([]upload.Reception{r})
				if r.PatientLabel != "" {
					text += "; filed as " + r.PatientLabel + "/" + r.StudyLabel
				}
				if r.Failure != "" {
					text += "; " + r.Failure
				}
				out = append(out, hangLines("- ", clean(text), inner)...)
			}
			return out
		}})
	}
	if held := rv.held(); len(held) > 0 {
		specs = append(specs, panelSpec{title: "Held in quarantine", wide: true, lines: func(inner int) []string {
			var out []string
			for _, h := range held {
				text := h.ID + ": " + h.Words
				if h.ID == "" {
					text = fmt.Sprintf("%d held: %s", h.Files, h.Words)
				}
				if h.Path != "" {
					text += " (" + h.Path + ")"
				}
				out = append(out, hangLines("- ", clean(text), inner)...)
				out = append(out, hangLines("  ", "next: "+clean(h.Next), inner)...)
			}
			return out
		}})
	}
	return specs
}

// reviewActions are the review's ways on: a held file, the study in the
// catalog, the reception's record, each asking which when there are
// several.
func reviewActions(tenant string) []action {
	return []action{
		{key: "o", help: "open a held file", group: "Open", do: func(c *ctx, _ screen, ref any) tea.Cmd {
			rv, _ := ref.(uploadReview)
			held := rv.held()
			ids := make([]string, len(held))
			for i, h := range held {
				ids[i] = h.ID
			}
			return pickThen(c, "Open a held file", "held file", ids, "no file of this upload is held in quarantine", func(c *ctx, id string) tea.Cmd {
				return openHeldByID(c, tenant, id)
			})
		}},
		{key: "b", help: "browse a study", group: "Open", need: v1.Role_ROLE_READER, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			rv, _ := ref.(uploadReview)
			var refs []string
			for _, r := range rv.filed() {
				refs = append(refs, r.PatientLabel+"/"+r.StudyLabel)
			}
			return pickThen(c, "Browse a study", "study", refs, "no study of this upload was filed yet", func(c *ctx, ref string) tea.Cmd {
				patient, study, _ := strings.Cut(ref, "/")
				return push(newSeriesList(c, tenant, patient, study))
			})
		}},
		{key: "i", help: "open a reception's record", group: "Open", need: v1.Role_ROLE_READER, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			rv, _ := ref.(uploadReview)
			ids := make([]string, len(rv.receptions))
			for i, r := range rv.receptions {
				ids[i] = r.ID
			}
			return pickThen(c, "Open a reception", "reception", ids, "the archive made no reception of this upload", func(c *ctx, id string) tea.Cmd {
				rd := newReceptionDetail(c, tenant, &v1.Reception{Id: id})
				rd.loading = true
				return push(rd, rd.refetch(c, rd.id, rd.ref))
			})
		}},
	}
}

// pickThen does then with the one choice there is, asks which when there
// are several, and says none when there is none.
func pickThen(c *ctx, heading, what string, choices []string, none string, then func(c *ctx, choice string) tea.Cmd) tea.Cmd {
	switch len(choices) {
	case 0:
		return say(none)
	case 1:
		return then(c, choices[0])
	}
	f := formScreen{
		base:    base{c.newID()},
		heading: heading,
		intro:   []string{"Left and right choose the " + what + " to open."},
		fields:  []formField{{label: "Open", choices: choices}},
		verb:    "open",
		topic:   topicUpload,
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		next := then(c, f.value(0))
		return tea.Sequence(back(false, ""), next), nil
	}
	return push(f, nil)
}

// openHeldByID opens a held file's screen, where it is released or
// rejected, and reads the file into it.
func openHeldByID(c *ctx, tenant, id string) tea.Cmd {
	s := newQuarantineDetail(c, tenant, &v1.QuarantinedFile{Id: id})
	d, ok := s.(detailScreen)
	if !ok {
		return push(s, nil)
	}
	cl := c.client
	d.loading = true
	d.refetch = func(c *ctx, owner int, _ any) tea.Cmd {
		return c.call(owner, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "quarantine show", func(ctx context.Context) (*v1.GetQuarantinedFileResponse, error) {
				return cl.Quarantine.GetQuarantinedFile(ctx, &v1.GetQuarantinedFileRequest{Tenant: tenant, Id: id})
			})
			return answer(res, err, func(r *v1.GetQuarantinedFileResponse) tea.Msg { return detailMsg{ref: r.GetFile()} })
		})
	}
	return push(d, d.refetch(c, d.id, d.ref))
}

// newRecentUploads lists the receptions of the tenant's STOW-RS receivers,
// newest first; enter opens the review of one.
func newRecentUploads(c *ctx, tenant string) (screen, tea.Cmd) {
	l := newList(c, topicUpload, "Recent uploads to "+clean(tenant), []column{{"RECEPTION", 9, 26}, {"RECEIVER", 8, 30}, {"STEP", 6, 14}, {"ARCHIVE", 10, 60}, {"STARTED", 19, 25}},
		"no upload yet: a STOW-RS receiver has received nothing")
	l.crumbText = "uploads"
	l.cmd = "nopacs reception list " + clean(tenant) + " --receiver RECEIVER"
	l.openWhat = "review"
	cl, loc := c.client, c.loc
	l.fetch = func(c *ctx, l listScreen, _ string) tea.Cmd {
		gen := l.gen
		return c.call(l.id, func(ctx context.Context) tea.Msg {
			receivers, err := upload.Receivers(ctx, cl, tenant, "")
			if err != nil {
				return failMsg{err}
			}
			recs, err := upload.Recent(ctx, cl, tenant, receivers, recentLimit)
			if err != nil {
				return failMsg{err}
			}
			rows := make([]row, 0, len(recs))
			for _, r := range recs {
				rows = append(rows, row{cells: []string{r.ID, r.Receiver, r.Step, receptionWords([]upload.Reception{r}), r.Started.In(loc).Format(output.TimeLayout)}, ref: r.ID})
			}
			return pageMsg{gen: gen, rows: rows}
		})
	}
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		id, _ := r.ref.(string)
		return push(newReceptionReview(c, tenant, id))
	}
	nl, cmd := l.start(c)
	return nl, cmd
}

// pagesUpload is the help page of uploads.
func pagesUpload() map[topic]helpPage {
	return map[topic]helpPage{
		topicUpload: {
			name: "upload",
			what: []string{
				"An upload sends DICOM files from a folder on this computer into a tenant, through a STOW-RS receiver (PS3.18 10.5) that lists your key. The receiver de-identifies them, or archives them as they are, as it is set up to.",
				"First the headers are read here and nothing is sent: the plan shows each study by its date, modality and description (never a patient's name or id) and every file left out with its reason. Then the files go, two requests at a time, and the live screen follows each study until the archive has decided about it.",
				"The review says what became of every file: archived, a duplicate of one archived before, held in quarantine (open it there to release or reject it), or not taken by the server, with the next step for each.",
			},
			cmds: []keyHelp{
				cmd("nopacs upload <tenant> PATH --dry-run", "the plan alone: what would be sent and what is left out"),
				cmd("nopacs upload <tenant> PATH --report FILE", "the same upload, its report also written to a new file"),
				cmd("nopacs reception list <tenant> --receiver RECEIVER", "the receptions an upload made"),
			},
			more: "docs/use/uploading.md",
		},
	}
}
