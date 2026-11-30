package tui

import (
	"strconv"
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
// form that sends the list a filterSetMsg. Each read follows pages until the
// screen is filled or auditReadPages are read, and the pane under the table
// says how many entries the rows were found in.
func newAuditListOf(c *ctx, f auditFilter) (screen, tea.Cmd) {
	l := newList(c, topicAudit, auditHeading(f), auditColumns(f.scope), "no entry")
	l.params = f
	l.crumbText = "audit log"
	l.cmdOf = func(l listScreen) string { return auditCommand(l.params.(auditFilter)) }
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd {
		return auditPage(c, l.id, l.gen, token, l.params.(auditFilter), l.rowsShown(c)+pageAhead)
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
		{key: "f", help: "filter by outcome and key", do: func(c *ctx, self screen, _ any) tea.Cmd {
			cur, _ := self.(listScreen)
			return push(newAuditFilter(c, cur.id, cur.params.(auditFilter)), nil)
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
		f.bounded = msg.bounded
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
		f.outcome, f.keyID = msg.outcome, msg.keyID
		return auditRestart(c, l, f)
	case reloadMsg:
		return auditRestart(c, l, f)
	case tea.KeyPressMsg:
		if msg.String() == "ctrl+r" && !l.filtering {
			return auditRestart(c, l, f)
		}
	}
	return l, nil, false
}

// auditRestart reads the list again from its newest entry with the filter f.
func auditRestart(c *ctx, l listScreen, f auditFilter) (listScreen, tea.Cmd, bool) {
	f.read, f.bounded = 0, false
	l.params, l.heading, l.empty = f, auditHeading(f), "no entry"
	nl, cmd := l.start(c)
	return nl, cmd, true
}

// auditEmpty is what an audit list says when its view kept no entry of those
// read: where it stopped, and what shows more.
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
	switch {
	case f.bounded:
		what += " among the " + num(int64(f.read)) + " newest entries read; move down to read further"
	case more:
		what += " yet; move down to read further"
	case f.read > 0:
		what += " among the " + num(int64(f.read)) + " entries of the log"
	}
	if f.view != viewEverything {
		what += "; s shows " + f.view.next().name()
	}
	return what
}

// auditSummary says how many rows the view kept of the entries read, and why
// the reading stopped when it stopped at its bound.
func auditSummary(l listScreen) string {
	f := l.params.(auditFilter)
	if !l.loaded {
		return ""
	}
	shown := num(int64(len(l.rows)))
	read := num(int64(f.read))
	var s string
	switch f.view {
	case viewEverything:
		s = "every entry: " + shown + " shown of " + read + " read"
	case viewRefusals:
		s = "refused entries: " + shown + " shown of " + read + " read"
	default:
		s = "changes and refusals: " + shown + " shown of " + read + " entries read; reads are left out"
	}
	switch {
	case f.bounded:
		s += "; stopped after " + strconv.Itoa(auditReadPages) + " pages, move down to read on"
	case l.next == "":
		s += "; that is the whole log"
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
	if f.start != nil {
		cmd += " --since " + f.start.AsTime().UTC().Format("2006-01-02T15:04:05Z")
	}
	if f.end != nil {
		cmd += " --until " + f.end.AsTime().UTC().Format("2006-01-02T15:04:05Z")
	}
	return cmd + auditCommandNote
}

// auditCommandNote follows the audit list's command on the hint line: the
// command lists reads too, which the list's first view leaves out.
const auditCommandNote = "     (every entry, newest first)"

// newAuditFilter makes the form that asks which outcome and which key's entries
// to show, and tells the list with the given id.
func newAuditFilter(c *ctx, listID int, cur auditFilter) screen {
	sel := 0
	for i, w := range outcomeChoices {
		if outcomeFromChoice(w) == cur.outcome {
			sel = i
		}
	}
	f := formScreen{
		base:    base{c.newID()},
		heading: "Filter the audit log",
		fields: []formField{
			{label: "Outcome", choices: outcomeChoices, sel: sel},
			{label: "Key id", hint: "leave empty for every key", in: field{}.set(cur.keyID), keyID: true},
		},
		verb: "filter",
	}
	f.submit = func(_ *ctx, f formScreen) (tea.Cmd, error) {
		keyID := f.value(1)
		if keyID != "" {
			if err := output.CheckKeyID(keyID); err != nil {
				return nil, err
			}
		}
		set := filterSetMsg{outcome: outcomeFromChoice(f.value(0)), keyID: keyID}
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
