package tui

import (
	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/fault"
)

// newCoverage makes the screen of a tenant's coverage report: the elements
// archived files held that no rule of their profile named, with how many
// instances held each, and never a value. The line under the table says when
// the report was made and whether it is partial. r builds it again as a job and
// asks first; the list refreshes itself, so the new report appears when the job
// ends.
func newCoverage(c *ctx, tenant string) (screen, tea.Cmd) {
	l := newList(c, topicCoverage, "De-identification coverage of "+clean(tenant), []column{{"TAG", 9, 24}, {"VR", 2, 4}, {"PRIVATE CREATOR", 8, 40}, {"INSTANCES", 9, 10}, {"OCCURRENCES", 11, 12}},
		"no coverage report yet; r builds one")
	l.live = true
	l.crumbText = "coverage"
	l.cmd = "nopacs deid coverage " + clean(tenant) + "     (--refresh builds a new report)"
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd { return coveragePage(c, l.id, l.gen, token, tenant) }
	l.paneRows = 7
	l.pane = func(*ctx, listScreen, *row) []string { return nil }
	l.onMsg = func(c *ctx, l listScreen, msg tea.Msg) (listScreen, tea.Cmd, bool) {
		m, ok := msg.(coveragePageMsg)
		if !ok {
			return l, nil, false
		}
		if m.first {
			text := coverageSummary(c, m)
			ps := coveragePairs(c, m)
			// The report's summary stands under the table whichever element is
			// selected: it is about the report, not the row.
			l.pane = func(c *ctx, l listScreen, _ *row) []string { return paneCard(c, l.paneRoom(c), "report", ps) }
			l.empty = text
			if m.report != nil {
				l.empty = text + "; no element lacks a rule"
			}
		}
		next, cmd := l.page(c, m.page)
		nl, _ := next.(listScreen)
		return nl, cmd, true
	}
	if c.acc.onTenant(tenant, v1.Role_ROLE_OPERATOR) {
		l.actions = []action{{key: "r", help: "refresh", do: func(c *ctx, _ screen, _ any) tea.Cmd {
			return push(newRefreshCoverage(c, tenant), nil)
		}}}
	}
	nl, cmd := l.start(c)
	return nl, cmd
}

// newRefreshCoverage asks before the report is built again: the job reads the
// metadata of every scan once, which is work the server does for a while.
func newRefreshCoverage(c *ctx, tenant string) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Build the coverage report of " + clean(tenant),
		intro: []string{
			"This queues a job that reads the metadata file of every scan once and builds the report again.",
			"Nothing is read from an instance's file and no value is kept. The report before it stands until the job ends.",
		},
		fields:  []formField{{label: "Build the report", choices: []string{"no", "yes"}}},
		verb:    "build",
		pop:     1,
		refusal: true,
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		if f.value(0) != "yes" {
			return nil, fault.New(fault.Invalid, "choose yes to build the report")
		}
		return refreshCoverage(c, f.id, tenant), nil
	}
	return f
}

// newTemplateList makes the list of a tenant's pixel templates: the rectangles
// a pixel rule fills for each device and image size. An admin adds templates
// from a file and removes one, each after asking.
func newTemplateList(c *ctx, tenant string) (screen, tea.Cmd) {
	l := newList(c, topicTemplates, "Pixel templates of "+clean(tenant), []column{{"MANUFACTURER", 12, 30}, {"MODEL", 5, 30}, {"SIZE", 4, 11}, {"SOP CLASS", 9, 30}, {"RECTANGLES", 10, 60}},
		"no pixel template yet; a: add a file of them")
	l.crumbText = "pixel templates"
	l.cmd = "nopacs deid template list " + clean(tenant)
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd { return templatesPage(c, l.id, l.gen, token, tenant) }
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		t, _ := r.ref.(*v1.PixelTemplate)
		class := t.GetSopClass()
		if class == "" {
			class = "any"
		}
		d := detailScreen{base: base{c.newID()}, heading: "Pixel template of " + clean(t.GetModel()), ref: t, pairs: func(c *ctx, ref any) []pair {
			t, _ := ref.(*v1.PixelTemplate)
			ps := []pair{{"Manufacturer", t.GetManufacturer()}, {"Model", t.GetModel()}, {"Rows", itoa(int64(t.GetRows()))},
				{"Columns", itoa(int64(t.GetColumns()))}, {"SOP class", class}}
			for i, r := range t.GetRectangles() {
				ps = append(ps, pair{"Rectangle " + itoa(int64(i+1)), rectsText([]*v1.PixelRectangle{r})})
			}
			return ps
		}}
		return push(d, nil)
	}
	if c.acc.onTenantPlain(tenant, v1.Role_ROLE_ADMIN) {
		l.actions = []action{
			{key: "a", help: "add from file", do: func(c *ctx, _ screen, _ any) tea.Cmd { return push(newAddTemplates(c, tenant), nil) }},
			{key: "d", help: "remove", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
				t, _ := ref.(*v1.PixelTemplate)
				return push(newRemoveTemplate(c, tenant, t), nil)
			}},
		}
	}
	nl, cmd := l.start(c)
	return nl, cmd
}

// newAddTemplates asks for the path of a JSON or CSV file of templates on this
// machine. The file is read when the person says go, all or none are sent, and
// the server refuses a template the tenant already has.
func newAddTemplates(c *ctx, tenant string) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Add pixel templates to " + clean(tenant),
		intro: []string{
			"The file is JSON (a list of templates, or an object with them as \"templates\") or CSV with a line for each rectangle, up to 1000 templates and 8 MiB.",
			"All are added or none: one the tenant already holds for the same device, size and SOP class refuses the whole file. Remove it first.",
		},
		fields:  []formField{{label: "File", hint: "the path of the file on this machine"}},
		verb:    "add",
		pop:     1,
		refusal: true,
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		if f.value(0) == "" {
			return nil, fault.New(fault.Invalid, "give the path of a file of templates")
		}
		return addTemplates(c, f.id, tenant, f.value(0)), nil
	}
	return f
}

// newRemoveTemplate asks for the template's model to be typed. Images that
// matched it and are at risk of burned-in text are held from the next file on,
// so the change is said before it is made. The contract carries no reason for a
// removal; the server's audit entry records who removed what.
func newRemoveTemplate(c *ctx, tenant string, t *v1.PixelTemplate) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Remove the template of " + clean(t.GetManufacturer()) + " " + clean(t.GetModel()),
		intro: []string{
			"Images of this device and size that are at risk of burned-in text are held in quarantine, with the cause no_pixel_template, from the next file on.",
			"The removal is recorded in the audit log with the key that made it.",
		},
		fields:   []formField{{label: "Type the model", hint: t.GetModel()}},
		want:     t.GetModel(),
		confirms: true,
		verb:     "remove",
		pop:      1,
		refusal:  true,
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) { return removeTemplate(c, f.id, tenant, t), nil }
	return f
}

// newRerunForm asks for what a re-run of a profile version covers: a subject,
// a session, a scan, or the whole tenant, and whether to count what would
// change or to change it. It asks for the tenant's name to be typed first,
// because a run writes a new revision of every file the version changes.
func newRerunForm(c *ctx, tenant, profileName string) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Re-run a profile over " + clean(tenant),
		intro: []string{
			"A newer profile version is run over data already archived. A file it changes becomes a new revision; the one before it is kept until the purge, and a correction undo gives it back.",
			"A preview writes nothing and counts what would change by element and action. A version that would let through more than the one that made a file is refused, file by file.",
		},
		fields: []formField{
			{label: "Type the tenant", hint: tenant},
			filled("Profile", "NAME or NAME@VERSION; the version is fixed when the job is made", profileName),
			{label: "Target", hint: "subject, subject/session or subject/session/scan; empty: the whole tenant"},
			{label: "Mode", choices: []string{"preview", "run"}},
			{label: "Reason", hint: "run only: why the profile is re-run, kept in the audit log"},
		},
		want:     tenant,
		confirms: true,
		verb:     "go",
		pop:      1,
		refusal:  true,
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		ref, err := profile.ParseRef(f.value(1))
		if err != nil || f.value(1) == "" {
			return nil, fault.New(fault.Invalid, "name the profile version to run, such as research@5")
		}
		dj := &v1.DeidJob{Mode: v1.DeidJobMode_DEID_JOB_MODE_RERUN_PREVIEW, Profile: ref.Name, ProfileVersion: ref.Version}
		if f.value(2) != "" {
			t, err := parseTarget(f.value(2), "")
			if err != nil {
				return nil, err
			}
			dj.SubjectLabel, dj.SessionLabel, dj.ScanLabel = t.GetSubjectLabel(), t.GetSessionLabel(), t.GetScanLabel()
		}
		if f.value(3) == "run" {
			if f.value(4) == "" {
				return nil, fault.New(fault.Invalid, "say why the profile is re-run")
			}
			dj.Mode, dj.Reason = v1.DeidJobMode_DEID_JOB_MODE_RERUN, f.value(4)
		}
		return rerunDeid(c, f.id, tenant, dj), nil
	}
	return f
}
