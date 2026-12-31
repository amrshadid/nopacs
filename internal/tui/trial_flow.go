// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/randid"
)

// lblTrialType is the label of a trial form's type field.
const lblTrialType = "Type"

// trialValues are a trial form's values as the spec's calls take them: the
// type picked, every field's value by label, and the labels whose value
// differs from what the form opened with, which a change names in its
// update mask and nothing else.
type trialValues struct {
	typ     string
	vals    map[string]string
	changed []string
	// form is the form the values were read from, for a kind whose fields
	// are richer than their words (a set marked, a caller list).
	form formScreen
}

// get is the value of the field with a label.
func (v trialValues) get(label string) string { return v.vals[label] }

// trialSpec is one kind of thing with a connection (a storage, a receiver, a
// sender, a node, a webhook) as the trial flow adds or changes it: its
// fields by type, the command that does the same, the test the server runs
// on it without saving it (validate_only), the save, and where the flow
// lands once it is saved.
type trialSpec struct {
	// heading is the flow's title: "Add a storage to lab1".
	heading string
	// noun is what is added, for the choices: "storage".
	noun  string
	topic topic
	// purpose is the form's first line: what the thing is for, before what
	// the form does.
	purpose string
	// intro are lines the form says after its own: what the test does and how
	// long it may take, for a kind whose test reaches a peer.
	intro []string
	// types are the kind's types as fixed words (at most five, an inline
	// choice); one or none asks for no type.
	types []string
	// typ is the type picked to begin with: a change's own.
	typ string
	// fieldsFor makes the fields of a type, with the values of prev (the
	// values typed so far, by label) kept in the fields that have the same
	// label, so a change of type keeps what still applies.
	fieldsFor func(c *ctx, typ string, prev map[string]string) []formField
	// changed, when set, fits the other fields to a picker's new value.
	changed func(f formScreen) formScreen
	// cmdOf is the command that does the same, with --test-only while
	// testing; never a secret's value.
	cmdOf func(v trialValues, testOnly bool) string
	// test makes the add or change with validate_only and answers the steps
	// of the server's test; nothing is saved.
	test func(ctx context.Context, cl *client.Client, v trialValues) (trialResult, error)
	// save makes the add (with idemKey) or the change (with etag) and
	// answers the name of the thing saved.
	save func(ctx context.Context, cl *client.Client, v trialValues, etag, idemKey string) (string, error)
	// land opens the thing's screen once it is saved; after, when set, are
	// lines to read first (what the other side must list).
	land  func(c *ctx, ref string) tea.Cmd
	after func(c *ctx, ref string) []string
	// undo is how the save is undone, for the note it ends with: a command,
	// or "cannot be undone: why".
	undo func(ref string) string
	// change says the flow changes a thing that exists, read with etag;
	// reread opens the flow again on the thing as it is now, offered when
	// the change is refused because it changed meanwhile.
	change bool
	etag   string
	reread func(c *ctx) tea.Cmd
}

// trialFlow is what the flow's screens share: its spec, the idempotency key
// made once for the flow, so a save sent again after a lost answer makes one
// thing and not two, and the values the form opened with.
type trialFlow struct {
	spec    trialSpec
	idemKey string
	initial map[string]string
}

// newTrialFlow opens the trial flow of a spec: its form, with the type first
// when the kind has several.
func newTrialFlow(c *ctx, spec trialSpec) tea.Cmd {
	fl := trialFlow{spec: spec}
	if !spec.change {
		fl.idemKey = randid.Base32(10)
	}
	f := fl.form(c)
	fl.initial = formValues(f)
	f = fl.bind(f)
	return push(f, nil)
}

// form builds the flow's form with the spec's fields for its type.
func (fl trialFlow) form(c *ctx) formScreen {
	typ := fl.spec.typ
	if typ == "" && len(fl.spec.types) > 0 {
		typ = fl.spec.types[0]
	}
	var fields []formField
	if len(fl.spec.types) > 1 {
		fields = append(fields, formField{label: lblTrialType, choices: fl.spec.types, sel: max(slices.Index(fl.spec.types, typ), 0)})
	}
	fields = append(fields, fl.spec.fieldsFor(c, typ, nil)...)
	intro := "Fill in the values, then enter tests them on the server; nothing is saved until you choose to after the test."
	if fl.spec.change {
		intro = "Change the values, then enter tests the change on the server; nothing is saved until you choose to after the test."
	}
	lead := []string{intro}
	if fl.spec.purpose != "" {
		lead = []string{fl.spec.purpose, intro}
	}
	return formScreen{
		base: base{id: c.newID()}, heading: fl.spec.heading, intro: append(lead, fl.spec.intro...), fields: fields,
		verb: "test", topic: fl.spec.topic, refusal: true, askLeave: true,
	}
}

// bind gives the form its command, its reaction to a change of type, its
// test and what it does with the answer.
func (fl trialFlow) bind(f formScreen) formScreen {
	f.cmdOf = func(f formScreen) string { return fl.spec.cmdOf(fl.values(f), true) }
	f.changed = func(c *ctx, f formScreen, i int) (formScreen, tea.Cmd) {
		if f.fields[i].label != lblTrialType {
			if fl.spec.changed != nil {
				f = fl.spec.changed(f)
			}
			return f, nil
		}
		prev := formValues(f)
		f.fields = append([]formField{f.fields[i]}, fl.spec.fieldsFor(c, f.value(i), prev)...)
		f.focus, f.initial = 0, nil
		return f, nil
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		v := fl.values(f)
		if fl.spec.change && len(v.changed) == 0 {
			return nil, fault.New(fault.Invalid, "nothing changed: change a value, or esc")
		}
		cl, test := c.client, fl.spec.test
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			res, err := test(ctx, cl, v)
			if err != nil {
				return failMsg{err}
			}
			return trialTestedMsg{res: res}
		}), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(trialTestedMsg)
		if !ok {
			return nil, nil, false
		}
		f.busy = false
		s := trialStepsScreen{base: base{id: c.newID()}, flow: fl, form: f, res: m.res}
		return f, push(s, nil), true
	}
	return f
}

// values are the form's values as the spec takes them.
func (fl trialFlow) values(f formScreen) trialValues {
	v := trialValues{typ: fl.spec.typ, vals: formValues(f), form: f}
	if t, ok := v.vals[lblTrialType]; ok {
		v.typ = t
	}
	if v.typ == "" && len(fl.spec.types) > 0 {
		v.typ = fl.spec.types[0]
	}
	for _, fld := range f.fields {
		if fld.label != lblTrialType && v.vals[fld.label] != fl.initial[fld.label] {
			v.changed = append(v.changed, fld.label)
		}
	}
	return v
}

// formValues are a form's values by label.
func formValues(f formScreen) map[string]string {
	out := make(map[string]string, len(f.fields))
	for i, fld := range f.fields {
		out[fld.label] = f.value(i)
	}
	return out
}

// trialTestedMsg is the answer of the test; trialSavedMsg of the save.
type (
	trialTestedMsg struct{ res trialResult }
	trialSavedMsg  struct{ ref string }
	// trialForceMsg tells the steps screen the person confirmed adding
	// though the test failed.
	trialForceMsg struct{}
)

// trialStepsScreen shows the test's steps and what may be done next: save
// (only when every step passed), go back to the values with each one kept,
// save anyway (only when a step failed; it asks first, naming the step), or
// leave saving nothing.
type trialStepsScreen struct {
	base
	flow   trialFlow
	form   formScreen
	res    trialResult
	cursor int
	busy   bool
	msg    string
	// stale says the change was refused because the thing changed after it
	// was read.
	stale bool
}

// The choices of the steps screen.
const (
	trialAdd        = "Add"
	trialSave       = "Save the change"
	trialBack       = "Change the values"
	trialAnyway     = "Add anyway"
	trialSaveAnyway = "Save anyway"
	trialAgain      = "Read it again"
	trialLeave      = "Cancel"
)

// items are the choices the screen offers now.
func (s trialStepsScreen) items() []stepChoice {
	save, anyway := trialAdd, trialAnyway
	if s.flow.spec.change {
		save, anyway = trialSave, trialSaveAnyway
	}
	var out []stepChoice
	switch {
	case s.stale && s.flow.spec.reread != nil:
		out = append(out, stepChoice{trialAgain, "open it as it is now, with what changed"})
	case s.stale:
	case s.res.passed():
		out = append(out, stepChoice{save, "every step passed: save it now"})
	}
	out = append(out, stepChoice{trialBack, "back to the form, every value kept"})
	if !s.res.passed() && !s.stale {
		out = append(out, stepChoice{anyway, "save though a step failed; asks first"})
	}
	return append(out, stepChoice{trialLeave, "leave, saving nothing"})
}

// title is the flow's heading.
func (s trialStepsScreen) title(*ctx) string { return s.flow.spec.heading + ": test" }

// helpTopic is the spec's help page.
func (s trialStepsScreen) helpTopic() topic { return s.flow.spec.topic }

// editing is false: the screen takes no text.
func (trialStepsScreen) editing() bool { return false }

// keys lists the screen's keys.
func (trialStepsScreen) keys() []keyHelp {
	return []keyHelp{{"up/down", "move"}, {"enter", "choose"}, {"esc", "change the values"}}
}

// command is the save's command, which is what Add does.
func (s trialStepsScreen) command(*ctx) string {
	return s.flow.spec.cmdOf(s.flow.values(s.form), false)
}

// update applies a message.
func (s trialStepsScreen) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case trialForceMsg:
		return s.save(c)
	case trialSavedMsg:
		return s.saved(c, msg.ref)
	case failMsg:
		s.busy = false
		s.msg = refusalLine(msg.err)
		if s.flow.spec.change && fault.KindOf(msg.err) == fault.Aborted {
			s.stale, s.cursor = true, 0
			s.msg = "not saved: it changed since you opened it (" + s.msg + ")"
		}
	case canceledMsg:
		s.busy = false
	case tea.KeyPressMsg:
		if s.busy {
			return s, nil
		}
		items := s.items()
		switch msg.String() {
		case "up":
			s.cursor = max(s.cursor-1, 0)
		case "down":
			s.cursor = min(s.cursor+1, len(items)-1)
		case "esc":
			return s, back(false, "")
		case "enter":
			return s.choose(c, items[min(s.cursor, len(items)-1)].label)
		}
	}
	return s, nil
}

// choose does what the item under the cursor says.
func (s trialStepsScreen) choose(c *ctx, label string) (screen, tea.Cmd) {
	switch label {
	case trialAdd, trialSave:
		return s.save(c)
	case trialBack:
		return s, back(false, "")
	case trialLeave:
		return s, func() tea.Msg { return backMsg{n: 2} }
	case trialAgain:
		return s, backThen(2, "", s.flow.spec.reread(c))
	case trialAnyway, trialSaveAnyway:
		return s, push(s.confirmAnyway(c), nil)
	}
	return s, nil
}

// confirmAnyway is the question asked before saving a thing whose test
// failed: it names the step that failed and what the server said, and
// enter saves only when yes is chosen.
func (s trialStepsScreen) confirmAnyway(c *ctx) formScreen {
	step, _ := s.res.failed()
	what := "Add the " + s.flow.spec.noun + " anyway?"
	if s.flow.spec.change {
		what = "Save the change anyway?"
	}
	reason := clean(step.phrase)
	if reason == "" {
		reason = "no reason given"
	}
	to := s.id
	f := formScreen{
		base: base{id: c.newID()}, heading: s.flow.spec.heading + ": save anyway",
		intro:  []string{"The test failed at the step " + clean(step.name) + ": " + reason + ".", what},
		fields: []formField{{label: "Save anyway", choices: []string{"no", "yes"}}},
		verb:   "go ahead", topic: s.flow.spec.topic,
	}
	f.cmdOf = func(formScreen) string { return s.flow.spec.cmdOf(s.flow.values(s.form), false) }
	f.submit = func(_ *ctx, f formScreen) (tea.Cmd, error) {
		if f.value(0) != "yes" {
			return back(false, "nothing saved"), nil
		}
		return func() tea.Msg {
			return backMsg{then: func() tea.Msg { return deliverMsg{to: to, msg: trialForceMsg{}} }}
		}, nil
	}
	return f
}

// save sends the add or the change for real.
func (s trialStepsScreen) save(c *ctx) (screen, tea.Cmd) {
	if s.busy {
		return s, nil
	}
	s.busy, s.msg = true, ""
	v, cl, save := s.flow.values(s.form), c.client, s.flow.spec.save
	etag, key := s.flow.spec.etag, s.flow.idemKey
	return s, c.call(s.id, func(ctx context.Context) tea.Msg {
		ref, err := save(ctx, cl, v, etag, key)
		if err != nil {
			return failMsg{err}
		}
		return trialSavedMsg{ref: ref}
	})
}

// saved ends the flow: the lines to read first when the spec has them, then
// the thing's own screen, with a note that ends with how to undo it.
func (s trialStepsScreen) saved(c *ctx, ref string) (screen, tea.Cmd) {
	spec := s.flow.spec
	note := spec.noun + " " + clean(ref) + " saved"
	if !spec.change {
		note = spec.noun + " " + clean(ref) + " added"
	}
	if spec.undo != nil {
		if u := spec.undo(ref); u != "" {
			note += "; undo: " + u
		}
	}
	if spec.after != nil {
		if lines := spec.after(c, ref); len(lines) > 0 {
			a := trialAfterScreen{base: base{id: c.newID()}, heading: spec.heading, lines: lines, topic: spec.topic, note: note,
				land: func(c *ctx) tea.Cmd { return spec.land(c, ref) }}
			return s, func() tea.Msg { return replaceMsg{s: a} }
		}
	}
	return s, backThen(2, note, spec.land(c, ref))
}

// view draws the steps, the server's warnings, the choices and why the last
// save was refused.
func (s trialStepsScreen) view(c *ctx) []string {
	head := "The server tested it; nothing is saved yet."
	if s.res.passed() {
		head = "Every step passed; nothing is saved yet."
	} else if st, ok := s.res.failed(); ok {
		head = "The step " + clean(st.name) + " failed; nothing is saved."
	}
	lines := append(wrap(head, c.w), "")
	lines = append(lines, stepsLines(c.st, s.res, c.w)...)
	lines = append(lines, "")
	lines = append(lines, choiceLines(c.st, s.items(), s.cursor, c.w)...)
	switch {
	case s.busy:
		lines = append(lines, "", c.st.faint("saving; esc cancels"))
	case s.msg != "":
		lines = append(lines, "")
		for _, l := range wrap(clean(s.msg), c.w) {
			lines = append(lines, c.st.bad(l))
		}
	}
	return lines
}

// trialAfterScreen is what the person reads once the thing is saved, before
// its screen opens: what the other side must list, such as our AE title and
// port.
type trialAfterScreen struct {
	base
	heading string
	lines   []string
	note    string
	topic   topic
	land    func(c *ctx) tea.Cmd
}

// title is the flow's heading.
func (a trialAfterScreen) title(*ctx) string { return a.heading + ": saved" }

// helpTopic is the spec's help page.
func (a trialAfterScreen) helpTopic() topic { return a.topic }

// editing is false.
func (trialAfterScreen) editing() bool { return false }

// keys lists the one key.
func (trialAfterScreen) keys() []keyHelp { return []keyHelp{{"enter", "go on"}} }

// update goes on to the thing's screen on enter or esc.
func (a trialAfterScreen) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	if k, ok := msg.(tea.KeyPressMsg); ok && (k.String() == "enter" || k.String() == "esc") {
		return a, backThen(2, a.note, a.land(c))
	}
	return a, nil
}

// view draws the lines.
func (a trialAfterScreen) view(c *ctx) []string {
	var out []string
	out = append(out, c.st.good(trunc(clean(a.note), c.w)), "")
	for _, l := range a.lines {
		out = append(out, wrap(clean(l), c.w)...)
	}
	return append(out, "", strings.TrimSpace(c.st.faint("enter goes on to it")))
}
