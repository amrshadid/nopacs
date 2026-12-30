// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// pickItem is one choice of a picker: the word the field takes and a short
// description that tells it from its neighbors (a key's holder and expiry, a
// storage's kind and state), so a person picks a thing by what it is and not
// by an id they would have to know.
type pickItem struct{ word, desc string }

// choiceMost bounds how many choices a picker's list is read with: past it
// the picker says the list is cut and asks the server for the typed prefix
// where the list method can filter, so a tenant with tens of thousands of
// patients never makes a form wait on an unbounded read.
const choiceMost = 1000

// pickerOpts makes a form field a picker: a list pushed over the form for a
// field that names something that exists. The field keeps its choices in the
// field's choices (the words) and descs (what each is), and sel is the one
// picked, or -1 before anything is picked.
type pickerOpts struct {
	// what names the things the field picks among, for the picker's heading:
	// "key", "tenant", "setting".
	what string
	// cut says the list holds the first choiceMost choices and the server has
	// more.
	cut bool
	// typed, when set, lets a value that is none of the choices be typed and
	// used, after it passes typed: a key's id on a tenant whose keys the
	// caller may not list. The server decides whether it names a thing.
	typed func(text string) error
	// always makes the picker ask narrow for every text typed even when the
	// list is whole: the list shows the common choices and narrow reaches the
	// rest (a profile's older versions).
	always bool
	// narrow, when set, asks the server for the choices that start with the
	// text typed, for a list that was cut.
	narrow func(ctx context.Context, cl *client.Client, prefix string) ([]pickItem, bool, error)
	// parent is the label of the field whose value these choices follow (a
	// version after its profile, a route after its receiver); read reads them
	// again whenever that value changes.
	parent string
	read   func(ctx context.Context, cl *client.Client, parent string) ([]pickItem, bool, error)
	// gen counts the reads of a dependent field, so the answer of a read for
	// an older value of the parent is dropped and never shown as the choices
	// of the newer one.
	gen int
	// reading says a read of the choices is on its way; failed is why the
	// last one could not be made.
	reading bool
	failed  string
	// catalog, when set, makes the picker walk the tenant's catalog
	// (catalog_pick.go) in place of a list.
	catalog *catalogSpec
}

// catalogField makes a picker of a target in a tenant's catalog, preset to a
// path ("p1/s1") when one is known: the row the form was opened from.
func catalogField(label, hint string, spec catalogSpec, preset string) formField {
	f := formField{label: label, hint: hint, pick: &pickerOpts{what: levelWords[spec.shallowest], catalog: &spec}, sel: -1}
	if preset != "" {
		f.choices, f.descs, f.sel = []string{preset}, []string{""}, 0
	}
	return f
}

// pickerField makes a picker of items. preset is the value picked to begin
// with: the open tenant, the selected row; with no preset, the only choice
// is picked, and with several nothing is, so a form never sends a thing the
// person did not choose.
func pickerField(label, hint, what string, items []pickItem, preset string) formField {
	f := formField{label: label, hint: hint, pick: &pickerOpts{what: what}, sel: -1}
	f.setItems(items)
	switch {
	case preset != "":
		f.sel = slices.Index(f.choices, preset)
	case len(f.choices) == 1:
		f.sel = 0
	}
	return f
}

// setItems puts a picker's choices in place, keeping the word picked when it
// is still among them.
func (fld *formField) setItems(items []pickItem) {
	was := ""
	if fld.sel >= 0 && fld.sel < len(fld.choices) {
		was = fld.choices[fld.sel]
	}
	fld.choices, fld.descs = make([]string, len(items)), make([]string, len(items))
	for i, it := range items {
		fld.choices[i], fld.descs[i] = it.word, it.desc
	}
	fld.sel = slices.Index(fld.choices, was)
	if was == "" {
		fld.sel = -1
	}
}

// items are a picker field's choices with their descriptions.
func (fld formField) items() []pickItem {
	out := make([]pickItem, len(fld.choices))
	for i, w := range fld.choices {
		out[i].word = w
		if i < len(fld.descs) {
			out[i].desc = fld.descs[i]
		}
	}
	return out
}

// pickedMsg is a picker's answer to the form under it: the field and the
// word picked. A word typed that is none of the choices comes with typed.
type pickedMsg struct {
	field int
	word  string
	typed bool
}

// pickReadMsg is the answer of a read of a dependent field's choices, with
// the generation of the read, so a late answer is told from a fresh one.
type pickReadMsg struct {
	field int
	gen   int
	items []pickItem
	cut   bool
	err   error
}

// pickerScreen is the list a picker field opens: each choice's word and what
// it is, narrowed as text is typed (case-insensitive, anywhere in the word or
// its description), up and down to move, enter to pick and go back to the
// form, esc to go back keeping the value the field had.
type pickerScreen struct {
	base
	form  formScreen
	field int
	// all are the choices the field was opened with; items are those the
	// list draws from, the server's answer for the typed prefix while it
	// narrows a cut list.
	all, items []pickItem
	opts       pickerOpts
	// wasCut is whether the list the field was opened with was cut: it keeps
	// asking the server for each typed prefix (and falls back to all when the
	// text is cleared) even after one answer was whole.
	wasCut bool
	// shown are the indices into items that match the filter, in order.
	shown  []int
	cursor int
	filter field
	// narrowGen counts the server reads for a prefix, so a late answer for
	// an older prefix is dropped.
	narrowGen int
	// keyID marks a picker of key ids: a whole key typed or pasted into the
	// filter is wiped at once, so a secret is never drawn here.
	keyID bool
	msg   string
	topic topic
}

// pickNarrowMsg is the server's answer for a typed prefix.
type pickNarrowMsg struct {
	gen   int
	items []pickItem
	cut   bool
}

// title names what is being picked and for which field.
func (p pickerScreen) title(*ctx) string {
	label := strings.ToLower(clean(p.form.fields[p.field].label))
	if strings.HasPrefix(label, strings.ToLower(p.opts.what)) {
		// The field is named for the thing itself: "station for station" says
		// nothing more.
		return "Pick " + withArticle(p.opts.what)
	}
	return "Pick " + withArticle(p.opts.what) + " for " + label
}

// helpTopic is the form's help page.
func (p pickerScreen) helpTopic() topic { return p.topic }

// editing is true: what is typed narrows the list, so q and ? are letters.
func (pickerScreen) editing() bool { return true }

// keys lists the picker's keys.
func (pickerScreen) keys() []keyHelp {
	return []keyHelp{{"type", "narrow"}, {"up/down", "move"}, {"enter", "pick"}, {"esc", "keep the value"}}
}

// command is the form's command with the choice under the cursor in it, so
// the line shows what the pick will do before enter.
func (p pickerScreen) command(c *ctx) string {
	f := p.form
	f.fields = append([]formField{}, f.fields...)
	if w, ok := p.current(); ok {
		fld := &f.fields[p.field]
		i := slices.Index(fld.choices, w)
		if i < 0 {
			fld.choices = append(slices.Clone(fld.choices), w)
			i = len(fld.choices) - 1
		}
		fld.sel = i
	}
	return f.command(c)
}

// typedRow says whether the list starts with a row that uses the text typed
// as it is: a picker that takes typed values, with text that is none of the
// choices.
func (p pickerScreen) typedRow() bool {
	t := strings.TrimSpace(p.filter.value())
	if p.opts.typed == nil || t == "" || p.secretTyped() {
		return false
	}
	return !slices.ContainsFunc(p.items, func(it pickItem) bool { return it.word == t })
}

// rows is how many rows the list has, the typed row included.
func (p pickerScreen) rows() int {
	n := len(p.shown)
	if p.typedRow() {
		n++
	}
	return n
}

// current is the word under the cursor. The row that uses the text typed
// comes after every choice that matches it, so a word that narrows the list
// picks a listed thing first.
func (p pickerScreen) current() (string, bool) {
	i := p.cursor
	switch {
	case i >= 0 && i < len(p.shown):
		return p.items[p.shown[i]].word, true
	case i == len(p.shown) && p.typedRow():
		return strings.TrimSpace(p.filter.value()), true
	}
	return "", false
}

// refilter recomputes the rows that match the filter and keeps the cursor
// inside them.
func (p pickerScreen) refilter() pickerScreen {
	q := strings.ToLower(strings.TrimSpace(p.filter.value()))
	p.shown = p.shown[:0:0]
	p.msg = ""
	if p.secretTyped() {
		// A whole key matches nothing and is used as nothing: it is drawn
		// as stars while it is there and wiped by enter.
		p.msg = fault.Message(output.CheckKeyID("nopacs_"))
		p.cursor = 0
		return p
	}
	for i, it := range p.items {
		if q == "" || strings.Contains(strings.ToLower(it.word+" "+it.desc), q) {
			p.shown = append(p.shown, i)
		}
	}
	if q != "" {
		// The word typed whole comes first, then the words it begins, so
		// "Modality" picks Modality and not EquipmentModality, which a long
		// list such as the data dictionary sorts before it.
		rank := func(i int) int {
			w := strings.ToLower(p.items[i].word)
			switch {
			case w == q:
				return 0
			case strings.HasPrefix(w, q):
				return 1
			}
			return 2
		}
		slices.SortStableFunc(p.shown, func(a, b int) int { return rank(a) - rank(b) })
	}
	p.cursor = min(max(p.cursor, 0), max(p.rows()-1, 0))
	return p
}

// narrowCmd asks the server for the choices that start with the text typed,
// when the list was cut and the field knows how to ask; it goes back to the
// list read first when the text is cleared.
func (p *pickerScreen) narrowCmd(c *ctx) tea.Cmd {
	if !p.wasCut || p.opts.narrow == nil || p.secretTyped() {
		return nil
	}
	p.narrowGen++
	prefix := strings.TrimSpace(p.filter.value())
	if prefix == "" {
		p.items, p.opts.cut = p.all, p.wasCut && !p.opts.always
		return nil
	}
	cl, gen, narrow := c.client, p.narrowGen, p.opts.narrow
	return c.call(p.id, func(ctx context.Context) tea.Msg {
		items, cut, err := narrow(ctx, cl, prefix)
		if err != nil {
			return failMsg{err}
		}
		return pickNarrowMsg{gen: gen, items: items, cut: cut}
	})
}

// update applies a message.
func (p pickerScreen) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case pickNarrowMsg:
		if msg.gen == p.narrowGen {
			p.items, p.opts.cut = msg.items, msg.cut
			p = p.refilter()
		}
	case failMsg:
		p.msg = refusalLine(msg.err)
	case tea.PasteMsg:
		p.filter, _ = p.filter.update(msg)
		return p.filtered(c)
	case tea.KeyPressMsg:
		return p.key(c, msg)
	}
	return p, nil
}

// key applies a key press.
func (p pickerScreen) key(c *ctx, k tea.KeyPressMsg) (screen, tea.Cmd) {
	page := max(p.listRoom(c)-1, 1)
	switch k.String() {
	case "esc":
		return p, back(false, "")
	case "up":
		p.cursor = max(p.cursor-1, 0)
	case "down":
		p.cursor = min(p.cursor+1, max(p.rows()-1, 0))
	case "pgup":
		p.cursor = max(p.cursor-page, 0)
	case "pgdown":
		p.cursor = min(p.cursor+page, max(p.rows()-1, 0))
	case "enter":
		return p.pick()
	default:
		p.filter, _ = p.filter.update(k)
		return p.filtered(c)
	}
	return p, nil
}

// takeAhead puts the letters typed while the picker was on its way after the
// text it opened with, and narrows the list by the whole.
func (p pickerScreen) takeAhead(c *ctx, text string) (screen, tea.Cmd) {
	p.filter = p.filter.insert(text)
	return p.filtered(c)
}

// filtered applies what was typed: the list narrows.
func (p pickerScreen) filtered(c *ctx) (screen, tea.Cmd) {
	p.cursor = 0
	cmd := p.narrowCmd(c)
	return p.refilter(), cmd
}

// secretTyped says a whole key was typed or pasted into a picker of key ids.
func (p pickerScreen) secretTyped() bool {
	return p.keyID && strings.HasPrefix(strings.TrimSpace(p.filter.value()), "nopacs_")
}

// pick ends the picker with the word under the cursor, which goes to the form
// once the picker is left. A whole key typed is wiped and refused instead.
func (p pickerScreen) pick() (screen, tea.Cmd) {
	if p.secretTyped() {
		p.filter = field{}
		p = p.refilter()
		p.msg = fault.Message(output.CheckKeyID("nopacs_"))
		return p, nil
	}
	w, ok := p.current()
	if !ok {
		p.msg = "nothing to pick: nothing matches what is typed"
		return p, nil
	}
	typed := p.typedRow() && p.cursor == len(p.shown)
	if typed {
		if err := p.opts.typed(w); err != nil {
			p.msg = fault.Message(err)
			return p, nil
		}
	}
	to, m := p.form.id, pickedMsg{field: p.field, word: w, typed: typed}
	return p, func() tea.Msg {
		return backMsg{then: func() tea.Msg { return deliverMsg{to: to, msg: m} }}
	}
}

// pickerHead is how many lines the picker draws above its list: what it is
// for, a blank, the filter, a blank.
const pickerHead = 4

// listRoom is how many rows of the list fit under the head and above the
// count and message lines.
func (p pickerScreen) listRoom(c *ctx) int { return max(c.bodyHeight()-pickerHead-2, 1) }

// view draws the filter, the rows that match with the cursor's between
// arrows, how many match, and why the last pick was refused.
func (p pickerScreen) view(c *ctx) []string {
	old := "nothing"
	if fld := p.form.fields[p.field]; fld.sel >= 0 && fld.sel < len(fld.choices) {
		old = clean(fld.choices[fld.sel])
	}
	lines := []string{trunc("Type to narrow; enter picks; esc keeps "+old+".", c.w), ""}
	shown := p.filter
	if p.secretTyped() {
		shown.val = []rune(strings.Repeat("*", len(shown.val)))
	}
	ft, _ := shown.render(max(c.w-10, 2))
	lines = append(lines, c.st.bold("Narrow")+"  "+ft, "")
	room := p.listRoom(c)
	from := min(max(p.cursor-room/2, 0), max(p.rows()-room, 0))
	wordW := 0
	for _, i := range p.shown {
		wordW = max(wordW, width(clean(p.items[i].word)))
	}
	wordW = min(wordW, max(c.w/2, 8))
	for r := from; r < min(from+room, p.rows()); r++ {
		word, desc := strings.TrimSpace(p.filter.value()), "use this as typed"
		if r < len(p.shown) {
			it := p.items[p.shown[r]]
			word, desc = it.word, it.desc
		}
		prefix := "  "
		if r == p.cursor {
			prefix = "> "
		}
		line := prefix + fit(clean(word), wordW)
		if rest := c.w - width(line) - 2; desc != "" && rest > 4 {
			line += "  " + c.st.faint(trunc(clean(desc), rest))
		}
		if r == p.cursor {
			line = c.st.bold(line)
		}
		lines = append(lines, line)
	}
	lines = append(lines, "", c.st.faint(trunc(p.countText(), c.w)))
	if p.msg != "" {
		lines = append(lines, c.st.bad(trunc(clean(p.msg), c.w)))
	}
	return lines
}

// countText says how many choices match and, for a list that was cut, that
// typing narrows it.
func (p pickerScreen) countText() string {
	if len(p.items) == 0 && !p.opts.cut && p.opts.narrow == nil {
		if p.opts.typed != nil {
			return "nothing to pick from yet: type a value and press enter"
		}
		return "nothing to pick from yet; esc goes back"
	}
	t := num(int64(len(p.shown))) + " of " + num(int64(len(p.items))) + " shown"
	switch {
	case p.opts.always && p.opts.narrow != nil:
		t = "the common choices; type more to find others · " + t
	case p.opts.cut && p.opts.narrow != nil:
		t = "first " + num(choiceMost) + "; type to narrow · " + t
	case p.opts.cut:
		// The list method takes no prefix: typing narrows what was read.
		t = "first " + num(choiceMost) + " only; typing narrows these · " + t
	}
	return t
}

// cursorAt puts the cursor in the filter.
func (p pickerScreen) cursorAt(c *ctx) (int, int, bool) {
	_, col := p.filter.render(max(c.w-10, 2))
	return width("Narrow") + 2 + col, 2, true
}
