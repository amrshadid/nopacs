// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"google.golang.org/protobuf/proto"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file is the rule set editor: a new version of a receiver's routing
// rules made from one of its versions (or from none) by adding, changing,
// moving and removing discard and archive rules, each archive rule built from
// a match, a storage and a profile version picked from what the tenant holds. Nothing is stored
// until the version is made, and a made version is not running: it is tried
// on the receiver's latest studies, and only the result of that offers to run
// it. The forward rules of the version it came from are kept as they are.

// ruleSetEditor is the editor's screen. doc is the working copy; undo holds
// the copies before each change, newest last. cursor is a place in the rules
// as they are drawn: the discard rules, then the archive rules.
type ruleSetEditor struct {
	base
	tenant, receiver string
	// from is the version the edit came from, 0 when it began from none.
	from      int32
	orig, doc *v1.RuleSet
	undo      []*v1.RuleSet
	cursor    int
	loaded    bool
	msg       string
	// leaving says esc was pressed once with changes not made.
	leaving bool
	// choices are the tenant's storages and profiles the rule form picks from.
	choices choiceSet
}

// ruleSetLoadMsg is what the editor reads as it opens: the version it starts
// from and the tenant's storages and profiles.
type ruleSetLoadMsg struct {
	rs  *v1.RuleSet
	set choiceSet
}

// ruleSetRuleMsg is a rule from the rule form: at, a position from 0, is the
// rule it replaces, or with add the position it is put at.
type ruleSetRuleMsg struct {
	at   int
	add  bool
	rule *v1.ArchiveRule
}

// ruleSetOpMsg asks the editor for an operation of its menu: "up" or "down"
// to move the rule chosen, "discard" to add a discard rule, "unmatched" or
// "make".
type ruleSetOpMsg struct{ op string }

// newRuleSetEditor makes the editor and the read it opens with. start is the
// version it starts from, when the caller holds it already; nil starts from the
// receiver's running version, or from no rules when it runs none.
func newRuleSetEditor(c *ctx, tenant, receiver string, start *v1.RuleSet) (screen, tea.Cmd) {
	return newRuleSetEditorFrom(c, tenant, receiver, start, start.GetVersion())
}

// newRuleSetEditorFrom is newRuleSetEditor for a version only named: the
// editor reads it.
func newRuleSetEditorFrom(c *ctx, tenant, receiver string, start *v1.RuleSet, from int32) (screen, tea.Cmd) {
	e := ruleSetEditor{base: base{c.newID()}, tenant: tenant, receiver: receiver, from: from}
	cl := c.client
	return e, c.call(e.id, func(ctx context.Context) tea.Msg {
		set, err := readChoices(ctx, cl, tenant, choiceWant{storages: true, profiles: true})
		if err != nil {
			return failMsg{err}
		}
		rs := start
		if rs == nil {
			got, err := client.Call(ctx, cl, "route get", func(ctx context.Context) (*v1.GetRuleSetResponse, error) {
				return cl.Routes.GetRuleSet(ctx, &v1.GetRuleSetRequest{Tenant: tenant, Receiver: receiver, Version: from})
			})
			switch {
			case err == nil:
				rs = got.GetRuleSet()
			case from == 0 && fault.KindOf(err) == fault.NotFound:
				// The receiver runs no rule set: the first is built from nothing.
				rs = &v1.RuleSet{}
			default:
				return failMsg{err}
			}
		}
		return ruleSetLoadMsg{rs: rs, set: set}
	})
}

// title names the receiver the version is for.
func (e ruleSetEditor) title(*ctx) string { return "Make a rule set version for " + clean(e.receiver) }

// command is the command that makes a version from a file of the same rules.
func (e ruleSetEditor) command(*ctx) string {
	return "nopacs route create " + shellArg(e.tenant) + " " + shellArg(e.receiver) + " FILE"
}

// helpTopic is the rule sets' page.
func (ruleSetEditor) helpTopic() topic { return topicRuleSets }

// editing is false: the editor takes letters as keys.
func (ruleSetEditor) editing() bool { return false }

// keys lists the editor's keys.
func (ruleSetEditor) keys() []keyHelp {
	return []keyHelp{{"up/down", "choose a rule"}, {"a", "add an archive rule after the one chosen"}, {"x", "add a discard rule, which drops files as they arrive"}, {"e/enter", "change the rule chosen"},
		{"d", "remove the rule chosen (u brings it back)"}, {"u", "undo the last change"},
		{"m", "make the version from these rules: not running until you run it"},
		{"tab", "more: move the rule up or down, what happens to a study no rule chooses"},
		{"esc", "back; asks again when changes are not made"}}
}

// changed says the working copy differs from the version it came from.
func (e ruleSetEditor) changed() bool { return e.loaded && !proto.Equal(e.orig, e.doc) }

// update applies a message.
func (e ruleSetEditor) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case ruleSetLoadMsg:
		e.loaded, e.choices = true, msg.set
		e.orig = proto.Clone(msg.rs).(*v1.RuleSet)
		// What the server answers about a stored version is not part of the
		// rules a new one is made from.
		e.orig.Receiver, e.orig.Version, e.orig.CreateTime, e.orig.CreatedByKey, e.orig.Active = "", 0, nil, "", false
		e.doc = proto.Clone(e.orig).(*v1.RuleSet)
		e.from = msg.rs.GetVersion()
	case failMsg:
		e.msg = refusalLine(msg.err)
	case ruleSetRuleMsg:
		next := e.clone()
		switch {
		case msg.add:
			at := min(max(msg.at, 0), len(next.ArchiveRules))
			next.ArchiveRules = append(next.ArchiveRules[:at], append([]*v1.ArchiveRule{msg.rule}, next.ArchiveRules[at:]...)...)
			e.cursor = at + len(next.DiscardRules)
		case msg.at >= 0 && msg.at < len(next.ArchiveRules):
			next.ArchiveRules[msg.at] = msg.rule
		}
		return e.apply(next, ""), nil
	case discardRuleMsg:
		return e.putDiscard(msg), nil
	case ruleSetOpMsg:
		if !e.loaded {
			return e, nil
		}
		return e.operate(c, msg.op)
	case tea.KeyPressMsg:
		return e.key(c, msg)
	}
	return e, nil
}

// clone is a copy of the working rules, to change.
func (e ruleSetEditor) clone() *v1.RuleSet { return proto.Clone(e.doc).(*v1.RuleSet) }

// apply makes next the working copy, keeping the one before for undo.
func (e ruleSetEditor) apply(next *v1.RuleSet, note string) ruleSetEditor {
	e.undo = append(e.undo, e.doc)
	e.doc, e.msg, e.leaving = next, note, false
	e.cursor = min(e.cursor, max(ruleCount(next)-1, 0))
	return e
}

// ruleCount is how many rules the cursor moves over.
func ruleCount(rs *v1.RuleSet) int { return len(rs.GetDiscardRules()) + len(rs.GetArchiveRules()) }

// key applies a key press.
func (e ruleSetEditor) key(c *ctx, k tea.KeyPressMsg) (screen, tea.Cmd) {
	name := k.String()
	if name == "esc" {
		if e.changed() && !e.leaving {
			e.leaving = true
			e.msg = "the changes are not made into a version: esc again leaves them, tab then make the version keeps them"
			return e, nil
		}
		return e, back(false, "")
	}
	e.leaving = false
	if !e.loaded {
		return e, nil
	}
	n, discards := ruleCount(e.doc), len(e.doc.GetDiscardRules())
	// at is the cursor's place among the archive rules, below 0 on a discard
	// rule.
	at := e.cursor - discards
	switch name {
	case "up":
		e.cursor = max(e.cursor-1, 0)
	case "down":
		e.cursor = min(e.cursor+1, max(n-1, 0))
	case "a":
		s, cmd := newArchiveRuleForm(c, e, nil, min(max(at+1, 0), n-discards), true)
		return e, push(s, cmd)
	case "x":
		return e.operate(c, "discard")
	case "e", "enter":
		if n == 0 {
			e.msg = "no rule yet: a adds one"
			return e, nil
		}
		if at < 0 {
			s, cmd := newDiscardRuleForm(c, e, e.doc.GetDiscardRules()[e.cursor], e.cursor, false)
			return e, push(s, cmd)
		}
		s, cmd := newArchiveRuleForm(c, e, e.doc.GetArchiveRules()[at], at, false)
		return e, push(s, cmd)
	case "d":
		if n == 0 {
			return e, nil
		}
		next := e.clone()
		if at < 0 {
			gone := next.DiscardRules[e.cursor]
			next.DiscardRules = slices.Delete(next.DiscardRules, e.cursor, e.cursor+1)
			return e.apply(next, "removed discard rule "+strconv.Itoa(e.cursor+1)+" "+clean(gone.GetName())+": u brings it back"), nil
		}
		gone := next.ArchiveRules[at]
		next.ArchiveRules = append(next.ArchiveRules[:at], next.ArchiveRules[at+1:]...)
		return e.apply(next, "removed rule "+strconv.Itoa(at+1)+" "+clean(gone.GetName())+": u brings it back"), nil
	case "u":
		if len(e.undo) == 0 {
			e.msg = "nothing to undo"
			return e, nil
		}
		e.doc, e.undo = e.undo[len(e.undo)-1], e.undo[:len(e.undo)-1]
		e.cursor = min(e.cursor, max(ruleCount(e.doc)-1, 0))
		e.msg = "undone"
	case "m":
		return e.operate(c, "make")
	case "tab":
		return e, push(newActionMenu(c, "the rules", e, e.menu()), nil)
	}
	return e, nil
}

// menu is the editor's operations that are not a shared letter: moving the
// rule chosen, what happens to a study no rule chooses, and making the
// version. The menu is what tab opens.
func (e ruleSetEditor) menu() []action {
	op := func(key, help, op string) action {
		return action{key: key, help: help, do: func(*ctx, screen, any) tea.Cmd {
			return func() tea.Msg { return deliverMsg{to: e.id, msg: ruleSetOpMsg{op: op}} }
		}}
	}
	unmatched := "a study no rule chooses: hold it as unrouted, for a person to place"
	if e.doc.GetQuarantineUnmatched() {
		unmatched = "a study no rule chooses: send it as the receiver says"
	}
	return []action{op("[", "move the rule chosen up", "up"), op("]", "move the rule chosen down", "down"),
		op("x", "add a discard rule: files it holds for are dropped as they arrive", "discard"),
		op("o", unmatched, "unmatched"), op("m", "make the version: not running until you run it", "make")}
}

// operate does an operation of the menu.
func (e ruleSetEditor) operate(c *ctx, op string) (screen, tea.Cmd) {
	discards := len(e.doc.GetDiscardRules())
	switch op {
	case "discard":
		// After the discard rule chosen; the last, from an archive rule.
		s, cmd := newDiscardRuleForm(c, e, nil, min(e.cursor+1, discards), true)
		return e, push(s, cmd)
	case "up", "down":
		to := e.cursor - 1
		if op == "down" {
			to = e.cursor + 1
		}
		// A rule stays among the rules of its kind.
		if to < 0 || to >= ruleCount(e.doc) || (to < discards) != (e.cursor < discards) {
			return e, nil
		}
		next := e.clone()
		if to < discards {
			next.DiscardRules[e.cursor], next.DiscardRules[to] = next.DiscardRules[to], next.DiscardRules[e.cursor]
		} else {
			at, to := e.cursor-discards, to-discards
			next.ArchiveRules[at], next.ArchiveRules[to] = next.ArchiveRules[to], next.ArchiveRules[at]
		}
		e.cursor = to
		return e.apply(next, "moved: the first rule that holds chooses, so the order is the priority"), nil
	case "unmatched":
		next := e.clone()
		next.QuarantineUnmatched = !next.QuarantineUnmatched
		note := "a study no rule chooses now goes as the receiver says"
		if next.QuarantineUnmatched {
			note = "a study no rule chooses is now held as unrouted until a person releases it to a storage"
		}
		return e.apply(next, note), nil
	case "make":
		if !e.changed() {
			e.msg = "nothing changed: no version would be made"
			return e, nil
		}
		return e, push(newMakeVersionForm(c, e), nil)
	}
	return e, nil
}

// ruleLine is one archive rule in a line: its name, its condition, where it
// sends a study and with which profile version.
func ruleLine(r *v1.ArchiveRule) string {
	s := clean(whenOr(r.GetName(), "(no name)")) + "  when " + clean(whenOr(r.GetWhen(), "every study")) + "  to " + clean(r.GetStorage())
	if p := r.GetProfile(); p != nil {
		s += ", profile " + clean(profileRefText(p, ""))
	}
	if m := r.GetDeface(); m != v1.DefaceMode_DEFACE_MODE_UNSPECIFIED {
		s += ", deface " + defaceChoiceOf(m)
	}
	return s
}

// view draws what the screen is for, the working rules in order, and what
// happens to a study none chooses.
func (e ruleSetEditor) view(c *ctx) []string {
	if !e.loaded {
		lines := []string{c.st.faint("reading the version and the tenant's storages and profiles")}
		if e.msg != "" {
			lines = append(lines, c.st.bad(trunc(clean(e.msg), c.w)))
		}
		return lines
	}
	w := c.w
	from := "no rules: the first version"
	if e.from > 0 {
		from = "version " + strconv.Itoa(int(e.from))
	}
	var head []string
	for _, l := range []string{
		"The rules that decide where each new study goes, as a new version of " + clean(e.receiver) + "'s rule set, started from " + from + ".",
		"The first rule whose match holds chooses the storage (and, when one is named, the profile version); the order is the priority. Nothing is stored until you make the version, and a made version is not running: you try it on the latest studies first.",
	} {
		head = append(head, wrap(l, w)...)
	}
	otherwise := "goes as the receiver says: its storage and its profile"
	if e.doc.GetQuarantineUnmatched() {
		otherwise = "is held as unrouted until a person releases it to a storage"
	}
	head = append(head, "", c.st.bold(trunc("Archive rules, in order ("+itoa(int64(len(e.doc.GetArchiveRules())))+")", w)),
		trunc("A study no rule chooses "+otherwise+" (tab changes it)", w))
	var body []string
	at := 0
	discards := len(e.doc.GetDiscardRules())
	draw := func(place, n int, text string) {
		prefix := "  "
		if place == e.cursor {
			prefix, at = selMarker, len(body)
		}
		line := trunc(prefix+strconv.Itoa(n)+" "+text, w)
		if place == e.cursor {
			line = c.st.bold(line)
		}
		body = append(body, line)
	}
	if discards > 0 {
		body = append(body, c.st.faint(trunc("Discard rules ("+itoa(int64(discards))+"): each file by itself, before the archive rules; dropped for good", w)))
		for i, d := range e.doc.GetDiscardRules() {
			draw(i, i+1, discardLine(d))
		}
		body = append(body, c.st.faint("Archive rules"))
	}
	for i, r := range e.doc.GetArchiveRules() {
		draw(discards+i, i+1, ruleLine(r))
	}
	if len(e.doc.GetArchiveRules()) == 0 {
		body = append(body, c.st.faint("  no rule yet: a adds one; without one every study goes as the receiver says"))
	}
	var tail []string
	if k := len(e.doc.GetForwardRules()); k > 0 {
		tail = append(tail, "", c.st.faint(trunc(plural(k, "forward rule")+" kept as they are; \"nopacs route export\" and a file change them", w)))
	}
	if e.msg != "" {
		tail = append(tail, "", trunc(clean(e.msg), w))
	}
	room := max(c.bodyHeight()-len(head)-len(tail), 1)
	first := min(max(at-room/2, 0), max(len(body)-room, 0))
	body = body[first:min(first+room, len(body))]
	return append(append(head, body...), tail...)
}

// newMakeVersionForm asks for the comment of the version, then makes it. The
// version is stored but not running.
func newMakeVersionForm(c *ctx, e ruleSetEditor) screen {
	from := ""
	if e.from > 0 {
		from = "from version " + strconv.Itoa(int(e.from))
	}
	f := formScreen{base: base{c.newID()}, heading: "Make the version for " + clean(e.receiver), topic: topicRuleSets, verb: "make", refusal: true, pop: 2,
		intro: []string{
			"The version is stored as the receiver's next, and the receiver keeps running the rules it runs now: no study is routed differently yet.",
			"The server checks every rule: its condition, the storage and the profile version it names. A refusal is shown here and nothing is stored.",
			"The next screen offers to try the version on the receiver's latest studies; running it is chosen from that result.",
		},
		fields: []formField{filled("Comment", "why the version is made, one line of at most 1024 bytes, kept with it; never a value of a file", from)},
		cmd:    "nopacs route create " + shellArg(e.tenant) + " " + shellArg(e.receiver) + " FILE --comment TEXT",
	}
	rules, tenant, receiver := e.clone(), e.tenant, e.receiver
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		comment := f.value(0)
		if len(comment) > 1024 || strings.ContainsAny(comment, "\r\n") {
			return nil, fault.New(fault.Invalid, "a comment is one line of at most 1024 bytes")
		}
		rules.Comment = comment
		return makeRuleSet(c, f.id, tenant, receiver, rules, false), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		return keepIdentifyingLabels(c, f, msg, func(c *ctx, owner int) tea.Cmd {
			return makeRuleSet(c, owner, tenant, receiver, rules, true)
		}, madeVersionResult(tenant))
	}
	return f
}
