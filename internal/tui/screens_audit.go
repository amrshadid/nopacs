// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// outcomeChoices are the words of the audit filter's outcome; "any" asks for
// every outcome.
var outcomeChoices = []string{"any", "done", "refused", "failed"}

// outcomeFromChoice is the outcome a choice word stands for.
func outcomeFromChoice(word string) v1.AuditOutcome {
	switch word {
	case "done":
		return v1.AuditOutcome_AUDIT_OUTCOME_DONE
	case "refused":
		return v1.AuditOutcome_AUDIT_OUTCOME_REFUSED
	case "failed":
		return v1.AuditOutcome_AUDIT_OUTCOME_FAILED
	}
	return v1.AuditOutcome_AUDIT_OUTCOME_UNSPECIFIED
}

// auditViewMsg tells an audit list to show its next view.
type auditViewMsg struct{}

// auditHeading words the heading of an audit list with its view and filter.
func auditHeading(f auditFilter) string {
	h := "Audit log of " + scopeName(f.scope) + " · " + f.view.name()
	if f.outcome != v1.AuditOutcome_AUDIT_OUTCOME_UNSPECIFIED {
		h += ", " + output.Outcome(f.outcome) + " only"
	}
	if f.keyID != "" {
		h += ", key " + clean(f.keyID)
	}
	if f.requestID != "" {
		h += ", request " + clean(f.requestID)
	}
	if f.object != "" {
		h += ", about " + clean(f.object)
	}
	if f.method != "" {
		h += ", " + methodOf(f.method).words
	}
	return h
}

// auditColumns are the columns of an audit list: the tenant only on the
// installation's list, where entries of several may stand.
func auditColumns(scope *v1.Scope) []column {
	// What the entry did is the column a person reads, so it keeps the most
	// room when the terminal is narrow; the object is cut first, and the pane
	// under the table says it whole.
	cols := []column{{"TIME", 15, 16}, {"OUTCOME", 7, 7}, {"WHO", 6, 16}, {"WHAT", 20, 34}}
	if scope.GetTenant() == "" {
		cols = append(cols, column{"TENANT", 6, 16})
	}
	return append(cols, column{"OBJECT", 6, 30})
}

// newAuditList makes the audit log of a scope, newest first, showing the
// changes and refusals: the list the menu and a tenant's screen open.
func newAuditList(c *ctx, scope *v1.Scope) (screen, tea.Cmd) {
	return newAuditListOf(c, auditFilter{scope: scope})
}

// newAuditListOf makes an audit list for a filter. Its view key steps through
// changes and refusals, everything, and refusals only; the filter key opens a
// form that sends the list a filterSetMsg. The server answers each view as
// it is (the changes without the reads), one page a read.
func newAuditListOf(c *ctx, f auditFilter) (screen, tea.Cmd) {
	l := newList(c, topicAudit, auditHeading(f), auditColumns(f.scope), "no entry")
	l.params = f
	l.crumbText = "audit log"
	l.cmdOf = func(l listScreen) string { return auditCommand(l.params.(auditFilter)) }
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd {
		return auditPage(c, l.id, l.gen, token, l.params.(auditFilter))
	}
	l.open = func(c *ctx, l listScreen, r row) tea.Cmd {
		e, _ := r.ref.(*v1.AuditEntry)
		f := l.params.(auditFilter)
		s, cmd := newAuditDetail(c, e, f.scope, f.names)
		return push(s, cmd)
	}
	l.paneRows = 6
	l.pane = auditPane
	l.onMsg = auditListMsg
	l.actions = auditActions(c, f.scope, f.view)
	nl, cmd := l.start(c)
	return nl, cmd
}

// auditActions are the keys of an audit list; the view key says which view it
// shows next.
func auditActions(c *ctx, scope *v1.Scope, v auditView) []action {
	acts := []action{
		{key: "s", help: "show " + v.next().name(), do: func(c *ctx, self screen, _ any) tea.Cmd {
			cur, _ := self.(listScreen)
			id := cur.id
			return func() tea.Msg { return deliverMsg{to: id, msg: auditViewMsg{}} }
		}},
		{key: "f", help: "filter by outcome, key, object and method", do: func(c *ctx, self screen, _ any) tea.Cmd {
			cur, _ := self.(listScreen)
			return newAuditFilterFlow(c, cur.id, cur.params.(auditFilter))
		}},
		{key: "v", help: "verify seal", do: func(c *ctx, self screen, _ any) tea.Cmd {
			cur, _ := self.(listScreen)
			s, cmd := newSealVerify(c, cur.params.(auditFilter).scope)
			return push(s, cmd)
		}},
		{key: "p", help: "public keys", do: func(c *ctx, _ screen, _ any) tea.Cmd {
			s, cmd := newAuditKeys(c)
			return push(s, cmd)
		}},
	}
	// The export is the admin's of the log: the entries name who did what.
	if scopeAdmin(c, scope) && !c.acc.maskedKey() {
		acts = append(acts, action{key: "x", help: "export to a file", do: func(c *ctx, _ screen, _ any) tea.Cmd {
			return push(newAuditExportForm(c, scope), nil)
		}})
	}
	return acts
}

// auditListMsg handles what only an audit list knows: a read's answer, which
// carries its count and the keys' names; a new view or filter; and a reload,
// which starts the reading again, since rows the view left out were not kept.
func auditListMsg(c *ctx, l listScreen, msg tea.Msg) (listScreen, tea.Cmd, bool) {
	f := l.params.(auditFilter)
	switch msg := msg.(type) {
	case auditPageMsg:
		if msg.page.gen != l.gen {
			return l, nil, true
		}
		f.read += msg.read
		if msg.namesRead && !f.namesRead {
			f.names, f.namesRead = msg.names, true
		}
		l.params = f
		l.empty = auditEmpty(f, msg.page.next != "")
		next, cmd := l.page(c, msg.page)
		nl, _ := next.(listScreen)
		return nl, cmd, true
	case auditViewMsg:
		f.view = f.view.next()
		l.actions = auditActions(c, f.scope, f.view)
		return auditRestart(c, l, f)
	case filterSetMsg:
		f.outcome, f.keyID, f.object, f.method = msg.outcome, msg.keyID, msg.object, msg.method
		return auditRestart(c, l, f)
	case reloadMsg:
		return auditRestart(c, l, f)
	case tea.KeyPressMsg:
		if msg.String() == "ctrl+r" {
			return auditRestart(c, l, f)
		}
	}
	return l, nil, false
}

// auditRestart reads the list again from its newest entry with the filter f.
func auditRestart(c *ctx, l listScreen, f auditFilter) (listScreen, tea.Cmd, bool) {
	f.read = 0
	l.params, l.heading, l.empty = f, auditHeading(f), "no entry"
	nl, cmd := l.start(c)
	return nl, cmd, true
}

// auditEmpty is what an audit list says when the server answered no entry
// of its view, and what shows more.
func auditEmpty(f auditFilter, more bool) string {
	what := "no entry"
	switch f.view {
	case viewChanges:
		what = "no change or refusal"
	case viewRefusals:
		what = "no refused entry"
	}
	if f.requestID != "" {
		what += " of this request"
	}
	if f.object != "" {
		what += " about " + clean(f.object)
	}
	if more {
		what += " yet; move down to read further"
	}
	if f.view != viewEverything {
		what += "; tab, then show " + f.view.next().name()
	}
	return what
}

// auditSummary says what the list shows, how many rows it holds, and
// whether that is the whole log.
func auditSummary(l listScreen) string {
	f := l.params.(auditFilter)
	if !l.loaded {
		return ""
	}
	shown := num(int64(len(l.rows)))
	var s string
	switch f.view {
	case viewEverything:
		s = "every entry: " + shown + " shown"
	case viewRefusals:
		s = "refused entries: " + shown + " shown"
	default:
		s = "changes and refusals: " + shown + " shown; the server leaves the reads out"
	}
	if l.next == "" {
		s += "; that is the whole log"
	} else {
		s += "; move down to read on"
	}
	return s
}

// auditPane is what an audit list shows under its table: how many rows the
// view kept of the entries read, then what the selected entry did, who did
// it, and why it was refused, in words. Lines that do not fit are left out,
// never cut.
func auditPane(c *ctx, l listScreen, sel *row) []string {
	room := l.paneRoom(c)
	lines := fold(auditSummary(l), c.w)
	for i := range lines {
		lines[i] = c.st.faint(lines[i])
	}
	if sel != nil {
		if e, ok := sel.ref.(*v1.AuditEntry); ok {
			f := l.params.(auditFilter)
			m := methodOf(e.GetMethod())
			var on []string
			if t := e.GetTenant(); t != "" {
				on = append(on, "tenant "+t)
			}
			if o := e.GetObject(); o != "" {
				on = append(on, o)
			}
			ps := present([]pair{
				{"What", m.words + " (" + auditKind(e) + ")"},
				{"Why", e.GetReason()},
				{"On", strings.Join(on, ", ")},
				{"Who", auditWho(e, f.names)},
			})
			lines = append(lines, labeledLines(c, ps, c.w)...)
		}
	}
	return lines[:min(len(lines), room)]
}

// auditCommand is the command that lists the same entries.
func auditCommand(f auditFilter) string {
	cmd := "nopacs audit list" + auditScopeFlag(f.scope)
	if f.keyID != "" {
		cmd += " --key-id " + clean(f.keyID)
	}
	switch {
	case f.outcome != v1.AuditOutcome_AUDIT_OUTCOME_UNSPECIFIED:
		cmd += " --outcome " + output.Outcome(f.outcome)
	case f.view == viewRefusals:
		cmd += " --outcome refused"
	}
	if f.view == viewChanges {
		cmd += " --exclude-reads"
	}
	if f.requestID != "" {
		cmd += " --request-id " + clean(f.requestID)
	}
	if f.object != "" {
		cmd += " --object " + clean(f.object)
	}
	if f.method != "" {
		cmd += " --method " + clean(f.method)
	}
	return cmd + auditCommandNote
}

// auditCommandNote follows the audit list's command on the hint line.
const auditCommandNote = "     (newest first)"

// everyKey is the choice of the audit filter's key that asks for no key in
// particular.
const everyKey = "every key"

// newAuditFilterFlow reads the keys the caller may list (every key for an
// admin on the installation, else the keys that hold a grant on the tenant)
// and opens the form that asks which outcome and which key's entries to show,
// and tells the list with the given id.
func newAuditFilterFlow(c *ctx, listID int, cur auditFilter) tea.Cmd {
	tenant := cur.scope.GetTenant()
	want := choiceWant{allKeys: true}
	if tenant != "" {
		want = choiceWant{tenantKeys: true}
	}
	return withChoices(c, tenant, "Filter the audit log", "nopacs audit list"+auditScopeFlag(cur.scope)+" --key-id KEY --outcome OUTCOME", want,
		func(c *ctx, set choiceSet) screen {
			f := newAuditFilter(c, listID, cur, set.picks[pickKey])
			if want.allKeys {
				// Every key was asked for, so a long list is cut and narrows by
				// the server's id prefix.
				ff := f.(formScreen)
				ff.fields[1].pick.cut = set.cut[pickKey]
				ff.fields[1].pick.narrow = keyNarrow(set.picks[pickKey], c.loc)
				return ff
			}
			return f
		})
}

// The labels of the audit filter's fields.
const (
	lblAuditObject = "About"
	lblAuditMethod = "Method"
)

// newAuditFilter makes the form that asks which outcome and which key's entries
// to show, the key picked from keys; with none read the key's id may be typed.
// On a tenant's log it also asks which patient, study or series the entries
// are about, by labels (who read or changed it), and on every log which
// method, by its full name or Service/Method; the server checks both.
func newAuditFilter(c *ctx, listID int, cur auditFilter, keys []pickItem) screen {
	sel := 0
	for i, w := range outcomeChoices {
		if outcomeFromChoice(w) == cur.outcome {
			sel = i
		}
	}
	items := append([]pickItem{{word: everyKey, desc: "no filter by key"}}, keys...)
	key := pickerField("Key", "the key whose entries to show; every key shows all", "key", items, orWords(cur.keyID, everyKey))
	key.keyID = true
	key.pick.typed = output.CheckKeyID
	f := formScreen{
		base:    base{c.newID()},
		heading: "Filter the audit log",
		fields:  []formField{{label: "Outcome", choices: outcomeChoices, sel: sel}, key},
		verb:    "filter",
		topic:   topicAudit,
	}
	if cur.scope.GetTenant() != "" {
		// Patients, studies and series are in a tenant's log only.
		f.fields = append(f.fields, filled(lblAuditObject, "a patient, study or series by its labels, PATIENT/STUDY/SERIES: who read or changed it and what is under it; empty for all", cur.object))
	}
	f.fields = append(f.fields, filled(lblAuditMethod, "one method's entries, such as DataService/ReadFiles; empty for every method", cur.method))
	f.cmdOf = func(f formScreen) string {
		cmd := "nopacs audit list" + auditScopeFlag(cur.scope)
		if k := f.valueOf("Key"); k != "" && k != everyKey {
			cmd += " --key-id " + clean(k)
		}
		if o := f.value(0); o != outcomeChoices[0] {
			cmd += " --outcome " + o
		}
		if o := f.valueOf(lblAuditObject); o != "" {
			cmd += " --object " + clean(o)
		}
		if m := f.valueOf(lblAuditMethod); m != "" {
			cmd += " --method " + clean(m)
		}
		return cmd
	}
	f.submit = func(_ *ctx, f formScreen) (tea.Cmd, error) {
		keyID := f.valueOf("Key")
		if keyID == everyKey {
			keyID = ""
		}
		if keyID != "" {
			if err := output.CheckKeyID(keyID); err != nil {
				return nil, err
			}
		}
		set := filterSetMsg{outcome: outcomeFromChoice(f.value(0)), keyID: keyID, object: f.valueOf(lblAuditObject), method: f.valueOf(lblAuditMethod)}
		return tea.Batch(back(false, ""), func() tea.Msg { return deliverMsg{to: listID, msg: set} }), nil
	}
	return f
}

// auditScopeFlag is the flag that narrows a command to a tenant, or nothing for
// the installation, for the hint line.
func auditScopeFlag(sc *v1.Scope) string {
	if t := sc.GetTenant(); t != "" {
		return " --tenant " + clean(t)
	}
	return ""
}

// grantScopeFlag is the flags that make a grant list the one on screen.
func grantScopeFlag(f grantFilter) string {
	if f.keyID != "" {
		return " --key-id " + clean(f.keyID)
	}
	if t := f.scope.GetTenant(); t != "" {
		return " --tenant " + clean(t)
	}
	return " --installation"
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
	d.actions = []action{{key: "c", help: "checkpoints", group: "Open", do: func(c *ctx, _ screen, _ any) tea.Cmd {
		s, cmd := newCheckpointList(c, scope)
		return push(s, cmd)
	}}, {key: "v", help: "verify again", group: "Open", do: func(c *ctx, self screen, _ any) tea.Cmd {
		id := self.sid()
		return func() tea.Msg { return deliverMsg{to: id, msg: reloadMsg{}} }
	}}}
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
		if k := m.String(); k == "ctrl+r" {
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
		state, note = "failed: "+clean(s.failed.Error()), "this is no verdict on the whole log: ctrl+r or choosing verify again starts it again from the first entry"
	case s.stopped:
		state, note = "stopped", "this is no verdict on the whole log: ctrl+r or choosing verify again starts it again from the first entry"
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
	return append([]keyHelp{{"ctrl+r", "verify again"}}, s.detailScreen.keys()...)
}
