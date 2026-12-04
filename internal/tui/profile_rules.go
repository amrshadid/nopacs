// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"bytes"
	"context"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"google.golang.org/protobuf/proto"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file is the rules editor: a new version of a profile made from one of
// its versions by adding, changing, moving and removing its own rules and
// switching its options, each change checked by the server at once
// (ValidateProfile) with every problem shown on the rule it is in. Nothing is
// stored until the comparison with the version it came from has been read
// and a note given; it is then stored only if no other version was made
// meanwhile.

// ruleEditor is the rules editor's screen. doc is the working copy; undo
// holds the copies before each change, newest last.
type ruleEditor struct {
	base
	tenant, name string
	// from is the version the edit came from; latest is the profile's latest
	// when the edit began, which the new version is stored after.
	from, latest int32
	orig, doc    *v1.ProfileDocument
	undo         []*v1.ProfileDocument
	bases        []*v1.ProfileBase
	cursor       int
	// check is the server's answer for the working copy; checking says one is
	// on its way, gen counts them so a late answer for an older copy is
	// dropped.
	check    *v1.ValidateProfileResponse
	checking bool
	gen      int
	loaded   bool
	msg      string
	// leaving says esc was pressed once with changes not stored.
	leaving bool
}

// ruleLoadMsg is what the editor reads as it opens.
type ruleLoadMsg struct {
	v      *v1.ProfileVersion
	latest int32
	bases  []*v1.ProfileBase
}

// ruleCheckMsg is the server's check of the working copy of generation gen.
type ruleCheckMsg struct {
	gen int
	res *v1.ValidateProfileResponse
}

// ruleSetMsg is a rule from the rule form: at, a position from 0, is the
// rule it replaces, or with add the position it is put at.
type ruleSetMsg struct {
	at   int
	add  bool
	rule *v1.ProfileRule
}

// optionsSetMsg is the document with the options form's values.
type optionsSetMsg struct{ doc *v1.ProfileDocument }

// openRuleEditor opens the rules editor on a version (0 for the latest).
func openRuleEditor(c *ctx, tenant, name string, version int32) tea.Cmd {
	return push(newRuleEditor(c, tenant, name, version))
}

// newRuleEditor makes the rules editor and the read it opens with: the
// version's document, the profile's latest version and the bases.
func newRuleEditor(c *ctx, tenant, name string, version int32) (screen, tea.Cmd) {
	e := ruleEditor{base: base{c.newID()}, tenant: tenant, name: name, from: version}
	cl := c.client
	return e, c.call(e.id, func(ctx context.Context) tea.Msg {
		got, err := client.Call(ctx, cl, "profile get", func(ctx context.Context) (*v1.GetProfileVersionResponse, error) {
			return cl.Profiles.GetProfileVersion(ctx, &v1.GetProfileVersionRequest{Tenant: tenant, Name: name, Version: version})
		})
		if err != nil {
			return failMsg{err}
		}
		m := ruleLoadMsg{v: got.GetVersion(), latest: got.GetVersion().GetVersion()}
		if version != 0 {
			latest, err := client.Call(ctx, cl, "profile get", func(ctx context.Context) (*v1.GetProfileVersionResponse, error) {
				return cl.Profiles.GetProfileVersion(ctx, &v1.GetProfileVersionRequest{Tenant: tenant, Name: name})
			})
			if err != nil {
				return failMsg{err}
			}
			m.latest = latest.GetVersion().GetVersion()
		}
		bases, err := client.Call(ctx, cl, "profile bases", func(ctx context.Context) (*v1.ListProfileBasesResponse, error) {
			return cl.Profiles.ListProfileBases(ctx, &v1.ListProfileBasesRequest{})
		})
		if err != nil {
			return failMsg{err}
		}
		m.bases = bases.GetBases()
		return m
	})
}

// title names the profile and the version the edit came from.
func (e ruleEditor) title(*ctx) string {
	if !e.loaded {
		return "Rules of " + clean(e.name)
	}
	return "New version of " + clean(e.name) + " from " + versionWord(clean(e.name), e.from)
}

// command is the command that edits the same profile.
func (e ruleEditor) command(*ctx) string {
	return "nopacs profile edit " + clean(e.tenant) + " " + clean(e.name)
}

// helpTopic is the profiles' page.
func (ruleEditor) helpTopic() topic { return topicProfiles }

// editing is false: the editor takes letters as keys.
func (ruleEditor) editing() bool { return false }

// keys lists the editor's keys.
func (ruleEditor) keys() []keyHelp {
	return []keyHelp{{"up/down", "choose a rule"}, {"a", "add a rule after the one chosen"}, {"e/enter", "change the rule chosen"},
		{"d", "remove the rule chosen (u brings it back)"},
		{"u", "undo the last change"}, {"tab", "more: move the rule up or down, the options (bases, unnamed elements, date shift), store (the comparison, a note, then the next version)"}, {"esc", "back; asks again when changes are not stored"}}
}

// changed says the working copy differs from the version it came from.
func (e ruleEditor) changed() bool { return e.loaded && !proto.Equal(e.orig, e.doc) }

// update applies a message.
func (e ruleEditor) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case ruleLoadMsg:
		if msg.v.GetTermsWithheld() {
			e.msg = "this key is masked and the version has text lists, whose terms it is never answered: edit it with a key that is not masked"
			return e, nil
		}
		e.loaded, e.from, e.latest, e.bases = true, msg.v.GetVersion(), msg.latest, msg.bases
		e.orig = msg.v.GetDocument()
		if e.orig == nil {
			e.orig = &v1.ProfileDocument{}
		}
		e.doc = proto.Clone(e.orig).(*v1.ProfileDocument)
		return e.recheck(c)
	case ruleCheckMsg:
		if msg.gen == e.gen {
			e.check, e.checking = msg.res, false
		}
	case failMsg:
		e.checking = false
		e.msg = refusalLine(msg.err)
	case ruleSetMsg:
		next := e.clone()
		switch {
		case msg.add:
			at := min(max(msg.at, 0), len(next.Rules))
			next.Rules = append(next.Rules[:at], append([]*v1.ProfileRule{msg.rule}, next.Rules[at:]...)...)
			e.cursor = at
		case msg.at >= 0 && msg.at < len(next.Rules):
			next.Rules[msg.at] = msg.rule
		}
		return e.apply(c, next, "")
	case optionsSetMsg:
		return e.apply(c, msg.doc, "options changed")
	case ruleOpMsg:
		if !e.loaded {
			return e, nil
		}
		return e.operate(c, msg.op)
	case tea.KeyPressMsg:
		return e.key(c, msg)
	}
	return e, nil
}

// clone is a copy of the working document, to change.
func (e ruleEditor) clone() *v1.ProfileDocument { return proto.Clone(e.doc).(*v1.ProfileDocument) }

// apply makes next the working copy, keeping the one before for undo, and
// asks the server to check it.
func (e ruleEditor) apply(c *ctx, next *v1.ProfileDocument, note string) (screen, tea.Cmd) {
	e.undo = append(e.undo, e.doc)
	e.doc, e.msg, e.leaving = next, note, false
	e.cursor = min(e.cursor, max(len(next.GetRules())-1, 0))
	return e.recheck(c)
}

// recheck asks the server to check the working copy under a new generation.
func (e ruleEditor) recheck(c *ctx) (screen, tea.Cmd) {
	e.gen++
	e.checking = true
	cl, gen, tenant, doc := c.client, e.gen, e.tenant, e.clone()
	return e, c.call(e.id, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "profile validate", func(ctx context.Context) (*v1.ValidateProfileResponse, error) {
			return cl.Profiles.ValidateProfile(ctx, &v1.ValidateProfileRequest{Tenant: tenant, Document: doc})
		})
		return answer(res, err, func(r *v1.ValidateProfileResponse) tea.Msg { return ruleCheckMsg{gen: gen, res: r} })
	})
}

// key applies a key press.
func (e ruleEditor) key(c *ctx, k tea.KeyPressMsg) (screen, tea.Cmd) {
	name := k.String()
	if name == "esc" {
		if e.changed() && !e.leaving {
			e.leaving = true
			e.msg = "the changes are not stored: esc again leaves them, tab then store keeps them"
			return e, nil
		}
		return e, back(false, "")
	}
	e.leaving = false
	if !e.loaded {
		return e, nil
	}
	n := len(e.doc.GetRules())
	switch name {
	case "up", "k":
		e.cursor = max(e.cursor-1, 0)
	case "down", "j":
		e.cursor = min(e.cursor+1, max(n-1, 0))
	case "a":
		return e, push(newRuleForm(c, e.id, e.name, nil, min(e.cursor+1, n), true), nil)
	case "e", "enter":
		if n == 0 {
			e.msg = "no rule of its own yet: a adds one"
			return e, nil
		}
		return e, push(newRuleForm(c, e.id, e.name, e.doc.GetRules()[e.cursor], e.cursor, false), nil)
	case "d":
		if n == 0 {
			return e, nil
		}
		next := e.clone()
		gone := next.Rules[e.cursor]
		next.Rules = append(next.Rules[:e.cursor], next.Rules[e.cursor+1:]...)
		return e.apply(c, next, "removed rule "+strconv.Itoa(e.cursor+1)+" "+clean(gone.GetName())+": u brings it back")
	case "u":
		if len(e.undo) == 0 {
			e.msg = "nothing to undo"
			return e, nil
		}
		e.doc, e.undo = e.undo[len(e.undo)-1], e.undo[:len(e.undo)-1]
		e.msg = "undone"
		return e.recheck(c)
	case "tab":
		return e, push(newActionMenu(c, "the rules", e, e.menu()), nil)
	}
	return e, nil
}

// ruleOpMsg asks the editor for an operation from its menu: "up" or "down" to
// move the rule chosen, "options" or "store".
type ruleOpMsg struct{ op string }

// menu is the editor's operations that are not a letter: moving the rule
// chosen, the options of the version and storing it. The menu is what tab
// opens.
func (e ruleEditor) menu() []action {
	op := func(key, help, op string) action {
		return action{key: key, help: help, do: func(*ctx, screen, any) tea.Cmd {
			return func() tea.Msg { return deliverMsg{to: e.id, msg: ruleOpMsg{op: op}} }
		}}
	}
	return []action{op("[", "move the rule chosen up", "up"), op("]", "move the rule chosen down", "down"),
		op("o", "options: bases, unnamed elements, date shift", "options"),
		op("s", "store: the comparison, a note, then the next version", "store")}
}

// operate does an operation of the menu.
func (e ruleEditor) operate(c *ctx, op string) (screen, tea.Cmd) {
	n := len(e.doc.GetRules())
	switch op {
	case "up", "down":
		to := e.cursor - 1
		if op == "down" {
			to = e.cursor + 1
		}
		if to < 0 || to >= n {
			return e, nil
		}
		next := e.clone()
		next.Rules[e.cursor], next.Rules[to] = next.Rules[to], next.Rules[e.cursor]
		e.cursor = to
		return e.apply(c, next, "moved: a later rule wins over an earlier one equally specific")
	case "options":
		return e, push(newOptionsForm(c, e.id, e.name, e.clone(), e.bases), nil)
	case "store":
		return e.store(c)
	}
	return e, nil
}

// store opens the comparison and the note, once the server has checked the
// working copy and found no problem.
func (e ruleEditor) store(c *ctx) (screen, tea.Cmd) {
	switch {
	case e.checking:
		e.msg = "the server is still checking the last change; store again once it has answered"
		return e, nil
	case e.check == nil:
		e.msg = "the server has not checked the rules; change one to check again"
		return e, nil
	case len(e.check.GetProblems()) > 0:
		e.msg = "not stored: " + plural(len(e.check.GetProblems()), "problem") + " to fix first, shown on their rules"
		return e, nil
	}
	before, err := profile.FormatDocument(e.orig)
	after, err2 := profile.FormatDocument(e.doc)
	if err != nil || err2 != nil {
		e.msg = "the document cannot be written: " + fault.Message(cmpErr(err, err2))
		return e, nil
	}
	if bytes.Equal(before, after) {
		e.msg = "nothing changed: no version would be made"
		return e, nil
	}
	tenant, name := e.tenant, e.name
	d := storeDraft{tenant: tenant, name: name, from: e.from, latest: e.latest, doc: e.clone(), before: before, after: after,
		warnings: e.check.GetWarnings(), pop: 1, cmd: "nopacs profile edit " + clean(tenant) + " " + clean(name),
		startOver: func(c *ctx) tea.Cmd { return openRuleEditor(c, tenant, name, 0) }}
	return e, push(newStoreScreen(c, d), nil)
}

// cmpErr is the first of two errors that is not nil.
func cmpErr(a, b error) error {
	if a != nil {
		return a
	}
	return b
}

// problemsByRule groups a check's problems and warnings by the rule they are
// in, from 1; those of the document as a whole are under 0.
func problemsByRule(res *v1.ValidateProfileResponse) map[int][]string {
	out := map[int][]string{}
	add := func(p *v1.ProfileProblem, warn bool) {
		text := p.GetMessage()
		if p.GetField() != "" {
			text = p.GetField() + ": " + text
		}
		if warn {
			text = "warning: " + text
		}
		out[int(p.GetRule())] = append(out[int(p.GetRule())], text)
	}
	for _, p := range res.GetProblems() {
		add(p, false)
	}
	for _, p := range res.GetWarnings() {
		add(p, true)
	}
	return out
}

// view draws the options, the check's outcome and the rules, each with its
// problems under it, scrolled so the rule chosen is on screen.
func (e ruleEditor) view(c *ctx) []string {
	if !e.loaded {
		lines := []string{c.st.faint("reading the version and the bases")}
		if e.msg != "" {
			lines = append(lines, c.st.bad(trunc(clean(e.msg), c.w)))
		}
		return lines
	}
	w := c.w
	shift := "as the bases say"
	if d := e.doc.GetDateShiftDays(); d > 0 {
		shift = strconv.Itoa(int(d)) + " days"
	}
	head := []string{
		trunc("Stored as the next version only after the comparison and a note; each change is checked by the server now.", w),
		trunc("Bases: "+orWords(clean(strings.Join(e.doc.GetBases(), ", ")), "none")+"   Unnamed: "+enumText(e.doc.GetUnnamed().String(), "UNNAMED_ELEMENTS_")+
			"   Date shift: "+shift, w),
	}
	byRule := problemsByRule(e.check)
	switch {
	case e.checking:
		head = append(head, c.st.faint("checking with the server…"))
	case e.check != nil && len(e.check.GetProblems()) > 0:
		head = append(head, c.st.bad(trunc("refused: "+plural(len(e.check.GetProblems()), "problem")+", shown on their rules; fix them before you store", w)))
	case e.check != nil:
		head = append(head, c.st.good(trunc("the server takes it: no problem, "+plural(len(e.check.GetWarnings()), "warning"), w)))
	}
	for _, p := range byRule[0] {
		head = append(head, c.st.bad(trunc("  document: "+clean(p), w)))
	}
	head = append(head, "", c.st.bold(trunc("Its own rules, in order ("+itoa(int64(len(e.doc.GetRules())))+"): a later rule wins over an earlier one equally specific", w)))
	var body []string
	at := 0
	for i, r := range e.doc.GetRules() {
		if i == e.cursor {
			at = len(body)
		}
		prefix := "  "
		if i == e.cursor {
			prefix = selMarker
		}
		line := trunc(prefix+strconv.Itoa(i+1)+" "+clean(output.Dash(r.GetName()))+"  "+clean(ruleText(r)), w)
		if i == e.cursor {
			line = c.st.bold(line)
		}
		body = append(body, line)
		for _, p := range byRule[i+1] {
			style := c.st.bad
			if strings.HasPrefix(p, "warning: ") {
				style = c.st.warn
			}
			body = append(body, style(trunc("      "+clean(p), w)))
		}
	}
	if len(e.doc.GetRules()) == 0 {
		body = append(body, c.st.faint("  none of its own: a adds one; its bases decide every element"))
	}
	tail := []string{}
	if e.msg != "" {
		tail = append(tail, "", trunc(clean(e.msg), w))
	}
	room := max(c.bodyHeight()-len(head)-len(tail), 1)
	from := min(max(at-room/2, 0), max(len(body)-room, 0))
	body = body[from:min(from+room, len(body))]
	return append(append(head, body...), tail...)
}

// newRuleForm asks for one rule: a new one put at position at, or the rule
// prev at position at changed. The rule goes back to the editor, which
// checks it with the server.
func newRuleForm(c *ctx, editor int, name string, prev *v1.ProfileRule, at int, add bool) screen {
	heading := "Change rule " + strconv.Itoa(at+1) + " of " + clean(name)
	if add {
		heading = "Add a rule to " + clean(name)
	}
	f := formScreen{base: base{c.newID()}, heading: heading, topic: topicProfiles, verb: "keep it", refusal: true,
		intro:  []string{"What the rule selects, what it does and when. It goes into the working copy and the server checks it at once; nothing is stored yet."},
		fields: ruleFields(prev),
		cmd:    "nopacs profile edit TENANT " + clean(name),
	}
	f.changed = func(_ *ctx, f formScreen, i int) (formScreen, tea.Cmd) { return ruleFormChanged(f, i), nil }
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		r, err := ruleFromForm(f, prev)
		if err != nil {
			return nil, err
		}
		m := ruleSetMsg{at: at, add: add, rule: r}
		return func() tea.Msg {
			return backMsg{then: func() tea.Msg { return deliverMsg{to: editor, msg: m} }}
		}, nil
	}
	return f
}

// newOptionsForm asks for the profile's bases, the default for an element no
// rule names and the largest date shift.
func newOptionsForm(c *ctx, editor int, name string, doc *v1.ProfileDocument, bases []*v1.ProfileBase) screen {
	f := formScreen{base: base{c.newID()}, heading: "Options of " + clean(name), topic: topicProfiles, verb: "keep them", refusal: true,
		intro:  []string{"The bases a profile starts from: the PS3.15 Annex E profile and, after it, the options that override it (E.3), as the server ships them. Its own rules win over its bases'."},
		fields: optionFields(doc, bases),
		cmd:    "nopacs profile bases",
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		next := proto.Clone(doc).(*v1.ProfileDocument)
		if err := applyOptions(next, f); err != nil {
			return nil, err
		}
		m := optionsSetMsg{doc: next}
		return func() tea.Msg {
			return backMsg{then: func() tea.Msg { return deliverMsg{to: editor, msg: m} }}
		}, nil
	}
	return f
}
