// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
)

// The form's side of a picker field: the keys that open the list, the pick
// that comes back, and the dependent fields read again when it changes.

// pickerKey handles a key on a picker field: enter opens the list (or sends
// the form when the last field was just picked), text typed opens it
// narrowed by that text, and left and right step through the choices in
// place. It reports false for the keys the form moves by.
func (f formScreen) pickerKey(c *ctx, k tea.KeyPressMsg) (screen, tea.Cmd, bool) {
	cur := f.fields[f.focus]
	name := k.String()
	armed := f.armed
	f.armed = false
	switch name {
	case "tab", "shift+tab", "up", "down", "esc":
		return f, nil, false
	case "enter":
		if armed {
			return nil, nil, false
		}
		return f, f.openPicker(c, ""), true
	case "left", "right":
		if len(cur.choices) == 0 {
			return f, nil, true
		}
		f.fields = append([]formField{}, f.fields...)
		fld := &f.fields[f.focus]
		n := len(fld.choices)
		switch {
		case fld.sel < 0 && name == "right":
			fld.sel = 0
		case fld.sel < 0:
			fld.sel = n - 1
		case name == "right":
			fld.sel = (fld.sel + 1) % n
		default:
			fld.sel = (fld.sel + n - 1) % n
		}
		nf, cmd := f.afterChange(c, f.focus)
		return nf, cmd, true
	}
	if k.Text != "" && k.Mod&(tea.ModCtrl|tea.ModAlt) == 0 {
		return f, f.openPicker(c, k.Text), true
	}
	return f, nil, true
}

// openPicker pushes the picker over the form for the focused field, its
// filter holding text.
func (f formScreen) openPicker(c *ctx, text string) tea.Cmd {
	fld := f.fields[f.focus]
	if fld.pick.catalog != nil {
		return f.openCatalogPicker(c, *fld.pick.catalog)
	}
	if c.opening != 0 {
		// A picker is already on its way: a word typed fast reaches the form
		// before the list is on screen, and every letter after the first
		// belongs to that list's filter, not to a second list.
		c.ahead += text
		return nil
	}
	if fld.pick.reading {
		return say("the choices of " + strings.ToLower(fld.label) + " are still being read")
	}
	p := pickerScreen{
		base: base{id: c.newID()}, form: f, field: f.focus, all: fld.items(), opts: *fld.pick,
		keyID: fld.keyID, topic: f.topic, wasCut: fld.pick.cut || fld.pick.always,
	}
	p.items = p.all
	p.filter = field{}.set(text)
	p = p.refilter()
	p.cursor = max(slices.IndexFunc(p.shown, func(i int) bool { return i == fld.sel }), 0)
	c.opening, c.ahead = p.id, ""
	return push(p, p.narrowCmd(c))
}

// applyPick takes a picker's answer: the word goes into its field, the form
// moves on as enter would (to the next field; on the last one the next enter
// sends the form), and the fields that follow it are read again.
func (f formScreen) applyPick(c *ctx, m pickedMsg) (screen, tea.Cmd) {
	if m.field < 0 || m.field >= len(f.fields) {
		return f, nil
	}
	f.fields = append([]formField{}, f.fields...)
	fld := &f.fields[m.field]
	i := slices.Index(fld.choices, m.word)
	if i < 0 {
		fld.choices = append(slices.Clone(fld.choices), m.word)
		fld.descs = append(slices.Clone(fld.descs), "typed")
		i = len(fld.choices) - 1
	}
	fld.sel = i
	f.msg = ""
	f.focus = m.field
	if m.field < len(f.fields)-1 {
		f.focus++
	} else {
		f.armed = true
	}
	return f.afterChange(c, m.field)
}

// afterChange runs the form's own reaction to a field's new value, then reads
// again the choices of every field that follows it.
func (f formScreen) afterChange(c *ctx, i int) (formScreen, tea.Cmd) {
	var cmds []tea.Cmd
	if f.changed != nil {
		var cmd tea.Cmd
		f, cmd = f.changed(c, f, i)
		cmds = append(cmds, cmd)
	}
	label := f.fields[i].label
	for j := range f.fields {
		if p := f.fields[j].pick; p != nil && p.parent == label && p.read != nil {
			var cmd tea.Cmd
			f, cmd = f.readDependent(c, j)
			cmds = append(cmds, cmd)
		}
	}
	return f, tea.Batch(cmds...)
}

// startReads reads the choices of every dependent field whose parent already
// holds a value: a form opened with its parent preset.
func (f formScreen) startReads(c *ctx) (formScreen, tea.Cmd) {
	var cmds []tea.Cmd
	for j := range f.fields {
		if p := f.fields[j].pick; p != nil && p.read != nil && f.valueOf(p.parent) != "" {
			var cmd tea.Cmd
			f, cmd = f.readDependent(c, j)
			cmds = append(cmds, cmd)
		}
	}
	return f, tea.Batch(cmds...)
}

// readDependent starts a read of field j's choices for its parent's value now,
// under a new generation. Its choices are emptied until the answer comes, so
// a value picked for the old parent is never sent with the new one.
func (f formScreen) readDependent(c *ctx, j int) (formScreen, tea.Cmd) {
	f.fields = append([]formField{}, f.fields...)
	fld := &f.fields[j]
	opts := *fld.pick
	opts.gen++
	opts.failed, opts.cut = "", false
	parent := f.valueOf(opts.parent)
	opts.reading = parent != ""
	fld.pick = &opts
	fld.choices, fld.descs, fld.sel = nil, nil, -1
	if parent == "" {
		return f, nil
	}
	cl, gen, read := c.client, opts.gen, opts.read
	return f, c.call(f.id, func(ctx context.Context) tea.Msg {
		items, cut, err := read(ctx, cl, parent)
		return pickReadMsg{field: j, gen: gen, items: items, cut: cut, err: err}
	})
}

// applyRead takes the answer of a dependent read, unless a newer read was
// started since.
func (f formScreen) applyRead(m pickReadMsg) formScreen {
	if m.field < 0 || m.field >= len(f.fields) || f.fields[m.field].pick == nil || f.fields[m.field].pick.gen != m.gen {
		return f
	}
	f.fields = append([]formField{}, f.fields...)
	fld := &f.fields[m.field]
	opts := *fld.pick
	opts.reading, opts.cut = false, m.cut
	if m.err != nil {
		opts.failed = refusalLine(m.err)
	}
	fld.pick = &opts
	fld.setItems(m.items)
	if len(fld.choices) == 1 {
		fld.sel = 0
	}
	return f
}

// pickerText is how a picker field is drawn on its form: the word picked and
// what it is, or what to do when nothing is.
func pickerText(fld formField, avail int) string {
	o := fld.pick
	switch {
	case o.reading:
		return trunc("reading the choices…", max(avail, 1))
	case o.failed != "":
		return trunc("the choices could not be read: "+clean(o.failed), max(avail, 1))
	case fld.sel >= 0 && fld.sel < len(fld.choices):
		t := clean(fld.choices[fld.sel])
		if fld.sel < len(fld.descs) && fld.descs[fld.sel] != "" {
			t += "  (" + clean(fld.descs[fld.sel]) + ")"
		}
		return trunc(t+"  ▾", max(avail, 1))
	case o.catalog != nil:
		return trunc("none picked: enter opens the catalog of "+clean(o.catalog.tenant)+"  ▾", max(avail, 1))
	case len(fld.choices) == 0 && o.typed == nil:
		return trunc("none to choose", max(avail, 1))
	}
	return trunc("none picked: enter opens the list of "+itoa(int64(len(fld.choices)))+"  ▾", max(avail, 1))
}
