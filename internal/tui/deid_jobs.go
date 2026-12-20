// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"strconv"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file builds the start of a de-identification job over archived data:
// a check of what each instance records against the version that made it, or
// a dry run of a profile version. The steps are the job's kind, the target
// and the version, then a summary of what the job reads (counted by the
// server) and only then the job.

// The labels of the de-identification job form's fields.
const (
	lblDeidJob     = "Job"
	lblDeidTarget  = "Target"
	lblDeidProfile = "Profile"
	lblDeidVersion = "Version"
)

// The kinds of job the form offers.
const (
	deidCheckWords = "check against the version each instance records"
	deidDryWords   = "dry run a profile version"
	deidOwnWords   = "dry run under each instance's own version"
	deidPixelWords = "blank the pixels again by the current templates"
)

// deidJobCommand is the command that starts the job the form describes.
func deidJobCommand(tenant string, f formScreen) string {
	target := f.valueOf(lblDeidTarget)
	tail := ""
	if target != "" {
		tail = " " + targetArgs(target)
	}
	switch f.valueOf(lblDeidJob) {
	case deidDryWords:
		profile, version := f.valueOf(lblDeidProfile), f.valueOf(lblDeidVersion)
		if profile == "" {
			profile = "PROFILE"
		}
		if version != "" {
			profile += "@" + version
		}
		return "nopacs deid dry-run " + clean(tenant) + " " + clean(profile) + tail
	case deidOwnWords:
		return "nopacs deid dry-run " + clean(tenant) + " --own" + tail
	case deidPixelWords:
		return "nopacs deid rerun " + clean(tenant) + tail + " --pixels --reason TEXT"
	}
	return "nopacs deid check " + clean(tenant) + tail
}

// newDeidJobFlow reads the tenant's profiles, then opens the form that starts
// a check or a dry run over archived data.
func newDeidJobFlow(c *ctx, tenant, target string) tea.Cmd {
	return withChoicesThen(c, tenant, "De-identification job in "+clean(tenant), "nopacs deid check "+clean(tenant),
		choiceWant{profiles: true}, nil, func(c *ctx, set choiceSet) (screen, tea.Cmd) {
			return newDeidJobForm(c, tenant, target, set).startReads(c)
		})
}

// newDeidJobForm asks what job to start: a check, or a dry run of a profile
// version picked after its profile, over a target picked from the catalog or
// the whole tenant.
func newDeidJobForm(c *ctx, tenant, target string, set choiceSet) formScreen {
	var names []pickItem
	for _, p := range set.profiles {
		name, latest := splitProfile(p)
		names = append(names, pickItem{word: name, desc: "latest version " + latest})
	}
	profile := pickerField(lblDeidProfile, "dry run only: the profile to run", "profile", names, "")
	if len(names) == 0 {
		profile = emptyChoice(lblDeidProfile, "the tenant has no profile: a check needs none")
	}
	version := pickerField(lblDeidVersion, "dry run only: the version to run, newest first", "profile version", nil, "")
	version.pick.parent, version.pick.read = lblDeidProfile, profileVersionsOf(tenant)
	f := formScreen{
		base:    base{c.newID()},
		heading: "De-identification job in " + clean(tenant),
		intro: []string{
			"A check reads each archived instance and says what the version it records would leave of each element. A dry run runs a profile version over the instances in memory and says what it would hold. Neither changes anything.",
			"Blanking the pixels again fills, in each archived image, what the tenant's pixel template for its device covers now: for images archived before the template was added or changed. Each image it changes becomes a new revision; the one before it is kept until the purge.",
			"The next screen says what the job reads. Nothing starts until you start it there.",
		},
		fields: []formField{
			{label: lblDeidJob, choices: []string{deidCheckWords, deidDryWords, deidOwnWords, deidPixelWords}},
			catalogField(lblDeidTarget, "empty: the whole tenant; enter walks the catalog", catalogSpec{tenant: tenant, shallowest: levelPatient, deepest: levelSeries}, target),
			profile, version,
		},
		verb:    "summarize",
		topic:   topicJobs,
		refusal: true,
	}
	f.cmdOf = func(f formScreen) string { return deidJobCommand(tenant, f) }
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		dj := &v1.DeidJob{Mode: v1.DeidJobMode_DEID_JOB_MODE_CHECK}
		switch f.valueOf(lblDeidJob) {
		case deidDryWords:
			dj.Mode = v1.DeidJobMode_DEID_JOB_MODE_DRY_RUN
			if f.valueOf(lblDeidProfile) == "" || f.valueOf(lblDeidVersion) == "" {
				return nil, fault.New(fault.Invalid, "pick the profile and the version to run")
			}
			v, err := strconv.ParseInt(f.valueOf(lblDeidVersion), 10, 32)
			if err != nil {
				return nil, fault.New(fault.Invalid, "pick a version of the profile")
			}
			dj.Profile, dj.ProfileVersion = f.valueOf(lblDeidProfile), int32(v)
		case deidOwnWords:
			dj.Mode = v1.DeidJobMode_DEID_JOB_MODE_DRY_RUN
		case deidPixelWords:
			// The summary asks for none: the reason is asked when it starts.
			dj.Mode = v1.DeidJobMode_DEID_JOB_MODE_RERUN_PIXELS
		}
		path := f.valueOf(lblDeidTarget)
		if path != "" {
			t, err := parseTarget(path, "")
			if err != nil {
				return nil, err
			}
			dj.PatientLabel, dj.StudyLabel, dj.SeriesLabel = t.GetPatientLabel(), t.GetStudyLabel(), t.GetSeriesLabel()
		}
		return summarizeDeid(c, f.id, tenant, dj, path, deidJobCommand(tenant, f)), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(deidSummaryMsg)
		if !ok {
			return nil, nil, false
		}
		f.busy = false
		return f, push(newDeidSummary(c, m), nil), true
	}
	return f
}

// splitProfile reads "name@version" as its name and version.
func splitProfile(p string) (name, version string) {
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '@' {
			return p[:i], p[i+1:]
		}
	}
	return p, ""
}

// deidSummaryMsg is what a de-identification job would read, as the server
// counted it.
type deidSummaryMsg struct {
	tenant, path, cmd string
	job               *v1.DeidJob
	series, instances int64
	bytes             int64
	whole             bool
}

// summarizeDeid asks the server what the job would read: a creation with
// validate_only, which makes no job, answers the series, instances and bytes
// under the target, or in the whole tenant for none.
func summarizeDeid(c *ctx, owner int, tenant string, dj *v1.DeidJob, path, cmd string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		m := deidSummaryMsg{tenant: tenant, path: path, cmd: cmd, job: dj, whole: path == ""}
		res, err := client.Call(ctx, cl, "deid job", func(ctx context.Context) (*v1.CreateJobResponse, error) {
			return cl.Jobs.CreateJob(ctx, &v1.CreateJobRequest{Tenant: tenant, Kind: &v1.CreateJobRequest_Deid{Deid: dj}, ValidateOnly: true})
		})
		if err != nil {
			return failMsg{err}
		}
		p := res.GetPreview()
		m.series, m.instances, m.bytes = p.GetSeries(), p.GetInstances(), p.GetBytes()
		return m
	})
}

// deidStartMsg tells the summary to start the job.
type deidStartMsg struct{}

// deidSummaryScreen is the summary of a de-identification job before it
// starts: what it does and reads. s starts it, e goes back, x leaves.
type deidSummaryScreen struct {
	detailScreen
	m    deidSummaryMsg
	msg  string
	busy bool
}

// newDeidSummary builds the summary screen of a job.
func newDeidSummary(c *ctx, m deidSummaryMsg) screen {
	d := detailScreen{base: base{c.newID()}, heading: "Start: " + deidJobWords(m.job), ref: m, topic: topicJobs, crumbText: "summary", cmd: m.cmd,
		panels: func(c *ctx, ref any) []panelSpec {
			m, _ := ref.(deidSummaryMsg)
			plan := planView{notes: []string{"the job changes nothing: it reads each instance and reports what it found"}}
			if m.job.GetMode() == v1.DeidJobMode_DEID_JOB_MODE_RERUN_PIXELS {
				plan.notes = []string{
					"each image a template covers now becomes a new revision; the one before it is kept until the purge",
					"an image already blank there is left as it is; one no template fits is left as it is and listed among the failures",
				}
			}
			if m.whole {
				plan.notes = append([]string{"every archived instance of the tenant; what arrives before the job reads is read too"}, plan.notes...)
			}
			plan.counts = []planCount{{"Series", m.series, ""}, {"Instances", m.instances, ""}}
			plan.bytes, plan.hasBytes = m.bytes, true
			what := []pair{{"Job", deidJobWords(m.job)}, {"Over", orWords(m.path, "the whole tenant")}}
			if m.job.GetProfile() != "" {
				what = append(what, pair{"Profile version", m.job.GetProfile() + "@" + strconv.Itoa(int(m.job.GetProfileVersion()))})
			}
			return []panelSpec{
				rowsPanel(c, "The job", what),
				{title: "What it reads", wide: true, lines: func(inner int) []string { return planLines(c.st, plan, inner) }},
			}
		}}
	s := deidSummaryScreen{detailScreen: d, m: m}
	// The change of the values stands first, so the cursor starts on a key
	// that starts nothing: an enter pressed twice must not start a job.
	s.actions = []action{
		{key: "e", help: "change the values", group: "Job", do: func(c *ctx, _ screen, _ any) tea.Cmd { return back(false, "") }},
		{key: "s", help: "start the job", group: "Job", do: func(c *ctx, _ screen, _ any) tea.Cmd {
			if m.job.GetMode() == v1.DeidJobMode_DEID_JOB_MODE_RERUN_PIXELS {
				// It writes revisions: asked why, and the tenant typed, first.
				return push(newPixelRerunConfirm(c, m), nil)
			}
			return func() tea.Msg { return deliverMsg{to: s.id, msg: deidStartMsg{}} }
		}},
		{key: "x", help: "cancel, starting nothing", group: "Job", do: func(c *ctx, _ screen, _ any) tea.Cmd {
			return func() tea.Msg { return backMsg{n: 2} }
		}},
	}
	return s
}

// deidJobWords says what a de-identification job is.
func deidJobWords(dj *v1.DeidJob) string {
	switch {
	case dj.GetMode() == v1.DeidJobMode_DEID_JOB_MODE_CHECK:
		return "check against the version each instance records"
	case dj.GetMode() == v1.DeidJobMode_DEID_JOB_MODE_RERUN_PIXELS:
		return deidPixelWords
	case dj.GetProfile() == "":
		return "dry run under each instance's own version"
	}
	return "dry run of a profile version"
}

// update starts the job on its own message and takes the answer.
func (s deidSummaryScreen) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case deidStartMsg:
		if s.busy {
			return s, nil
		}
		s.busy, s.msg = true, ""
		return s, startDeid(c, s.id, s.m.tenant, s.m.job)
	case jobQueuedMsg:
		// The summary and the form under it are left, and the job opens on
		// the list they came from: its progress and what to do next.
		s.busy = false
		js, cmd := newJobDetail(c, s.m.tenant, msg.job)
		return s, backThen(2, msg.note, push(js, cmd))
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
func (s deidSummaryScreen) view(c *ctx) []string {
	lines := s.detailScreen.view(c)
	switch {
	case s.busy:
		lines = append(lines, c.st.faint("starting; esc cancels"))
	case s.msg != "":
		for _, l := range wrap(clean(s.msg), c.w) {
			lines = append(lines, c.st.bad(l))
		}
	}
	return lines
}

// startDeid makes the job.
func startDeid(c *ctx, owner int, tenant string, dj *v1.DeidJob) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "deid job", func(ctx context.Context) (*v1.CreateJobResponse, error) {
			return cl.Jobs.CreateJob(ctx, &v1.CreateJobRequest{Tenant: tenant, Kind: &v1.CreateJobRequest_Deid{Deid: dj}})
		})
		return answer(res, err, func(r *v1.CreateJobResponse) tea.Msg {
			what := "check job "
			if dj.GetMode() == v1.DeidJobMode_DEID_JOB_MODE_DRY_RUN {
				what = "dry-run job "
			}
			return jobQueuedMsg{job: r.GetJob().GetId(), note: what + r.GetJob().GetId() + " queued"}
		})
	})
}
