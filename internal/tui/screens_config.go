package tui

import (
	"strconv"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/fault"
)

// newFindingList makes the list of what scrubs found on a tenant's storages,
// every kind, held now. s starts a scrub of one storage or all of them, b a
// rebuild of the catalog from the storages; both ask first.
func newFindingList(c *ctx, tenant string) (screen, tea.Cmd) {
	l := newList(c, topicFindings, "Scrub findings of "+clean(tenant), []column{{"ID", 8, 26}, {"KIND", 6, 18}, {"STORAGE", 7, 40}, {"SERIES", 8, 60}, {"INSTANCE", 8, 26}, {"FOUND", 8, 19}},
		"no finding holds: every object read so far matched the catalog")
	l.crumbText = "findings"
	l.cmd = "nopacs job findings " + clean(tenant) + "     (what a scrub found: objects that do not match the catalog)"
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd {
		return findingsPage(c, l.id, l.gen, token, tenant, "", false)
	}
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		f, _ := r.ref.(*v1.ScrubFinding)
		d := detailScreen{base: base{c.newID()}, heading: "Finding " + clean(f.GetId()), ref: f, topic: topicFindings, panels: func(c *ctx, ref any) []panelSpec {
			f, _ := ref.(*v1.ScrubFinding)
			return findingPanels(c, f)
		}}
		return push(d, nil)
	}
	if c.acc.onTenant(tenant, v1.Role_ROLE_OPERATOR) {
		l.actions = []action{
			{key: "s", help: "scrub", do: func(c *ctx, _ screen, _ any) tea.Cmd { return push(newScrubForm(c, tenant), nil) }},
			{key: "b", help: "rebuild", do: func(c *ctx, _ screen, _ any) tea.Cmd { return push(newRebuildForm(c, tenant), nil) }},
		}
	}
	nl, cmd := l.start(c)
	return nl, cmd
}

// newScrubForm asks which storage to scrub; a scrub only reads.
func newScrubForm(c *ctx, tenant string) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Scrub " + clean(tenant),
		intro: []string{
			"Every stored object is read again and compared with the catalog's length and SHA-256. A scrub only reads; what it finds is listed here.",
			"On an archive-tier storage objects are checked by presence, and none is recalled.",
		},
		fields: []formField{{label: "Storage", hint: "empty: every storage of the tenant"}},
		verb:   "scrub",
		pop:    1,
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) { return createScrubJob(c, f.id, tenant, f.value(0)), nil }
	return f
}

// newRebuildForm asks how to rebuild the catalog. Comparing changes nothing;
// replacing swaps the catalog in use, so it asks for the tenant's name.
func newRebuildForm(c *ctx, tenant string) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Rebuild the catalog of " + clean(tenant),
		intro: []string{
			"The catalog is made again from the storages. compare builds a shadow catalog and lists the differences, and changes nothing;",
			"replace swaps the catalog in use for the rebuilt one, and needs the tenant's name typed.",
		},
		fields: []formField{
			{label: "Mode", choices: []string{"compare", "replace"}},
			{label: "From storage", hint: "compare only: build from this one storage alone"},
			{label: "Type the name", hint: tenant + " (only for replace)"},
		},
		verb: "rebuild",
		pop:  1,
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		mode := v1.RebuildJobMode_REBUILD_JOB_MODE_COMPARE
		if f.value(0) == "replace" {
			mode = v1.RebuildJobMode_REBUILD_JOB_MODE_REPLACE
			if f.value(2) != tenant {
				return nil, fault.New(fault.Invalid, "not done: type "+tenant+" exactly, as shown, to replace the catalog")
			}
			if f.value(1) != "" {
				return nil, fault.New(fault.Invalid, "a replace builds from every storage: leave the storage empty")
			}
		}
		return createRebuildJob(c, f.id, tenant, mode, f.value(1)), nil
	}
	return f
}

// newProfileList makes the list of a tenant's de-identification profiles.
func newProfileList(c *ctx, tenant string) (screen, tea.Cmd) {
	l := newList(c, topicProfiles, "Profiles of "+clean(tenant), []column{{"NAME", 8, 40}, {"LATEST", 6, 8}, {"CREATED", 8, 19}},
		"no profile yet; an admin presses n to make one from a document file")
	l.crumbText = "profiles"
	l.cmd = "nopacs profile list " + clean(tenant) + "   (try one: nopacs profile try " + clean(tenant) + " --profile NAME FILE)"
	l.paneRows, l.pane = 8, func(c *ctx, l listScreen, sel *row) []string {
		if sel == nil {
			return nil
		}
		p, _ := sel.ref.(*v1.ProfileSummary)
		return paneCard(c, l.paneRoom(c), p.GetName(), []pair{
			{"Latest", "version " + strconv.Itoa(int(p.GetLatestVersion())) + "; a receiver uses the version its rules name"},
			{"Try it", "t runs a version on a file: what it would change, and whether the file would be archived or held; nothing is stored"},
			{"Explain", "x says which rule decides each element; d compares two versions"},
		})
	}
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd { return profilesPage(c, l.id, l.gen, token, tenant) }
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		p, _ := r.ref.(*v1.ProfileSummary)
		d := detailScreen{base: base{c.newID()}, heading: "Profile " + clean(p.GetName()), ref: p, topic: topicProfiles, panels: func(c *ctx, ref any) []panelSpec {
			p, _ := ref.(*v1.ProfileSummary)
			return []panelSpec{
				rowsPanel(c, "Profile", []pair{{"Latest", "version " + strconv.Itoa(int(p.GetLatestVersion()))}, {"Made", whenText(c, p.GetLatestCreateTime())}}),
				rowsPanel(c, "Use", []pair{{"Versions", "a receiver uses the version its rules name; a new version changes nothing until a rule names it"},
					{"Try", "on the list, t tries a version on a file, x explains each element and d compares two versions"}}),
			}
		}}
		return push(d, nil)
	}
	l.actions = profileActions(c, tenant)
	nl, cmd := l.start(c)
	return nl, cmd
}

// newRouteList makes the list of a receiver's routes, in the order the
// receiver tries them.
func newRouteList(c *ctx, tenant, receiver string) (screen, tea.Cmd) {
	l := newList(c, topicRoutes, "Routes of "+clean(receiver), []column{{"#", 1, 3}, {"ROUTE", 8, 40}, {"WHEN", 8, 20}, {"STORAGE", 7, 40}, {"PROFILE", 7, 40}},
		"no route: every study goes to the receiver's storage")
	l.crumbText = "routes"
	l.cmd = "nopacs route list " + clean(tenant) + " " + clean(receiver)
	l.fetch = func(c *ctx, l listScreen, _ string) tea.Cmd { return routesPage(c, l.id, l.gen, tenant, receiver) }
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		rt, _ := r.ref.(*v1.ArchiveRule)
		d := detailScreen{base: base{c.newID()}, heading: "Route " + clean(rt.GetName()), ref: rt, topic: topicRoutes, panels: func(c *ctx, ref any) []panelSpec {
			rt, _ := ref.(*v1.ArchiveRule)
			profile := "the receiver's own"
			if p := rt.GetProfile(); p != nil {
				profile = p.GetName() + "@" + strconv.Itoa(int(p.GetVersion()))
			}
			return []panelSpec{
				rowsPanel(c, "When", []pair{{"When", orWords(rt.GetWhen(), "every study")}}),
				rowsPanel(c, "Then", []pair{{"Storage", orWords(rt.GetStorage(), "the receiver's own")}, {"Profile", profile}}),
			}
		}}
		return push(d, nil)
	}
	nl, cmd := l.start(c)
	return nl, cmd
}

// newSealVerify verifies a scope's audit log page by page and shows what the
// verification found, an intact log or the problems. While it runs the screen
// says how far it has come, and esc stops it between pages: a log of millions
// of entries takes minutes, and a stopped verification says it is no verdict
// on the whole log.
func newSealVerify(c *ctx, scope *v1.Scope) (screen, tea.Cmd) {
	d := detailScreen{base: base{c.newID()}, heading: "Audit seal of " + scopeName(scope), ref: &v1.VerifyAuditResponse{Intact: true}, loading: true, panels: sealPanels}
	d.crumbText = "audit seal"
	d.cmd = "nopacs audit verify" + auditScopeFlag(scope) + "     (checks that the audit log was not changed)"
	s := sealScreen{detailScreen: d, scope: scope, running: true}
	return s, verifySealPage(c, s.id, scope, 0)
}

// sealScreen is a verification: the detail screen with the pages of the
// verifying call folded in as they come.
type sealScreen struct {
	detailScreen
	scope *v1.Scope
	// running says a page is in flight; pages counts those that came; stopped
	// says the person stopped it before its end; failed is why a page could
	// not be checked. A verdict is drawn only when none of the three holds:
	// the totals of the pages that came before a stop or a failure say nothing
	// about the entries after them.
	running, stopped bool
	pages            int
	failed           error
}

// update folds in a page and asks for the next; the rest is the detail
// screen's. A stop (esc cancels the page in flight) ends it where it is, and a
// reload (ctrl+r, or v once it has ended) starts it again from the first entry.
func (s sealScreen) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	switch m := msg.(type) {
	case sealPageMsg:
		total, _ := s.ref.(*v1.VerifyAuditResponse)
		next, err := addSealPage(total, m.res, m.from)
		s.pages++
		switch {
		case err != nil:
			// The screen says it itself: an error made here is no call's answer,
			// so nothing else would show it.
			s.running, s.loading, s.failed = false, false, err
			return s, nil
		case next == 0:
			s.running, s.loading = false, false
			return s, nil
		}
		return s, verifySealPage(c, s.id, s.scope, next)
	case canceledMsg:
		if s.running {
			s.running, s.loading, s.stopped = false, false, true
		}
		return s, nil
	case failMsg:
		if s.running {
			s.running, s.loading, s.failed = false, false, m.err
		}
		return s, nil
	case reloadMsg:
		return s.restart(c)
	case tea.KeyPressMsg:
		if k := m.String(); k == "ctrl+r" || (k == "v" && !s.running) {
			return s.restart(c)
		}
	}
	next, cmd := s.detailScreen.update(c, msg)
	if d, ok := next.(detailScreen); ok {
		s.detailScreen = d
		return s, cmd
	}
	return next, cmd
}

// restart verifies the log again from its first entry, unless a page is still
// in flight.
func (s sealScreen) restart(c *ctx) (screen, tea.Cmd) {
	if s.running {
		return s, nil
	}
	s.ref, s.running, s.loading, s.stopped, s.failed, s.pages = &v1.VerifyAuditResponse{Intact: true}, true, true, false, nil, 0
	return s, verifySealPage(c, s.id, s.scope, 0)
}

// view draws the verification: its progress while it runs, after a stop or
// after a failure, the verdict only when every page came.
func (s sealScreen) view(c *ctx) []string {
	if !s.running && !s.stopped && s.failed == nil {
		return s.detailScreen.view(c)
	}
	total, _ := s.ref.(*v1.VerifyAuditResponse)
	state, note := "verifying", "esc stops it; what is checked so far is counted below"
	switch {
	case s.failed != nil:
		state, note = "failed: "+clean(s.failed.Error()), "this is no verdict on the whole log: ctrl+r or v starts it again from the first entry"
	case s.stopped:
		state, note = "stopped", "this is no verdict on the whole log: ctrl+r or v starts it again from the first entry"
	}
	problems := "none so far"
	if n := len(total.GetProblems()); n > 0 {
		problems = itoa(int64(n)) + " so far; the verdict lists them when it ends"
	}
	panel := rowsPanel(c, "Verification", []pair{
		{"State", state},
		{"Checked", num(total.GetEntriesChecked()) + " entries, " + num(total.GetCheckpointsChecked()) + " checkpoints, in " + num(int64(s.pages)) + " page(s)"},
		{"Problems", problems},
		{"Note", note},
	})
	return panelBodyOf(c, []panelSpec{panel}, nil)
}

// keys adds the stop to the screen's keys while it runs, and the way to verify
// again once it has ended.
func (s sealScreen) keys() []keyHelp {
	if s.running {
		return []keyHelp{{"esc", "stop"}}
	}
	return append([]keyHelp{{"v", "verify again"}}, s.detailScreen.keys()...)
}
