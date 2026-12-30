// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// formField is one line of a form: a text field, or a choice among a few words.
type formField struct {
	label string
	hint  string
	// keyID marks a field that takes a key's id. A whole key typed or pasted
	// into it is refused and wiped from the field, so a secret never sits on
	// a screen that was not made to show one.
	keyID bool
	// hidden marks a field that takes a secret, such as a storage's secret
	// access key: it is drawn as stars, never as itself.
	hidden bool
	// kind, when set, is the form of the text the field takes (an AE title, a
	// UID, a date, a length of time, a size): the form checks it with the
	// server's own parser before any call and says what is allowed.
	kind valueKind
	// choices, when set, make this a choice: left and right pick one, and sel
	// is the index of the one picked.
	choices []string
	sel     int
	// multi makes the choices a set: left and right move among them, space
	// marks or unmarks the one under the cursor (sel), and the value is the
	// marked words joined by commas, empty for none. picked holds the marks,
	// one for each choice; labels, when set, are what each choice is drawn as
	// where its word alone says too little (a key's id and its holder). A
	// single choice is drawn by its label too; its value stays the word.
	multi  bool
	picked []bool
	labels []string
	in     field
	// empty marks a choice with nothing to choose from: the field shows its
	// hint and takes no text, so nothing typed into it is sent as a name the
	// server never offered.
	empty bool
	// lines, when set, draws a text field over that many lines, its text
	// broken where a line is full: a document typed or pasted whole, which a
	// line would show a sliver of.
	lines int
	// pick, when set, makes the field a picker (picker.go): enter opens the
	// list of choices over the form; descs say what each choice is.
	pick  *pickerOpts
	descs []string
	// open, when set, makes enter open a screen of its own over the form for
	// this field (a set of event types in groups): the marks are set only by
	// that screen's answer, a fieldMarksMsg, never in place. noneText is
	// what the field says while nothing is marked.
	open     func(c *ctx, f formScreen, field int) tea.Cmd
	noneText string
}

// linesField is a text field of several lines that keeps its line breaks,
// filled with value: ctrl+j breaks a line, a paste keeps its own.
func linesField(label, hint, value string, rows int) formField {
	return formField{label: label, hint: hint, lines: rows, in: field{limit: maxLinesRunes, keepLines: true}.set(value)}
}

// maxLinesRunes bounds a value of several lines typed into a form.
const maxLinesRunes = 16 << 10

// documentField is a text field that takes a whole document, up to limit
// runes, drawn over rows lines.
func documentField(label, hint string, limit, rows int) formField {
	return formField{label: label, hint: hint, lines: rows, in: field{limit: limit}}
}

// emptyChoice is a choice field with nothing to choose from, its hint saying
// why and what to do.
func emptyChoice(label, why string) formField {
	return formField{label: label, hint: "none to choose: " + why, empty: true}
}

// multiOf makes a multi-select field of the words offered, the ones in chosen
// already marked, and the cursor on the first. Words in chosen that are not
// offered are offered too, so a value held and no longer among the choices is
// shown and can be unmarked, never lost silently.
func multiOf(label, hint string, words []string, labels map[string]string, chosen []string) formField {
	all := append([]string{}, words...)
	for _, w := range chosen {
		if !slices.Contains(all, w) {
			all = append(all, w)
		}
	}
	f := formField{label: label, hint: hint, choices: all, multi: true, picked: make([]bool, len(all))}
	for i, w := range all {
		f.picked[i] = slices.Contains(chosen, w)
		if l := labels[w]; l != "" {
			if f.labels == nil {
				f.labels = make([]string, len(all))
			}
			f.labels[i] = l
		}
	}
	return f
}

// chosenWords are the words a multi-select field has marked, in the order
// offered.
func (fld formField) chosenWords() []string {
	var out []string
	for i, w := range fld.choices {
		if i < len(fld.picked) && fld.picked[i] {
			out = append(out, w)
		}
	}
	return out
}

// chosenText says how many a multi-select field has marked and which, in the
// words "3 chosen: a, b, c".
func (fld formField) chosenText() string {
	ws := fld.chosenWords()
	if len(ws) == 0 {
		return orWords(fld.noneText, "none chosen")
	}
	return itoa(int64(len(ws))) + " chosen: " + strings.Join(ws, ", ")
}

// lblTypeName is the label of the field a confirmation is typed in.
const lblTypeName = "Type the name"

// formScreen is every screen that asks for something before it acts: making a
// key, giving a grant a role, setting a setting, filtering the audit log, and
// every confirmation. A confirmation is a form with one field and a word that
// must be typed into it exactly: that is how nothing destructive happens on one
// key.
type formScreen struct {
	base
	heading string
	intro   []string
	fields  []formField
	focus   int
	busy    bool
	// msg is why the last attempt to submit was refused, before anything was
	// sent.
	msg string
	// want, when set, is the text the confirming field must hold for the form
	// to be submitted: the field labeled "Type the name" when the form has
	// one, else the first field.
	want string
	// confirms marks a confirmation: it can be submitted only when the first
	// field holds want, so an empty want (a name or an id the server left out)
	// can never be matched and the form refuses, instead of skipping the check
	// and letting enter go ahead on one key.
	confirms bool
	// verb names what enter does on the last field, for the key hints.
	verb string
	// pop is how many screens to leave when the change is made.
	pop int
	// submit checks the fields and returns the command that makes the change,
	// or says what is wrong with them.
	submit func(c *ctx, f formScreen) (tea.Cmd, error)
	// result handles an answer only this form knows, such as a new key.
	result func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool)
	// refusal makes a call this form made that failed show its reason on the
	// form itself (the reason code the server gave and its message), so the
	// person who typed a value sees why it was refused beside it.
	refusal bool
	// cmd is the command of the command line that does the same, for the hint
	// line; empty shows none. cmdOf, when set, builds it from the fields as
	// they are now, so a choice made shows in the command.
	cmd   string
	cmdOf func(f formScreen) string
	// topic is the form's help page; empty takes the feature of the screen it
	// was opened from.
	topic topic
	// changed, when set, is the form's reaction to a picker field's new
	// value: a field fitted to the setting picked.
	changed func(c *ctx, f formScreen, i int) (formScreen, tea.Cmd)
	// armed says the last field was just picked, so the next enter sends
	// the form rather than opening the list again.
	armed bool
	// typed, when set, judges the form after each key typed into a text field
	// and answers the line to show under the form, empty for none: a value
	// checked as it is written, such as a period.
	typed func(f formScreen) string
	// initial are the values the fields held when the form was first used,
	// and leaving says esc was pressed once with typed text to lose: a second
	// esc leaves, any other key keeps the form.
	initial []string
	leaving bool
	// askLeave makes esc ask before it drops text typed into the form: set
	// on the forms that gather the many values of a thing to add or change,
	// where losing them is a loss of work; a short form is typed again in a
	// moment and leaves at once.
	askLeave bool
}

// snapshot is every field's value now.
func (f formScreen) snapshot() []string {
	out := make([]string, len(f.fields))
	for i := range f.fields {
		out[i] = f.value(i)
	}
	return out
}

// typedLoss says leaving now would drop text a person typed into a form that
// asks first (askLeave): a text field that holds something other than what it
// held when the form opened. A confirmation is a form too, but what is typed
// into it is not work to keep.
func (f formScreen) typedLoss() bool {
	if !f.askLeave || f.confirms || f.want != "" || f.busy || len(f.initial) != len(f.fields) {
		return false
	}
	for i, fld := range f.fields {
		if fld.pick != nil || fld.multi || fld.empty || len(fld.choices) > 0 || fld.open != nil {
			continue
		}
		if f.value(i) != f.initial[i] {
			return true
		}
	}
	return false
}

// helpTopic is the form's help page.
func (f formScreen) helpTopic() topic { return f.topic }

// command is the command that does what the form does.
func (f formScreen) command(*ctx) string {
	if f.cmdOf != nil {
		return f.cmdOf(f)
	}
	return f.cmd
}

// value is what field i holds: its text, or the word chosen.
func (f formScreen) value(i int) string {
	fld := f.fields[i]
	if fld.multi {
		return strings.Join(fld.chosenWords(), ",")
	}
	if fld.pick != nil || len(fld.choices) > 0 {
		if fld.sel < 0 || fld.sel >= len(fld.choices) {
			return ""
		}
		return fld.choices[fld.sel]
	}
	return strings.TrimSpace(fld.in.value())
}

// valueOf is what the field with a label holds, or "" when the form has none:
// a form whose fields depend on the caller or the thing changed reads them by
// label, never by a position that moves.
func (f formScreen) valueOf(label string) string {
	if i := f.index(label); i >= 0 {
		return f.value(i)
	}
	return ""
}

// index is the position of the field with a label, or -1.
func (f formScreen) index(label string) int {
	for i, fld := range f.fields {
		if fld.label == label {
			return i
		}
	}
	return -1
}

// update applies a message.
func (f formScreen) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	if f.initial == nil {
		f.initial = f.snapshot()
	}
	if f.result != nil {
		if s, cmd, ok := f.result(c, f, msg); ok {
			return s, cmd
		}
	}
	switch msg := msg.(type) {
	case actionDoneMsg:
		return f, func() tea.Msg { return backMsg{n: max(f.pop, 1), reload: true, note: msg.note, seek: msg.seek} }
	case partialMsg:
		f.busy = false
		return f, partialResult(c, f, msg)
	case failMsg:
		f.busy = false
		if f.refusal {
			line := refusalLine(msg.err)
			// The cursor goes to the field the server names, the way a check
			// made here does, and the refusal is told once, beside the form.
			if i := fieldOfRefusal(f.fields, line); i >= 0 {
				f.focus = i
			}
			f.msg = withRequestID(line, msg.err)
		}
	case canceledMsg:
		f.busy = false
	case openOverMsg:
		f.busy = false
		return f, msg.open
	case pickedMsg:
		return f.applyPick(c, msg)
	case pickReadMsg:
		return f.applyRead(msg), nil
	case fieldMarksMsg:
		return f.applyMarks(c, msg)
	case tea.PasteMsg:
		f.fields = append([]formField{}, f.fields...)
		if fld := f.fields[f.focus]; fld.pick != nil {
			return f, f.openPicker(c, msg.Content)
		}
		if len(f.fields[f.focus].choices) == 0 && !f.fields[f.focus].empty {
			f.fields[f.focus].in, _ = f.fields[f.focus].in.update(msg)
		}
	case tea.KeyPressMsg:
		return f.key(c, msg)
	}
	return f, nil
}

// key applies a key press.
func (f formScreen) key(c *ctx, k tea.KeyPressMsg) (screen, tea.Cmd) {
	// The fields are a slice shared with older copies of the form; give this
	// copy its own before changing one.
	f.fields = append([]formField{}, f.fields...)
	cur := &f.fields[f.focus]
	if f.leaving && k.String() != "esc" {
		f.leaving, f.msg = false, ""
	}
	if cur.pick != nil {
		if s, cmd, ok := f.pickerKey(c, k); ok {
			return s, cmd
		}
	}
	if cur.open != nil {
		switch k.String() {
		case "enter":
			if !f.armed {
				f.armed = false
				return f, cur.open(c, f, f.focus)
			}
		case "left", "right", "space":
			return f, nil
		}
	}
	f.armed = false
	if k.String() == "ctrl+j" && cur.in.keepLines {
		// A field of several lines takes a line break where enter would
		// move on.
		cur.in = cur.in.insert("\n")
		f.msg = ""
		return f, nil
	}
	switch k.String() {
	case "esc":
		if !f.leaving && f.typedLoss() {
			f.leaving = true
			f.msg = "what you typed is lost if you leave: esc again leaves, any other key keeps the form"
			return f, nil
		}
		return f, back(false, "")
	case "tab", "down":
		f.focus = (f.focus + 1) % len(f.fields)
		return f, nil
	case "shift+tab", "up":
		f.focus = (f.focus + len(f.fields) - 1) % len(f.fields)
		return f, nil
	case "enter":
		if f.focus < len(f.fields)-1 {
			f.focus++
			return f, nil
		}
		return f.send(c)
	}
	if cur.multi {
		switch k.String() {
		case "left":
			cur.sel = (cur.sel + len(cur.choices) - 1) % len(cur.choices)
		case "right":
			cur.sel = (cur.sel + 1) % len(cur.choices)
		case "space":
			// The marks are a slice shared with older copies of the form.
			cur.picked = slices.Clone(cur.picked)
			cur.picked[cur.sel] = !cur.picked[cur.sel]
		}
		return f, nil
	}
	if len(cur.choices) > 0 {
		switch k.String() {
		case "left":
			cur.sel = (cur.sel + len(cur.choices) - 1) % len(cur.choices)
		case "right":
			cur.sel = (cur.sel + 1) % len(cur.choices)
		default:
			// Only the arrows choose: a letter or a space typed into a
			// choice, such as a name typed where a length of time is
			// chosen, changes nothing.
			return f, nil
		}
		return f.afterChange(c, f.focus)
	}
	if cur.empty {
		return f, nil
	}
	cur.in, _ = cur.in.update(k)
	f.msg = ""
	if f.typed != nil {
		f.msg = f.typed(f)
	}
	return f, nil
}

// send checks the form and, when it is good, makes the call. The form shows
// that it is waiting and ignores enter until the answer comes or the call is
// canceled.
func (f formScreen) send(c *ctx) (screen, tea.Cmd) {
	if f.busy {
		return f, nil
	}
	for i, fld := range f.fields {
		if fld.keyID && strings.HasPrefix(strings.TrimSpace(fld.in.value()), "nopacs_") {
			f.fields = append([]formField{}, f.fields...)
			f.fields[i].in = field{}
			f.focus = i
			f.msg = fault.Message(output.CheckKeyID("nopacs_"))
			return f, nil
		}
	}
	if i, err := f.checkKinds(); err != nil {
		f.focus = i
		f.msg = "not done: " + fault.Message(err)
		return f, nil
	}
	if f.confirms && f.want == "" {
		f.msg = "not done: there is nothing to type to confirm, so nothing is sent; go back and reload the screen"
		return f, nil
	}
	if f.want != "" && f.fields[max(f.index(lblTypeName), 0)].in.value() != f.want {
		f.msg = "not done: type " + f.want + " exactly, as shown, to go ahead"
		return f, nil
	}
	cmd, err := f.submit(c, f)
	if err != nil {
		f.msg = fault.Message(err)
		if i := fieldOfRefusal(f.fields, f.msg); i >= 0 {
			f.focus = i
		}
		return f, nil
	}
	f.msg, f.busy = "", true
	return f, cmd
}

// editing is true: a form is always taking text, so q and ? are letters in it.
func (f formScreen) editing() bool { return true }

// title is the form's heading.
func (f formScreen) title(*ctx) string { return f.heading }

// keys lists the keys of a form.
func (f formScreen) keys() []keyHelp {
	verb := f.verb
	if verb == "" {
		verb = "ok"
	}
	ks := []keyHelp{{"tab", "next field"}, {"enter", verb}, {"esc", "cancel"}}
	if f.focus < len(f.fields)-1 {
		// Enter only moves on until the last field, where it does the verb.
		ks[1].what = "next field"
	}
	if f.focus < len(f.fields) && f.fields[f.focus].pick != nil {
		if !f.armed {
			ks[1].what = "open the list"
		}
	} else if f.focus < len(f.fields) && f.fields[f.focus].in.keepLines {
		ks = append([]keyHelp{{"ctrl+j", "new line"}}, ks...)
	} else if f.focus < len(f.fields) && f.fields[f.focus].multi {
		ks = append([]keyHelp{{"left/right", "move"}, {"space", "mark"}}, ks...)
	} else if f.focus < len(f.fields) && len(f.fields[f.focus].choices) > 0 {
		ks = append([]keyHelp{{"left/right", "choose"}}, ks...)
	}
	return ks
}

// layoutLines draws the form within the body's height and says where the
// cursor goes. A form taller than the body first shows the hint of the field
// being filled only, then scrolls to keep that field in sight, the line that
// says why a submit was refused always kept at the bottom.
func (f formScreen) layoutLines(c *ctx) (lines []string, cx, cy int) {
	room := c.bodyHeight()
	lines, cx, cy, _, _ = f.layoutWith(c, true)
	if len(lines) <= room {
		return lines, cx, cy
	}
	lines, cx, cy, at, end := f.layoutWith(c, false)
	if len(lines) <= room || room < 3 {
		return lines, cx, cy
	}
	n := len(f.statusLines(c))
	status, lines := lines[len(lines)-n:], lines[:len(lines)-n]
	shown := room - len(status)
	from := min(max(at-shown/2, 0), max(len(lines)-shown, 0))
	if end+maxHintLines <= shown {
		// The field being filled and its hint fit under the introduction: the
		// form starts at its top, so it says what it is for before it scrolls.
		from = 0
	}
	lines = append(append([]string{}, lines[from:min(from+shown, len(lines))]...), status...)
	return lines, cx, cy - from
}

// layoutWith draws the whole form, every field's hint or only the focused
// one's, and says where the cursor goes, on which line the focused field is (of a
// choice, the one selected) and the line after its choices.
func (f formScreen) layoutWith(c *ctx, allHints bool) (lines []string, cx, cy, at, end int) {
	for _, l := range f.intro {
		lines = append(lines, wrap(clean(l), c.w)...)
	}
	lines = append(lines, "")
	labelW := 0
	for _, fld := range f.fields {
		labelW = max(labelW, width(clean(fld.label)))
	}
	for i, fld := range f.fields {
		label := c.st.bold(padRight(clean(fld.label), labelW))
		prefix := "  "
		if i == f.focus {
			prefix = "> "
		}
		avail := c.w - 2 - labelW - 2
		var text string
		var more []string // the lines under the field's own: the rest of its choices
		row := 0          // which of them holds the choice selected
		if fld.lines > 0 {
			rows, x, y := fld.in.renderLines(avail, fld.lines)
			if i == f.focus {
				cx, cy, at, end = 2+labelW+2+x, len(lines)+y, len(lines), len(lines)+1
			}
			lines = append(lines, prefix+label+"  "+rows[0])
			for _, r := range rows[1:] {
				lines = append(lines, "  "+padRight("", labelW)+"  "+r)
			}
			lines = append(lines, f.hintLines(c, fld, i == f.focus, allHints, labelW, avail)...)
			continue
		}
		if fld.pick != nil {
			text = pickerText(fld, avail)
		} else if fld.multi {
			text = trunc(clean(fld.chosenText()), max(avail, 1))
			if i == f.focus {
				more, row = f.multiOptions(fld, avail)
				row++ // under the line of what is marked
			}
		} else if len(fld.choices) > 0 {
			parts := make([]string, len(fld.choices))
			for j, ch := range fld.choices {
				if j < len(fld.labels) && fld.labels[j] != "" {
					ch = fld.labels[j]
				}
				if j == fld.sel {
					parts[j] = "[" + ch + "]"
				} else {
					parts[j] = " " + ch + " "
				}
			}
			if i == f.focus {
				rows, at := choiceRows(parts, fld.sel, avail)
				text, more, row = rows[0], rows[1:], at
			} else {
				text = choiceLine(parts, fld.sel, avail)
			}
		} else {
			shown := fld.in
			if fld.hidden || (fld.keyID && strings.HasPrefix(strings.TrimSpace(shown.value()), "nopacs_")) {
				// A whole key was typed or pasted where an id belongs: it is
				// drawn as stars while it is there, never as itself.
				stars := make([]rune, len(shown.val))
				for j := range stars {
					stars[j] = '*'
				}
				shown.val = stars
			}
			t, col := shown.render(avail)
			text = t
			if i == f.focus {
				cx, cy = 2+labelW+2+col, len(lines)
			}
		}
		if i == f.focus {
			at, end = len(lines)+row, len(lines)+1+len(more)
		}
		lines = append(lines, prefix+label+"  "+text)
		for _, l := range more {
			lines = append(lines, "  "+padRight("", labelW)+"  "+l)
		}
		lines = append(lines, f.hintLines(c, fld, i == f.focus, allHints, labelW, avail)...)
	}
	lines = append(lines, "")
	lines = append(lines, f.statusLines(c)...)
	return lines, cx, cy, at, end
}

// maxHintLines bounds the lines the focused field's hint takes.
const maxHintLines = 3

// hintLines are the lines of a field's hint under it: the focused field's
// whole, across up to maxHintLines lines, so what it asks for is read
// without a word cut at the edge; another field's on one line, when every
// hint is shown.
func (f formScreen) hintLines(c *ctx, fld formField, focused, allHints bool, labelW, avail int) []string {
	if fld.hint == "" || (!allHints && !focused) {
		return nil
	}
	pad := "  " + padRight("", labelW) + "  "
	if !focused {
		return []string{pad + c.st.faint(trunc(clean(fld.hint), max(avail, 1)))}
	}
	ls := wrap(clean(fld.hint), max(avail, 1))
	if len(ls) > maxHintLines {
		ls = append(ls[:maxHintLines-1], trunc(strings.Join(ls[maxHintLines-1:], " "), max(avail, 1)))
	}
	out := make([]string, len(ls))
	for i, l := range ls {
		out[i] = pad + c.st.faint(l)
	}
	return out
}

// maxStatusLines bounds the lines the form's refusal may take, so a long
// message never pushes the fields off a small screen.
const maxStatusLines = 3

// statusLines are the lines at the foot of the form: that it waits for the
// server, or why the last attempt was refused, worded across the width so the
// server's reason is read whole and not cut at the edge.
func (f formScreen) statusLines(c *ctx) []string {
	switch {
	case f.busy:
		return []string{c.st.faint("waiting for the server; esc cancels")}
	case f.msg != "":
		ls := wrap(clean(f.msg), c.w)
		if len(ls) > maxStatusLines {
			ls = append(ls[:maxStatusLines-1], trunc(strings.Join(ls[maxStatusLines-1:], " "), c.w))
		}
		for i := range ls {
			ls[i] = c.st.bad(ls[i])
		}
		return ls
	}
	return nil
}

// multiOptions draws the choices of a multi-select field that has the focus:
// each with its mark and an arrow at the one under the cursor, over as many
// lines as they need (choiceRows).
func (f formScreen) multiOptions(fld formField, avail int) ([]string, int) {
	parts := make([]string, len(fld.choices))
	for j, ch := range fld.choices {
		if j < len(fld.labels) && fld.labels[j] != "" {
			ch = fld.labels[j]
		}
		mark := "[ ] "
		if j < len(fld.picked) && fld.picked[j] {
			mark = "[x] "
		}
		if j == fld.sel {
			parts[j] = ">" + mark + clean(ch)
		} else {
			parts[j] = " " + mark + clean(ch)
		}
	}
	return choiceRows(parts, fld.sel, avail)
}

// view draws the form.
func (f formScreen) view(c *ctx) []string {
	lines, _, _ := f.layoutLines(c)
	return lines
}

// cursorAt puts the cursor in the field being typed in.
func (f formScreen) cursorAt(c *ctx) (int, int, bool) {
	if fld := f.fields[f.focus]; len(fld.choices) > 0 || fld.pick != nil {
		return 0, 0, false
	}
	_, x, y := f.layoutLines(c)
	return x, y, true
}
