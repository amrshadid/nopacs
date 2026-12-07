// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strconv"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file is the re-run of a profile version over data already archived. A
// file the version changes becomes a new revision, so the steps are the
// version and the target, a summary of what the job reads, a preview job that
// counts what would change and writes nothing, and only after a preview the
// run itself, asked for with a reason and the tenant's name typed.

// The labels of the re-run form.
const (
	lblRerunProfile = "Profile"
	lblRerunVersion = "Version"
	lblRerunTarget  = "Target"
)

// rerunCommand is the command that does what the form describes.
func rerunCommand(tenant string, f formScreen, preview bool) string {
	profileName, version, target := f.valueOf(lblRerunProfile), f.valueOf(lblRerunVersion), f.valueOf(lblRerunTarget)
	ref := orWords(profileName, "PROFILE")
	if version != "" {
		ref += "@" + version
	}
	tail := ""
	if target != "" {
		tail = " " + targetArgs(target)
	}
	if preview {
		return "nopacs deid rerun " + clean(tenant) + tail + " --profile " + clean(ref) + " --preview"
	}
	return "nopacs deid rerun " + clean(tenant) + tail + " --profile " + clean(ref) + " --reason TEXT"
}

// newRerunFlow reads the tenant's profiles, then opens the re-run form.
func newRerunFlow(c *ctx, tenant, name string) tea.Cmd {
	return withChoicesThen(c, tenant, "Re-run a profile over "+clean(tenant), "nopacs deid rerun "+clean(tenant)+" --profile P@N --preview",
		choiceWant{profiles: true}, nil, func(c *ctx, set choiceSet) (screen, tea.Cmd) {
			return newRerunFormWith(c, tenant, name, set).startReads(c)
		})
}

// newRerunFormWith asks which profile version to run, picked after its profile,
// over a target picked from the catalog or the whole tenant.
func newRerunFormWith(c *ctx, tenant, name string, set choiceSet) formScreen {
	var names []pickItem
	for _, p := range set.profiles {
		n, latest := splitProfile(p)
		desc := "the profile named on the row"
		if latest != "" {
			desc = "latest version " + latest
		}
		names = append(names, pickItem{word: n, desc: desc})
	}
	profileField := pickerField(lblRerunProfile, "the profile to run", "profile", names, name)
	if len(names) == 0 {
		profileField = emptyChoice(lblRerunProfile, "the tenant has no profile: make one first")
	}
	version := pickerField(lblRerunVersion, "the version to run, newest first; fixed when the job is made", "profile version", nil, "")
	version.pick.parent, version.pick.read = lblRerunProfile, profileVersionsOf(tenant)
	// A version may be typed when its list was not read (the form opened on a
	// profile's own row), so the last field is always one that can be picked.
	version.pick.typed = func(text string) error {
		_, err := wholeIn(text, "the version", 1, 1<<20)
		return err
	}
	f := formScreen{
		base:    base{c.newID()},
		heading: "Re-run a profile over " + clean(tenant),
		intro: []string{
			"A newer profile version is run over data already archived. A file it changes becomes a new revision; the one before it is kept until the purge, and a correction undo gives it back.",
			"The next screen says what the job reads. A preview job counts what would change and writes nothing; the run is offered after it.",
		},
		fields: []formField{
			profileField,
			catalogField(lblRerunTarget, "empty: the whole tenant; enter walks the catalog", catalogSpec{tenant: tenant, shallowest: levelPatient, deepest: levelSeries}, ""),
			version,
		},
		verb:    "summarize",
		topic:   topicProfiles,
		refusal: true,
	}
	f.cmdOf = func(f formScreen) string { return rerunCommand(tenant, f, true) }
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		ref, err := versionOf(f, lblRerunProfile, lblRerunVersion)
		if err != nil {
			return nil, err
		}
		dj := &v1.DeidJob{Mode: v1.DeidJobMode_DEID_JOB_MODE_RERUN_PREVIEW, Profile: ref.Name, ProfileVersion: ref.Version}
		path := f.valueOf(lblRerunTarget)
		if path != "" {
			t, err := parseTarget(path, "")
			if err != nil {
				return nil, err
			}
			dj.PatientLabel, dj.StudyLabel, dj.SeriesLabel = t.GetPatientLabel(), t.GetStudyLabel(), t.GetSeriesLabel()
		}
		return summarizeDeid(c, f.id, tenant, dj, path, rerunCommand(tenant, f, true)), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(deidSummaryMsg)
		if !ok {
			return nil, nil, false
		}
		f.busy = false
		return f, push(newRerunSummary(c, m), nil), true
	}
	return f
}

// rerunSummary is the summary of a re-run before any job is made: what the job
// reads, counted by the server. p queues a preview job; r asks for the
// run, and refuses until a preview was queued from this screen.
type rerunSummary struct {
	detailScreen
	m deidSummaryMsg
	// previewed is shared with the screen's actions, which see the embedded
	// detail screen and not this wrapper.
	previewed *bool
}

// newRerunSummary builds the summary screen.
func newRerunSummary(c *ctx, m deidSummaryMsg) screen {
	ref := m.job.GetProfile() + "@" + strconv.Itoa(int(m.job.GetProfileVersion()))
	d := detailScreen{base: base{c.newID()}, heading: "Re-run " + clean(ref), ref: m, topic: topicProfiles, crumbText: "summary", cmd: m.cmd,
		panels: func(c *ctx, ref any) []panelSpec {
			m, _ := ref.(deidSummaryMsg)
			plan := planView{notes: []string{
				"a file the version changes becomes a new revision; the one before it is kept until the purge",
				"a version that would let through more than the one that made a file is refused, file by file",
			}}
			if m.whole {
				plan.notes = append([]string{"every archived instance of the tenant; what arrives before the job reads is read too"}, plan.notes...)
			}
			plan.counts = []planCount{{"Series", m.series, ""}, {"Instances", m.instances, ""}}
			plan.bytes, plan.hasBytes = m.bytes, true
			return []panelSpec{
				rowsPanel(c, "The re-run", []pair{{"Profile version", m.job.GetProfile() + "@" + strconv.Itoa(int(m.job.GetProfileVersion()))}, {"Over", orWords(m.path, "the whole tenant")}}),
				{title: "What it reads", wide: true, lines: func(inner int) []string { return planLines(c.st, plan, inner) }},
			}
		}}
	s := rerunSummary{detailScreen: d, m: m, previewed: new(bool)}
	s.actions = []action{
		{key: "e", help: "change the version or the target", group: "Re-run", do: func(c *ctx, _ screen, _ any) tea.Cmd { return back(false, "") }},
		{key: "p", help: "preview: count what would change, writing nothing", group: "Re-run", do: func(c *ctx, self screen, _ any) tea.Cmd {
			dj := &v1.DeidJob{Mode: v1.DeidJobMode_DEID_JOB_MODE_RERUN_PREVIEW, Profile: m.job.GetProfile(), ProfileVersion: m.job.GetProfileVersion(),
				PatientLabel: m.job.GetPatientLabel(), StudyLabel: m.job.GetStudyLabel(), SeriesLabel: m.job.GetSeriesLabel()}
			return rerunDeid(c, self.sid(), m.tenant, dj)
		}},
		{key: "r", help: "run it, after a preview: asks why", group: "Re-run", do: func(c *ctx, self screen, _ any) tea.Cmd {
			if !*s.previewed {
				return say("preview first: choose preview, which counts what would change, and the run is offered after it")
			}
			return push(newRerunConfirm(c, m), nil)
		}},
	}
	return s
}

// update marks the preview queued when its job is, and keeps the screen.
func (s rerunSummary) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	if m, ok := msg.(jobQueuedMsg); ok {
		*s.previewed = true
		return s, say(m.note + "; choose jobs on the tenant to follow it, and run once you have read the counts")
	}
	next, cmd := s.detailScreen.update(c, msg)
	if d, ok := next.(detailScreen); ok {
		s.detailScreen = d
		return s, cmd
	}
	return next, cmd
}

// newRerunConfirm asks why the profile is re-run and for the tenant's name
// typed, then makes the run: it writes a new revision of every file the
// version changes.
func newRerunConfirm(c *ctx, m deidSummaryMsg) screen {
	tenant := m.tenant
	f := formScreen{
		base:    base{c.newID()},
		heading: "Run " + clean(m.job.GetProfile()) + "@" + strconv.Itoa(int(m.job.GetProfileVersion())) + " over " + clean(tenant),
		intro: []string{
			"This changes archived data: every file the version changes becomes a new revision. The revision before it is kept until the purge, and a correction undo gives it back.",
			"The reason is kept in the audit log.",
		},
		fields:   []formField{{label: "Type the tenant", hint: tenant}, {label: "Reason", hint: "why the profile is re-run, kept in the audit log"}},
		want:     tenant,
		confirms: true,
		verb:     "run",
		pop:      3,
		result:   landOnJobPop(tenant),
		topic:    topicProfiles,
		refusal:  true,
		cmd:      "nopacs deid rerun " + clean(tenant) + " --profile P@N --reason TEXT",
	}
	f.cmdOf = func(f formScreen) string {
		return "nopacs deid rerun " + clean(tenant) + " " + targetArgsOrNone(m.path) + " --profile " + clean(m.job.GetProfile()) + "@" + strconv.Itoa(int(m.job.GetProfileVersion())) +
			" --reason " + orWords(argText(f.valueOf("Reason")), "TEXT")
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		if f.valueOf("Reason") == "" {
			return nil, fault.New(fault.Invalid, "say why the profile is re-run")
		}
		dj := &v1.DeidJob{Mode: v1.DeidJobMode_DEID_JOB_MODE_RERUN, Profile: m.job.GetProfile(), ProfileVersion: m.job.GetProfileVersion(),
			PatientLabel: m.job.GetPatientLabel(), StudyLabel: m.job.GetStudyLabel(), SeriesLabel: m.job.GetSeriesLabel(), Reason: f.valueOf("Reason")}
		return rerunDeid(c, f.id, tenant, dj), nil
	}
	return f
}

// newPixelRerunConfirm asks why the pixels are blanked again and for the
// tenant's name typed, then makes the pixel re-run the summary m describes:
// it writes a new revision of every image a template covers now.
func newPixelRerunConfirm(c *ctx, m deidSummaryMsg) screen {
	tenant := m.tenant
	f := formScreen{
		base:    base{c.newID()},
		heading: "Blank the pixels again over " + orWords(m.path, "the whole tenant"),
		intro: []string{
			"This changes archived data: every image the tenant's templates cover now, where it is not already blank, becomes a new revision. The revision before it is kept until the purge, and a correction undo gives it back.",
			"An image in JPEG XL lossy or a video syntax is kept as it is and listed by the job's failures. The reason is kept in the audit log.",
		},
		fields:   []formField{{label: "Type the tenant", hint: tenant}, {label: "Reason", hint: "why the pixels are blanked again, kept in the audit log"}},
		want:     tenant,
		confirms: true,
		verb:     "run",
		pop:      3,
		result:   landOnJobPop(tenant),
		topic:    topicJobs,
		refusal:  true,
		cmd:      "nopacs deid rerun " + clean(tenant) + " --pixels --reason TEXT",
	}
	f.cmdOf = func(f formScreen) string {
		return "nopacs deid rerun " + clean(tenant) + " " + targetArgsOrNone(m.path) + " --pixels --reason " + orWords(argText(f.valueOf("Reason")), "TEXT")
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		if f.valueOf("Reason") == "" {
			return nil, fault.New(fault.Invalid, "say why the pixels are blanked again")
		}
		dj := &v1.DeidJob{Mode: v1.DeidJobMode_DEID_JOB_MODE_RERUN_PIXELS, PatientLabel: m.job.GetPatientLabel(), StudyLabel: m.job.GetStudyLabel(),
			SeriesLabel: m.job.GetSeriesLabel(), Reason: f.valueOf("Reason")}
		return rerunDeid(c, f.id, tenant, dj), nil
	}
	return f
}

// targetArgsOrNone is a target as the command takes it, empty for the whole
// tenant.
func targetArgsOrNone(path string) string {
	if path == "" {
		return ""
	}
	return targetArgs(path)
}
