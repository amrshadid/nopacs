// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strconv"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
)

// maxFieldRunes bounds what can be typed or pasted into a field. The
// contract's longest typed value, a holder, is 256 bytes; a field that took
// more would only be refused by the server later.
const maxFieldRunes = 256

// field is a one-line text input. It is written here, not taken from a
// library, because the library's input reads the system clipboard through
// another program on Linux, and a screen that handles key ids and names has no
// need to reach outside the process.
type field struct {
	val []rune
	pos int
	// limit, when set, is how many runes the field takes in place of
	// maxFieldRunes: a document pasted whole, such as a worklist step's DICOM
	// JSON. Such a field keeps a pasted line break or tab as a space, which a
	// JSON document reads the same.
	limit int
	// keepLines makes the field keep line breaks, typed with ctrl+j or
	// pasted: a value of several lines, such as a setting of one entry a
	// line, which spaces in place of the breaks would change.
	keepLines bool
}

// value is the text typed so far.
func (f field) value() string { return string(f.val) }

// most is how many runes the field takes.
func (f field) most() int {
	if f.limit > 0 {
		return f.limit
	}
	return maxFieldRunes
}

// cleanInput is what the field keeps of text typed or pasted: no control
// characters, a document field's line breaks and tabs as spaces.
func (f field) cleanInput(s string) string {
	if f.keepLines {
		s = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\t", " ").Replace(s)
		return strings.Map(func(r rune) rune {
			if r != '\n' && unicode.IsControl(r) {
				return -1
			}
			return r
		}, s)
	}
	if f.limit > 0 {
		s = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ", "\t", " ").Replace(s)
	}
	return dropControl(s)
}

// set replaces the text and puts the cursor at its end.
func (f field) set(s string) field {
	f.val = []rune(f.cleanInput(s))
	if len(f.val) > f.most() {
		f.val = f.val[:f.most()]
	}
	f.pos = len(f.val)
	return f
}

// insert puts text at the cursor, without control characters and within the
// limit.
func (f field) insert(s string) field {
	add := []rune(f.cleanInput(s))
	if room := f.most() - len(f.val); len(add) > room {
		add = add[:max(room, 0)]
	}
	val := make([]rune, 0, len(f.val)+len(add))
	val = append(val, f.val[:f.pos]...)
	val = append(val, add...)
	val = append(val, f.val[f.pos:]...)
	f.val = val
	f.pos += len(add)
	return f
}

// update applies a key press or a paste and reports whether the field used it,
// so a screen can give the keys a field does not want to its own commands.
func (f field) update(msg tea.Msg) (field, bool) {
	switch msg := msg.(type) {
	case tea.PasteMsg:
		return f.insert(msg.Content), true
	case tea.KeyPressMsg:
		switch msg.String() {
		case "left", "ctrl+b":
			f.pos = max(f.pos-1, 0)
		case "right", "ctrl+f":
			f.pos = min(f.pos+1, len(f.val))
		case "home", "ctrl+a":
			f.pos = 0
		case "end", "ctrl+e":
			f.pos = len(f.val)
		case "backspace", "ctrl+h":
			if f.pos > 0 {
				f.val = append(append([]rune{}, f.val[:f.pos-1]...), f.val[f.pos:]...)
				f.pos--
			}
		case "delete", "ctrl+d":
			if f.pos < len(f.val) {
				f.val = append(append([]rune{}, f.val[:f.pos]...), f.val[f.pos+1:]...)
			}
		case "ctrl+u":
			f.val = append([]rune{}, f.val[f.pos:]...)
			f.pos = 0
		case "ctrl+k":
			f.val = append([]rune{}, f.val[:f.pos]...)
		case "ctrl+w":
			start := f.pos
			for start > 0 && unicode.IsSpace(f.val[start-1]) {
				start--
			}
			for start > 0 && !unicode.IsSpace(f.val[start-1]) {
				start--
			}
			f.val = append(append([]rune{}, f.val[:start]...), f.val[f.pos:]...)
			f.pos = start
		default:
			if msg.Text == "" || msg.Mod&(tea.ModCtrl|tea.ModAlt) != 0 {
				return f, false
			}
			return f.insert(msg.Text), true
		}
		return f, true
	}
	return f, false
}

// renderLines draws a document field over at most rows lines of avail cells,
// the text broken where a line is full, the lines shown those that hold the
// cursor (the last ones while it is at the end), and says where the cursor is
// among them. It measures each rune once, so a document of tens of thousands
// of runes draws as fast as a name.
func (f field) renderLines(avail, rows int) (lines []string, cx, cy int) {
	if avail < 2 || rows < 1 {
		return []string{""}, 0, 0
	}
	var chunks []string
	var cur strings.Builder
	curW, curRow, curCol := 0, 0, 0
	for i, r := range f.val {
		if i == f.pos {
			curRow, curCol = len(chunks), curW
		}
		if r == '\n' {
			// A line break starts a line of its own and is not drawn.
			chunks = append(chunks, cur.String())
			cur.Reset()
			curW = 0
			continue
		}
		rw := width(string(r))
		if curW+rw > avail-1 {
			chunks = append(chunks, cur.String())
			cur.Reset()
			curW = 0
			if i == f.pos {
				curRow, curCol = len(chunks), 0
			}
		}
		cur.WriteRune(r)
		curW += rw
	}
	chunks = append(chunks, cur.String())
	if f.pos >= len(f.val) {
		curRow, curCol = len(chunks)-1, curW
	}
	from := max(min(curRow-rows+1, len(chunks)-rows), 0)
	if curRow < from {
		from = curRow
	}
	to := min(from+rows, len(chunks))
	return chunks[from:to], curCol, curRow - from
}

// render returns the text that fits in avail cells, scrolled so the cursor is
// inside it, and the column of the cursor within that text. Text typed by a
// person is not cleaned: it never came from the network, and control
// characters never enter a field.
func (f field) render(avail int) (text string, cursorCol int) {
	if avail < 2 {
		return "", 0
	}
	start := 0
	for start < f.pos && width(string(f.val[start:f.pos])) > avail-1 {
		start++
	}
	end := len(f.val)
	for end > f.pos && width(string(f.val[start:end])) > avail-1 {
		end--
	}
	return string(f.val[start:end]), width(string(f.val[start:f.pos]))
}

// choiceLine joins the words of a choice into at most avail cells. When they
// do not fit, it shows the run of them that holds the one picked, with an arrow
// and how many are out of sight at the end where more are, so the line never
// runs past the screen, the pick is always in view and nobody takes the choices
// in sight for all there are.
func choiceLine(parts []string, sel, avail int) string {
	all := strings.Join(parts, " ")
	if width(all) <= avail {
		return all
	}
	for start := 0; start <= sel; start++ {
		var b strings.Builder
		end := start
		for end < len(parts) {
			next := parts[end]
			if end > start {
				next = " " + next
			}
			arrows := 0
			if start > 0 {
				arrows += width(moreBefore(start))
			}
			if end+1 < len(parts) {
				arrows += width(moreAfter(len(parts) - end - 1))
			}
			if width(b.String())+width(next)+arrows > avail {
				break
			}
			b.WriteString(next)
			end++
		}
		if end > sel {
			out := b.String()
			if start > 0 {
				out = moreBefore(start) + out
			}
			if end < len(parts) {
				out += moreAfter(len(parts) - end)
			}
			return out
		}
	}
	return trunc(parts[sel], avail)
}

// moreBefore and moreAfter say how many choices are out of sight on each side
// of a line of them.
func moreBefore(n int) string { return "‹ " + strconv.Itoa(n) + " more " }
func moreAfter(n int) string  { return " " + strconv.Itoa(n) + " more ›" }

// maxChoiceLines bounds the lines the choices of the focused field take, so a
// field with very many leaves room for the rest of the form.
const maxChoiceLines = 6

// choiceRows lays every choice out over as many lines of at most avail cells
// as they need, so a person choosing sees all there is to choose from. It falls
// back to the one line of choiceLine when they need more than maxChoiceLines.
// at is the line of the selected one, which a short screen keeps in view.
func choiceRows(parts []string, sel, avail int) (rows []string, at int) {
	line := ""
	for i, p := range parts {
		p = trunc(p, avail)
		switch {
		case line == "":
			line = p
		case width(line)+1+width(p) <= avail:
			line += " " + p
		default:
			rows = append(rows, line)
			line = p
		}
		if i == sel {
			at = len(rows)
		}
	}
	rows = append(rows, line)
	if len(rows) > maxChoiceLines {
		return []string{choiceLine(parts, sel, avail)}, 0
	}
	return rows, at
}
