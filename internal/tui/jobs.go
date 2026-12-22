// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file builds the screens of a tenant's jobs: the list with a progress
// bar that follows the event feed, one job drawn as panels (its progress as
// bars, its state, what it does, its timing and its failures), a job's
// failures, and the forms that cancel and retry a job.

// jobListScreen is a tenant's jobs, refreshed from its event stream: each job
// event makes the list ask for its first page again, so the progress bars
// follow the archive without a key being pressed. The stream is a call the
// screen does not wait for; leaving the screen stops it.
type jobListScreen struct {
	listScreen
	tenant    string
	following bool
}

// newJobList makes a tenant's jobs list, newest first.
func newJobList(c *ctx, tenant string) (screen, tea.Cmd) {
	return newJobListOf(c, tenant, "")
}

// newJobListOf makes a tenant's jobs list, newest first, of one sender when
// one is named: the server filters them, so a sender's jobs are all found
// however many other jobs come before them.
func newJobListOf(c *ctx, tenant, sender string) (screen, tea.Cmd) {
	heading, empty := "Jobs of "+clean(tenant), "no job yet: tab on a patient, study or series, then send, makes one"
	if sender != "" {
		heading, empty = "Jobs of "+clean(tenant)+" to "+clean(sender), "no job sends to "+clean(sender)+" yet"
	}
	l := newList(c, topicJobs, heading, []column{{"ID", 8, 26}, {"SENDER", 8, 40}, {"SENDS", 8, 40}, {"STATE", 5, 8},
		{"PROGRESS", 22, 28}, {"SENT", 4, 8}, {"REFUSED", 7, 8}, {"CREATED", 8, 19}},
		empty)
	l.live = true
	l.crumbText = "jobs"
	l.cmd = "nopacs job list " + clean(tenant)
	if sender != "" {
		l.cmd += " --sender " + clean(sender)
	}
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd {
		return jobsPage(c, l.id, l.gen, token, tenant, sender)
	}
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		j, _ := r.ref.(*v1.Job)
		s, cmd := newJobDetail(c, tenant, j.GetId())
		return push(s, cmd)
	}
	l.note = func(r row) string {
		j, _ := r.ref.(*v1.Job)
		if j.GetReason() != "" {
			return j.GetId() + " is " + output.JobState(j.GetState()) + ": " + j.GetReason()
		}
		return ""
	}
	l.actions = allowed(c, tenant, []action{
		{key: "n", help: "new import", need: v1.Role_ROLE_OPERATOR, do: func(c *ctx, _ screen, _ any) tea.Cmd {
			return newImportFlow(c, tenant, "")
		}},
		{key: "v", help: "check de-identification", need: v1.Role_ROLE_OPERATOR, do: func(c *ctx, _ screen, _ any) tea.Cmd {
			return newDeidJobFlow(c, tenant, "")
		}},
		{key: "c", help: "cancel", needsRow: true, need: v1.Role_ROLE_OPERATOR, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			j, _ := ref.(*v1.Job)
			return push(newCancelJob(c, tenant, j.GetId()), nil)
		}},
		{key: "r", help: "retry", needsRow: true, need: v1.Role_ROLE_OPERATOR, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			j, _ := ref.(*v1.Job)
			return push(newRetryJob(c, tenant, j.GetId()), nil)
		}},
	})
	nl, cmd := l.start(c)
	return jobListScreen{listScreen: nl, tenant: tenant}, cmd
}

// update applies a message: the first page starts the stream once, an event
// asks for the page again and follows on, a stream that ended follows again
// after a wait; the rest is the list's.
func (s jobListScreen) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case pageMsg:
		next, cmd := s.listScreen.update(c, msg)
		s.listScreen = next.(listScreen)
		if !s.following && s.loaded {
			s.following = true
			return s, tea.Batch(cmd, followJobs(c, s.id, s.tenant, ""))
		}
		return s, cmd
	case jobEventMsg:
		follow := followJobs(c, s.id, s.tenant, msg.cursor)
		if s.loading || c.topID != s.id || c.paused {
			// Under another screen the list only keeps following; it asks for
			// its page again when its own timer fires on top.
			return s, follow
		}
		nl, fetch := s.pinned().reload(c)
		s.listScreen = nl
		return s, tea.Batch(fetch, follow)
	case streamEndedMsg:
		s.following = false
		if c.refresh <= 0 {
			return s, nil
		}
		id := s.id
		return s, tea.Tick(followAgainAfter, func(time.Time) tea.Msg { return followMsg{to: id} })
	case followMsg:
		if s.following {
			return s, nil
		}
		s.following = true
		return s, followJobs(c, s.id, s.tenant, "")
	}
	next, cmd := s.listScreen.update(c, msg)
	if l, ok := next.(listScreen); ok {
		s.listScreen = l
		return s, cmd
	}
	return next, cmd
}

// followMsg tells a screen whose stream ended that its wait is over.
type followMsg struct{ to int }

// jobScreen is one job: its progress as a bar and as counts, refreshed from the
// event stream, with keys that open its failures and cancel or retry it.
type jobScreen struct {
	detailScreen
	tenant string
	cursor string
	// following says a stream is open.
	following bool
}

// newJobDetail makes the screen of one job and asks for it with the position
// of the event feed.
func newJobDetail(c *ctx, tenant, id string) (screen, tea.Cmd) {
	d := detailScreen{base: base{c.newID()}, heading: "Job " + clean(id), ref: &v1.Job{Id: id}, loading: true,
		cmd: "nopacs job show " + clean(tenant) + " " + clean(id)}
	d.panels = func(c *ctx, ref any) []panelSpec {
		j, _ := ref.(*v1.Job)
		return jobPanels(c, tenant, j)
	}
	d.topic = topicJobs
	d.autoRefresh = c.refresh > 0
	d.refetch = func(c *ctx, id int, ref any) tea.Cmd {
		j, _ := ref.(*v1.Job)
		return getJob(c, id, tenant, j.GetId())
	}
	d.actions = jobActions(c, tenant, nil)
	s := jobScreen{detailScreen: d, tenant: tenant}
	return s, loadJob(c, s.id, tenant, id)
}

// jobActions are the keys of a job's screen: its failures, cancel and retry
// for every kind, and for a batch delete its targets, pause and resume. The
// pause is the operator's, the resume the admin's and never a masked key's,
// as the server asks.
func jobActions(c *ctx, tenant string, j *v1.Job) []action {
	acts := []action{
		{key: "f", help: "failures", group: "Open", do: func(c *ctx, _ screen, ref any) tea.Cmd {
			j, _ := ref.(*v1.Job)
			s, cmd := newJobFailureList(c, tenant, j.GetId())
			return push(s, cmd)
		}},
		{key: "c", help: "cancel", group: "Change", need: v1.Role_ROLE_OPERATOR, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			j, _ := ref.(*v1.Job)
			return push(newCancelJob(c, tenant, j.GetId()), nil)
		}},
		{key: "r", help: "retry", group: "Change", need: v1.Role_ROLE_OPERATOR, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			j, _ := ref.(*v1.Job)
			return push(newRetryJob(c, tenant, j.GetId()), nil)
		}},
	}
	if heldByCorrection(j) > 0 {
		// Where the correction that holds the files is purged.
		acts = append(acts, action{key: "o", help: "corrections", group: "Open", do: func(c *ctx, _ screen, _ any) tea.Cmd {
			s, cmd := newCorrectionList(c, tenant)
			return push(s, cmd)
		}})
	}
	if j.GetRetrieve() != nil {
		// A retrieve is never retried: its original UIDs are deleted when it
		// ends, so a new one asks again.
		acts = slices.DeleteFunc(acts, func(a action) bool { return a.key == "r" })
	}
	if j.GetImportJob() != nil {
		acts = append(acts, importActions(tenant)...)
	}
	if j.GetRetrieve() != nil {
		acts = append(acts, retrieveActions(tenant)...)
	}
	if j.GetDeleteBatch() != nil {
		acts = append(acts,
			action{key: "t", help: "targets", group: "Open", need: v1.Role_ROLE_OPERATOR, do: func(c *ctx, _ screen, ref any) tea.Cmd {
				j, _ := ref.(*v1.Job)
				s, cmd := newBatchTargets(c, tenant, j.GetId())
				return push(s, cmd)
			}},
			batchPause(tenant, j))
	}
	if j.GetSend() != nil && !output.JobEnded(j.GetState()) {
		// A send job pauses and resumes for an operator; the key shown is
		// the one that applies now.
		pause := action{key: "p", help: "pause", group: "Change", need: v1.Role_ROLE_OPERATOR, do: func(c *ctx, self screen, ref any) tea.Cmd {
			j, _ := ref.(*v1.Job)
			return pauseJob(c, self.sid(), tenant, j.GetId(), false)
		}}
		if j.GetPaused() {
			pause = action{key: "p", help: "resume", group: "Change", need: v1.Role_ROLE_OPERATOR, plain: true, do: func(c *ctx, self screen, ref any) tea.Cmd {
				j, _ := ref.(*v1.Job)
				return pauseJob(c, self.sid(), tenant, j.GetId(), true)
			}}
		}
		acts = append(acts, pause)
	}
	return allowed(c, tenant, acts)
}

// batchPause is the key that pauses a batch delete, or resumes it while it is
// paused; the pause is the operator's and the resume the admin's, never a
// masked key's, as the server asks. One letter, so the key never moves.
func batchPause(tenant string, j *v1.Job) action {
	if j.GetPaused() {
		return action{key: "p", help: "resume", group: "Change", need: v1.Role_ROLE_ADMIN, plain: true, do: func(c *ctx, self screen, ref any) tea.Cmd {
			j, _ := ref.(*v1.Job)
			return pauseJob(c, self.sid(), tenant, j.GetId(), true)
		}}
	}
	return action{key: "p", help: "pause", group: "Change", need: v1.Role_ROLE_OPERATOR, do: func(c *ctx, self screen, ref any) tea.Cmd {
		j, _ := ref.(*v1.Job)
		return pauseJob(c, self.sid(), tenant, j.GetId(), false)
	}}
}

// update applies a message: the job read starts the stream once; an event of
// this job moves the bar at once, and one that ends the job reads it again for
// its times and reason; an event of another job is passed over; a stream that
// ended follows again after a wait; the rest is the detail screen's.
func (s jobScreen) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case jobPausedMsg:
		s.ref, s.loading = msg.job, false
		s.actions = jobActions(c, s.tenant, msg.job)
		return s, say(msg.note)
	case jobLoadedMsg:
		s.ref, s.loading = msg.job, false
		s.updated = c.now()
		s.actions = jobActions(c, s.tenant, msg.job)
		if !s.following && !output.JobEnded(msg.job.GetState()) {
			s.cursor, s.following = msg.cursor, true
			return s, followJobs(c, s.id, s.tenant, s.cursor)
		}
		return s, nil
	case jobEventMsg:
		s.cursor = msg.cursor
		j, _ := s.ref.(*v1.Job)
		if msg.id != j.GetId() || c.paused {
			return s, followJobs(c, s.id, s.tenant, s.cursor)
		}
		s.updated = c.now()
		moved := &v1.Job{Id: j.GetId(), Kind: j.GetKind(), State: j.GetState(), Counts: msg.counts, Reason: j.GetReason(), CreateTime: j.GetCreateTime(),
			StartTime: j.GetStartTime(), StateTime: j.GetStateTime(), EndTime: j.GetEndTime(), CreatedByKeyId: j.GetCreatedByKeyId(), RetryOf: j.GetRetryOf(), RetryJob: j.GetRetryJob(), Paused: j.GetPaused()}
		if msg.step {
			moved.State = msg.state
		}
		s.ref = moved
		if output.JobEnded(moved.GetState()) {
			// The job has ended: no more events, and a read for its times.
			s.following, s.loading = false, true
			return s, getJob(c, s.id, s.tenant, j.GetId())
		}
		return s, followJobs(c, s.id, s.tenant, s.cursor)
	case streamEndedMsg:
		s.following = false
		if c.refresh <= 0 {
			return s, nil
		}
		id := s.id
		return s, tea.Tick(followAgainAfter, func(time.Time) tea.Msg { return followMsg{to: id} })
	case followMsg:
		j, _ := s.ref.(*v1.Job)
		if s.following || output.JobEnded(j.GetState()) {
			return s, nil
		}
		s.following = true
		return s, followJobs(c, s.id, s.tenant, s.cursor)
	}
	next, cmd := s.detailScreen.update(c, msg)
	if d, ok := next.(detailScreen); ok {
		s.detailScreen = d
		if j, isJob := d.ref.(*v1.Job); isJob {
			s.actions = jobActions(c, s.tenant, j)
		}
		return s, cmd
	}
	return next, cmd
}

// newJobFailureList makes the list of what a job did not send, with the
// instances the peer kept with a warning.
func newJobFailureList(c *ctx, tenant, id string) (screen, tea.Cmd) {
	l := newList(c, topicJobs, "Failures of job "+clean(id), []column{{"SERIES", 8, 40}, {"INSTANCE", 8, 26}, {"WHY", 8, 20}, {"STATUS", 6, 6}, {"DETAIL", 8, 60}, {"TIME", 8, 19}},
		"the job has no failure and no warning")
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd {
		return jobFailuresPage(c, l.id, l.gen, token, tenant, id)
	}
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		f, _ := r.ref.(*v1.JobFailure)
		d := detailScreen{base: base{c.newID()}, heading: "Failure of " + clean(f.GetInstanceId()), ref: f, panels: func(c *ctx, ref any) []panelSpec {
			f, _ := ref.(*v1.JobFailure)
			return failurePanels(c, f)
		}}
		return push(d, nil)
	}
	nl, cmd := l.start(c)
	return nl, cmd
}

// newCancelJob asks for the job's id to be typed, then cancels it: units not
// started end at once and one that is sending ends within a batch.
func newCancelJob(c *ctx, tenant, id string) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Cancel job " + clean(id),
		intro: []string{
			"This ends the job as canceled: what the peer has answered stays counted, and what was not sent can be sent again with retry.",
		},
		fields:   []formField{{label: "Type the id", hint: id}},
		want:     id,
		confirms: true,
		verb:     "cancel",
		pop:      1,
		topic:    topicJobs,
		cmd:      "nopacs job cancel " + clean(tenant) + " " + clean(id),
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) { return cancelJob(c, f.id, tenant, id), nil }
	return f
}

// newRetryJob asks for the job's id to be typed, then makes the job that sends
// what the ended one did not send, to the same sender.
func newRetryJob(c *ctx, tenant, id string) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Retry job " + clean(id),
		intro: []string{
			"This makes a new job that sends the instances this ended job did not send, to the same sender.",
			"The ended job stays as it is and names the new one.",
		},
		fields:   []formField{{label: "Type the id", hint: id}},
		want:     id,
		confirms: true,
		verb:     "retry",
		pop:      1,
		topic:    topicJobs,
		cmd:      "nopacs job retry " + clean(tenant) + " " + clean(id),
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		if id == "" {
			return nil, fault.New(fault.Invalid, "no job")
		}
		return retryJob(c, f.id, tenant, id), nil
	}
	return f
}

// jobKindWord names what kind of work a job is, in a word or two.
func jobKindWord(j *v1.Job) string {
	switch j.GetKind().(type) {
	case *v1.Job_Send:
		return "send"
	case *v1.Job_Deid:
		return "de-identify"
	case *v1.Job_Scrub:
		return "scrub (read every file back)"
	case *v1.Job_Rebuild:
		return "rebuild the catalog"
	case *v1.Job_ImportJob:
		return "import"
	case *v1.Job_Retrieve:
		return "retrieve studies from a node"
	case *v1.Job_Replicate:
		return "copy to a replica"
	case *v1.Job_Repair:
		return "repair from a replica"
	case *v1.Job_Dispose:
		return "retention disposal"
	case *v1.Job_DeleteBatch:
		return "batch delete"
	case *v1.Job_SearchBackfill:
		return "fill the search index"
	case *v1.Job_TopicsBatch:
		return "change topics by search"
	case *v1.Job_DeidCoverage:
		return "de-identification coverage"
	case *v1.Job_Rejection:
		return "apply a rejection note"
	case *v1.Job_QrMove:
		return "answer a C-MOVE"
	case *v1.Job_QrGet:
		return "answer a C-GET"
	case *v1.Job_Transfer:
		return "transfer to another tenant"
	}
	return ""
}

// jobCountWords are the words of a job's two outcomes: those of the command
// line, and for a retrieve the instances archived (or found already held) and
// the files held in quarantine, which is what its counts are.
func jobCountWords(j *v1.Job) (sent, refused string) {
	if j.GetRetrieve() != nil {
		return "archived", "held in quarantine"
	}
	return output.JobCountWords(j)
}

// upperFirst puts the first letter of s in upper case, for a label made of a
// job's count word.
func upperFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// countAndBytes words a count of instances with their size.
func countAndBytes(n, bytes int64) string {
	return num(n) + ", " + output.Human(bytes)
}

// jobPanels are the panels of a job.
func jobPanels(c *ctx, tenant string, j *v1.Job) []panelSpec {
	panels := []panelSpec{
		{title: "Progress", lines: jobProgressLines(c, j)},
		rowsPanel(c, "State", append(jobStatePairs(j), pausedNext(c, tenant, j)...)),
		rowsPanel(c, "What it does", jobWhatPairs(j)),
		rowsPanel(c, "Timing", jobTimingPairs(c, j)),
	}
	cn := output.JobCountsOf(j)
	failed := cn.GetInstancesRefused() + cn.GetInstancesWarned()
	if failed > 0 || j.GetFailuresNotListed() > 0 {
		_, refused := jobCountWords(j)
		ps := []pair{{upperFirst(refused), num(cn.GetInstancesRefused())}, {"With a warning", num(cn.GetInstancesWarned())}}
		if n := j.GetFailuresNotListed(); n > 0 {
			ps = append(ps, pair{"Not listed", num(n) + " past the number a job keeps"})
		}
		ps = append(ps, pair{"See", "choose failures to list each one with the peer's answer"})
		panels = append(panels, rowsPanel(c, "Failures", ps))
	}
	if len(j.GetTallies()) > 0 {
		items := make([]barItem, 0, len(j.GetTallies()))
		for _, t := range j.GetTallies() {
			items = append(items, barItem{clean(t.GetKey()), t.GetCount()})
		}
		panels = append(panels, panelSpec{title: "Tallies", lines: func(int) []string {
			rows := barRows(items, barCells)
			if len(rows) > maxTallies {
				rows = append(rows[:maxTallies], "and "+strconv.Itoa(len(rows)-maxTallies)+" more")
			}
			return rows
		}})
	}
	if n := heldByCorrection(j); n > 0 {
		panels = append(panels, panelSpec{title: "Held by a correction", wide: true, lines: func(inner int) []string {
			var out []string
			for _, p := range []string{
				num(n) + " file(s) were not rewritten: a correction still undoable (such as a relabel) holds them until it is purged.",
				"It is purged when its grace period ends, or at once from the tenant's corrections: choose \"corrections\" below, then the correction, then purge it. Run the re-run again after the purge.",
				"Choose failures to list each file (held_by_correction).",
			} {
				out = append(out, wrap(p, inner)...)
			}
			return out
		}})
	}
	return panels
}

// tallyHeldByCorrection is the tally of a re-run's instances that a
// correction not yet ended holds: a relabel or an edit still undoable keeps its
// target until it is purged, so the job ends partial for them.
const tallyHeldByCorrection = "hold|skipped|correction"

// heldByCorrection counts the files of a job a still-undoable correction held.
func heldByCorrection(j *v1.Job) int64 {
	for _, t := range j.GetTallies() {
		if t.GetKey() == tallyHeldByCorrection {
			return t.GetCount()
		}
	}
	return 0
}

// maxTallies is how many tallies a job's screen draws as bars.
const maxTallies = 8

// jobProgressLines draws a job's progress: a bar of the instances answered
// out of those counted, each outcome with its size, and a bar of the series
// done, the numbers beside every bar.
func jobProgressLines(c *ctx, j *v1.Job) func(inner int) []string {
	return func(inner int) []string {
		cn := output.JobCountsOf(j)
		sent, refused := jobCountWords(j)
		t := toneNone
		if cn.GetInstancesRefused() > 0 {
			t = toneWarn
		}
		unit, warned := "instances", "Warned"
		if j.GetTopicsBatch() != nil {
			unit, warned = "rows", "Unchanged"
		}
		words := "no instance counted yet"
		if j.GetTopicsBatch() != nil {
			words = "no row counted yet"
		}
		switch {
		case cn.GetCountsWithheld():
			// Cleared counts read 0: said withheld, never as none counted.
			words = "counts withheld"
		case cn.GetInstances() > 0:
			words = num(output.JobDone(cn)) + " of " + num(cn.GetInstances()) + " " + unit + " answered"
		}
		meters := []meter{{"Answered", percentBar(output.JobDone(cn), cn.GetInstances(), barCells), words, t}}
		if cn.GetSeries() > 0 {
			meters = append(meters, meter{"Series", percentBar(cn.GetSeriesDone(), cn.GetSeries(), barCells),
				num(cn.GetSeriesDone()) + " of " + num(cn.GetSeries()) + " series done", toneNone})
		}
		var ps []pair
		if cn.GetInstances() > 0 {
			ps = append(ps, pair{upperFirst(sent), countAndBytes(cn.GetInstancesSent(), cn.GetBytesSent())})
			if cn.GetInstancesWarned() > 0 {
				ps = append(ps, pair{warned, countAndBytes(cn.GetInstancesWarned(), cn.GetBytesWarned())})
			}
			ps = append(ps, pair{upperFirst(refused), countAndBytes(cn.GetInstancesRefused(), cn.GetBytesRefused())})
			if !output.JobEnded(j.GetState()) || cn.GetInstancesRemaining() > 0 {
				ps = append(ps, pair{"Remaining", countAndBytes(cn.GetInstancesRemaining(), cn.GetBytesRemaining())})
			}
		}
		lines := measureRows(c, meters, ps, inner)
		if !cn.GetListed() && !output.JobEnded(j.GetState()) {
			lines = append(lines, hangLines("", c.st.faint("still listing the series: the total grows"), inner)...)
		}
		return lines
	}
}

// jobStatePairs are where a job stands: its state, why it ended so, and the
// jobs it was retried from or as.
func jobStatePairs(j *v1.Job) []pair {
	state := output.JobState(j.GetState())
	if j.GetPaused() {
		state = "paused (was " + state + ")"
	}
	return []pair{{"State", state}, {"Reason", j.GetReason()}, {"Retry of", j.GetRetryOf()}, {"Retried as", j.GetRetryJob()},
		{"Made by", makerWords(j.GetCreatedByKeyId(), forwardMaker(j.GetSend()))}}
}

// pausedNext says what a person may do with a paused job, from the keys the
// screen offers this caller: resume where it is allowed, cancel, and, when
// resume is not this key's to give, whose it is. A paused job that says
// nothing looks stuck to the operator who cannot resume it.
func pausedNext(c *ctx, tenant string, j *v1.Job) []pair {
	if !j.GetPaused() || output.JobEnded(j.GetState()) {
		return nil
	}
	var resume, cancel bool
	for _, a := range jobActions(c, tenant, j) {
		resume = resume || a.help == "resume"
		cancel = cancel || a.help == "cancel"
	}
	var words string
	switch {
	case resume && cancel:
		words = "choose resume to go on, or cancel to stop it"
	case resume:
		words = "choose resume to go on"
	case cancel && j.GetDeleteBatch() != nil:
		words = "only an administrator resumes a batch delete; choose cancel to stop it"
	case cancel:
		words = "choose cancel to stop it"
	default:
		return nil
	}
	return []pair{{"Next", words}}
}

// makerWords names what made a record: its key, or, when no key did and the
// server's own work made it (system, such as a receiver's forwarding or the
// retention pass), that work by output.MakerOr, as the command line names it.
func makerWords(keyID, system string) string {
	if keyID == "" && system != "" {
		return output.MakerOr(keyID, system)
	}
	return keyWords(keyID)
}

// forwardMaker names who made a send job that no key made: a receiver's
// forwarding, when the job says which reception it sends; "" for any other.
func forwardMaker(s *v1.SendJob) string {
	if s.GetReception() == "" {
		return ""
	}
	return "receiver " + s.GetReceiver() + " (forwarding)"
}

// passReason is the reason the daily retention pass writes, in its exact form.
var passReason = regexp.MustCompile(`^retention rule [^,]+, due \d{4}-\d{2}-\d{2}$`)

// passMaker names who made a correction that no key made: the retention pass,
// by the form of the reason the server writes; "" for any other reason.
func passMaker(reason string) string {
	if passReason.MatchString(reason) {
		return "retention pass (scheduled)"
	}
	return ""
}

// keyWords names the key that did something, or the server when none did.
func keyWords(id string) string {
	if id == "" {
		return ""
	}
	return "key " + id
}

// jobWhatPairs say what a job works on, by its kind.
func jobWhatPairs(j *v1.Job) []pair {
	ps := []pair{{"Kind", jobKindWord(j)}}
	if s := j.GetSend(); s != nil {
		ps = append(ps, pair{"Sends", output.JobTarget(s)}, pair{"To sender", s.GetSender()})
		if s.GetReception() != "" {
			ps = append(ps, pair{"Forwarded", "from receiver " + s.GetReceiver() + ", reception " + s.GetReception()})
		}
	}
	if ij := j.GetImportJob(); ij != nil {
		ic := ij.GetCounts()
		ps = append(ps, pair{"Imports", ij.GetPath()}, pair{"Receiver", ij.GetReceiver()},
			pair{"Files", num(ic.GetFound()) + " found, " + num(ic.GetHandedIn()) + " handed in, " + num(ic.GetArchived()) + " archived, " +
				num(ic.GetAlreadyHeld()) + " already held, " + num(ic.GetProcessing()) + " in progress"})
	}
	for _, p := range output.ReplicationJobPairs(j) {
		ps = append(ps, pair{p.Label, p.Value})
	}
	if r := j.GetRetrieve(); r != nil {
		ps = append(ps, pair{"Pulls from", "node " + r.GetNode() + " by " + retrieveMethodWord(r.GetMethod())}, pair{"Through", "receiver " + r.GetReceiver()},
			pair{"Studies", num(r.GetStudies())}, pair{"Verifies instances", yesNoWord(r.GetVerifyInstances())}, pair{"Why", r.GetReason()},
			pair{"Report", "choose report to show each study: what the node sent, what arrived, what differs"})
	}
	if sj := j.GetScrub(); sj != nil {
		ps = append(ps, pair{"Scrubs", orWords(sj.GetStorage(), "every storage")},
			pair{"Next", "when it ends, esc, then findings lists each mismatch"})
	}
	if tb := j.GetTopicsBatch(); tb != nil {
		ps = append(ps, pair{"Changes", tb.GetLevel() + " rows"}, pair{"Search", orWords(tb.GetQuery(), "every row of the level")},
			pair{"Adds", orWords(strings.Join(tb.GetAdd(), ", "), "-")}, pair{"Removes", orWords(strings.Join(tb.GetRemove(), ", "), "-")})
	}
	if rj := j.GetRebuild(); rj != nil {
		ps = append(ps, pair{"Mode", strings.ToLower(strings.TrimPrefix(rj.GetMode().String(), "REBUILD_JOB_MODE_"))}, pair{"From storage", rj.GetFromStorage()}, pair{"Next", rebuildNext(rj)})
	}
	return ps
}

// jobTimingPairs are when a job was made, started and ended, and how long it
// took or has run, in words.
func jobTimingPairs(c *ctx, j *v1.Job) []pair {
	ps := []pair{{"Created", whenText(c, j.GetCreateTime())}, {"Started", whenText(c, j.GetStartTime())}, {"Ended", whenText(c, j.GetEndTime())}}
	if j.GetStartTime() != nil {
		end, label := c.now(), "Running for"
		if j.GetEndTime() != nil {
			end, label = j.GetEndTime().AsTime(), "Took"
		}
		took := spanWords(end.Sub(j.GetStartTime().AsTime()))
		if took == "" {
			took = "under a second"
		}
		ps = append(ps, pair{label, took})
	} else if !output.JobEnded(j.GetState()) {
		ps = append(ps, pair{"Started", "not yet: it waits its turn"})
	}
	return ps
}

// failurePanels are the panels of one instance a job did not send, or sent
// with a warning: what it is, why, and the peer's answer.
func failurePanels(c *ctx, f *v1.JobFailure) []panelSpec {
	status := ""
	if f.GetPeerStatus() != 0 {
		if f.GetPeerStatusHttp() {
			status = "HTTP " + strconv.Itoa(int(f.GetPeerStatus()))
		} else {
			status = strings.ToUpper(strconv.FormatInt(int64(f.GetPeerStatus()), 16)) + "H"
		}
	}
	return []panelSpec{
		rowsPanel(c, "Why", []pair{{"Why", output.JobFailureCode(f.GetCode())}, {"Peer status", orWords(status, "no answer from the peer")},
			{"Detail", f.GetDetail()}, {"When", whenText(c, f.GetTime())}}),
		rowsPanel(c, "What", []pair{{"Instance", f.GetInstanceId()}, {"Series", f.GetPatientLabel() + "/" + f.GetStudyLabel() + "/" + f.GetSeriesLabel()},
			{"SOP class", f.GetSopClassUid()}, {"Syntax", f.GetTransferSyntaxUid()}}),
	}
}

// rebuildNext says what follows a rebuild: a compare ends with its tallies on
// this screen and changes nothing, a replace has swapped the catalog in use.
func rebuildNext(rj *v1.RebuildJob) string {
	if rj.GetMode() == v1.RebuildJobMode_REBUILD_JOB_MODE_REPLACE {
		return "when it ends, the tallies count what changed"
	}
	return "when it ends, the tallies count what a replace would change"
}
