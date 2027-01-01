// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file builds the screens of a tenant's jobs: the list with a progress
// bar that follows the event feed, one job's screen and its keys, a job's
// failures, and the forms that cancel and retry a job. The words and panels
// those screens draw are in jobs_panels.go.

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
		if c.holds(s.id) {
			// Paused, or slow and not its turn, the list asks nothing of
			// the server, the stream included: the page it reads once it
			// may shows what came meanwhile, and follows again (pageMsg
			// above).
			s.following = false
			return s, nil
		}
		follow := followJobs(c, s.id, s.tenant, msg.cursor)
		if s.loading || c.topID != s.id {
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
		return s, followAgain(c, s.id)
	case followMsg:
		if s.following {
			return s, nil
		}
		if c.paused || c.slow() {
			// The page read once the pause ends, or at the list's turn,
			// follows again.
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

// followAgain is the command that sends a screen its followMsg after
// followAgainAfter; it goes through ctx.after as tick does.
func followAgain(c *ctx, to int) tea.Cmd {
	if c.after != nil {
		return c.after(to)
	}
	return tea.Tick(followAgainAfter, func(time.Time) tea.Msg { return followMsg{to: to} })
}

// jobScreen is one job: its progress as a bar and as counts, refreshed from the
// event stream, with keys that open its failures and cancel or retry it.
type jobScreen struct {
	detailScreen
	tenant string
	cursor string
	// following says a stream is open.
	following bool
	// waiting says the timer that follows again is armed, so there is one.
	waiting bool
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

// wait arms the timer that follows the job's events again, unless it is
// armed.
func (s jobScreen) wait(c *ctx) (jobScreen, tea.Cmd) {
	if s.waiting {
		return s, nil
	}
	s.waiting = true
	return s, followAgain(c, s.id)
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
		if c.holds(s.id) {
			// Paused, or slow and not its turn, the screen asks nothing of
			// the server. The cursor stays before this event, which comes
			// again when the screen follows on.
			s.following = false
			return s.wait(c)
		}
		s.cursor = msg.cursor
		j, _ := s.ref.(*v1.Job)
		if msg.id != j.GetId() {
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
		if j.GetRetrieve().GetWaitsUntil() != nil {
			// The event may be of a study begun once the wait was over, or
			// have left the others waiting; it does not say which, and one of a
			// job already running is no step.
			return s, tea.Batch(followJobs(c, s.id, s.tenant, s.cursor), getJob(c, s.id, s.tenant, j.GetId()))
		}
		return s, followJobs(c, s.id, s.tenant, s.cursor)
	case streamEndedMsg:
		s.following = false
		if c.refresh <= 0 {
			return s, nil
		}
		return s.wait(c)
	case followMsg:
		s.waiting = false
		j, _ := s.ref.(*v1.Job)
		if s.following || output.JobEnded(j.GetState()) {
			return s, nil
		}
		slow := c.slow()
		if s.loading || c.holds(s.id) {
			return s.wait(c)
		}
		if slow {
			// Its turn: the job is read whole, and its answer follows on
			// from the feed's end; the timer is for a read that fails.
			s.loading = true
			s, again := s.wait(c)
			return s, tea.Batch(loadJob(c, s.id, s.tenant, j.GetId()), again)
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
