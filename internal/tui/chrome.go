// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"sort"
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/version"
)

// This file draws what surrounds every screen: the header (where the person
// is, as a path, and which server), the line under it (the screen's title and
// who is connected), the one-line hint with the command that does the same,
// and the key hints, which are cut by priority and never by the screen's edge.

// crumber is a screen that names itself for the path in the header.
type crumber interface {
	crumb() string
}

// commander is a screen that knows the command of the command line that does
// what it shows, for the hint line.
type commander interface {
	command(c *ctx) string
}

// pathSep joins the parts of the path in the header.
const pathSep = " › "

// crumbOf is the name a screen has in the path: its own, or its title without
// the count, and for a title such as "Storages of lab1" the kind alone, since
// the tenant is already in the path.
func crumbOf(c *ctx, s screen) string {
	if cr, ok := s.(crumber); ok {
		if t := cr.crumb(); t != "" {
			return clean(t)
		}
	}
	t := s.title(c)
	if i := strings.Index(t, "  ["); i >= 0 {
		t = t[:i]
	}
	if i := strings.Index(t, " of "); i > 0 {
		t = strings.ToLower(t[:i])
	}
	return clean(t)
}

// path is the parts of the path from the menu to the screen on top.
func (m model) path() []string {
	parts := []string{"nopacs"}
	for _, s := range m.stack[1:] {
		parts = append(parts, crumbOf(m.c, s))
	}
	return parts
}

// fitPath joins the parts of a path into at most w cells. When they do not
// fit, the first part stays and the middle is replaced by an ellipsis, the
// nearest parts being the ones kept, because they say where the person is.
func fitPath(parts []string, w int) string {
	full := strings.Join(parts, pathSep)
	if width(full) <= w || len(parts) < 2 {
		return trunc(full, w)
	}
	for keep := len(parts) - 1; keep >= 1; keep-- {
		cand := parts[0] + pathSep + ellipsis + pathSep + strings.Join(parts[len(parts)-keep:], pathSep)
		if width(cand) <= w {
			return cand
		}
	}
	return trunc(parts[0]+pathSep+ellipsis+pathSep+parts[len(parts)-1], w)
}

// serverTexts are the ways the header can name the server, from the most to
// the least it says: the address with the version, the version alone, and a
// version that differs from this program's marked as such.
func serverTexts(c *ctx) []string {
	where := clean(c.where)
	ver := clean(c.server.Version)
	if ver == "" {
		return []string{where}
	}
	short := "server " + ver
	long := short
	if versionWarning(c.server) != "" {
		local := clean(version.Get().Version)
		l, r := version.Names(version.Get(), c.server)
		long = "server " + clean(r) + " (this program is " + clean(l) + ": they may not understand each other)"
		short = short + " (differs from " + local + ")"
		return []string{where + "  " + long, where + "  " + short, short, "server " + ver + " (differs)"}
	}
	return []string{where + "  " + long, short}
}

// rightText is a text for the right of the header: how it is measured, and how
// it is drawn.
type rightText struct{ plain, shown string }

// liveTexts are the ways the header can say, on a screen that refreshes itself,
// that it is live (or paused) and when it last changed, and that the server's
// build differs from this program's; the longest first. The word is always
// there beside the dot, so color is never the only signal.
func (m model) liveTexts() []rightText {
	c := m.c
	differs := versionWarning(c.server) != ""
	var out []rightText
	if lv, ok := m.top().(liver); ok && lv.isLive() && c.refresh > 0 {
		dot, word, t := dotOn, "live", toneGood
		if c.slow() {
			word = "live (slow)"
		}
		if c.paused {
			dot, word, t = dotOff, "paused", toneOff
			if c.idlePaused {
				word = "paused (idle)"
			}
		}
		state := dot + " " + word
		long := ""
		if at := lv.refreshedAt(); !at.IsZero() {
			long = "  updated " + at.In(c.loc).Format("15:04:05")
		}
		warn := ""
		if differs {
			warn = "  version differs"
		}
		if long != "" || warn != "" {
			out = append(out, rightText{state + long + warn, c.st.paint(t, state) + c.st.faint(long+warn)})
		}
		out = append(out, rightText{state, c.st.paint(t, state)})
		return out
	}
	if differs {
		out = append(out, rightText{"server version differs", c.st.faint("server version differs")})
	}
	return out
}

// header is the first line: the path on the left, and on the right whether the
// screen is live. The path wins: it is never cut for what stands beside it. The
// server's address is on the home screen only.
func (m model) header() string {
	c := m.c
	parts := m.path()
	full := strings.Join(parts, pathSep)
	if len(m.stack) > 1 {
		for _, r := range m.liveTexts() {
			if width(full)+2+width(r.plain) <= c.w {
				return c.st.bold(full) + strings.Repeat(" ", c.w-width(full)-width(r.plain)) + r.shown
			}
		}
		return c.st.bold(fitPath(parts, c.w))
	}
	// The home screen: the path is the one word, the server's address and version
	// take what is left, cut by priority, and the live state ends the line.
	var tail, tailShown string
	if lt := m.liveTexts(); len(lt) > 0 {
		short := lt[len(lt)-1]
		tail, tailShown = "  "+short.plain, "  "+short.shown
	}
	cands := serverTexts(c)
	for _, s := range cands {
		if width(full)+2+width(s)+width(tail) <= c.w {
			return c.st.bold(full) + strings.Repeat(" ", c.w-width(full)-width(s)-width(tail)) + c.st.faint(s) + tailShown
		}
	}
	// A long address is cut to what is left beside the whole path, keeping the
	// version after it.
	if len(cands) > 1 {
		short := cands[len(cands)-1]
		if room := c.w - width(full) - 4 - width(short) - width(tail); room >= 12 {
			right := trunc(clean(c.where), room) + "  " + short
			return c.st.bold(full) + strings.Repeat(" ", c.w-width(full)-width(right)-width(tail)) + c.st.faint(right) + tailShown
		}
	}
	return c.st.bold(fitPath(parts, c.w))
}

// who words who is connected, for the line under the header.
func (m model) whoText() string {
	switch {
	case m.whoFailed, m.c.client == nil:
		// Nothing to ask yet: the connect screen is the first one.
		return "not connected"
	case m.who == nil:
		return "connecting"
	}
	return callerText(m.who)
}

// callerText words a caller: the local operator with its user, or a key with
// its holder.
func callerText(p *v1.Principal) string {
	switch caller := p.GetCaller().(type) {
	case *v1.Principal_LocalOperator:
		return "local operator (user " + caller.LocalOperator.GetUserId() + ")"
	case *v1.Principal_Key:
		return "key " + output.KeyLabel(caller.Key)
	}
	return "unknown caller"
}

// titleLine is the screen's title with who is connected at the right edge when
// there is room for both.
func (m model) titleLine() string {
	c := m.c
	title := m.top().title(c)
	who := clean(m.whoText())
	if width(title)+2+width(who) <= c.w {
		return c.st.bold(title) + strings.Repeat(" ", c.w-width(title)-width(who)) + c.st.faint(who)
	}
	return c.st.bold(fit(title, c.w))
}

// maxHintRows is the most lines the command is wrapped onto.
const maxHintRows = 4

// hintLines are the lines of the command of the command line that does what
// the screen shows, or none, so a person learns the command line from the
// screens. A command longer than the width continues on the next line, and
// every line but the last ends in a backslash, so the lines paste into a
// shell as the one command (see wrapCommand); only a command that would need
// more than maxHintRows lines ends in an ellipsis.
func (m model) hintLines() []string {
	text := m.commandOf(m.top())
	if text == "" {
		return nil
	}
	rows := wrapCommand("$ "+clean(text), m.c.w)
	limit := maxHintRows
	if m.c.h < 24 {
		// A short terminal keeps its lines for the screen.
		limit = 2
	}
	if len(rows) > limit {
		rows = rows[:limit]
		rows[limit-1] = strings.TrimSuffix(rows[limit-1], "\\") + ellipsis
	}
	for i := range rows {
		// A quoted word longer than a line (a long Windows path) stays whole
		// in its row; the row is cut at the screen's edge, never drawn past it.
		rows[i] = m.c.st.faint(trunc(rows[i], m.c.w))
	}
	return rows
}

// wrapCommand breaks a command into lines of at most w cells (when a quoted
// word is not longer than that) that paste into a shell as the one command:
// a break falls only between words, outside single quotes, with the line
// ending in " \", which the shell reads as a space; the words and their
// spaces are otherwise kept as they are. A word longer than a line, outside
// quotes, is continued with a backslash alone, which a shell joins with
// nothing between; one inside quotes stays whole on a line of its own, which
// a terminal may clip, since a break inside quotes would paste a backslash.
func wrapCommand(text string, w int) []string {
	room := w - 2
	if room < 8 {
		room = 8
	}
	var words []string
	start, quoted := 0, false
	for i, r := range text {
		switch {
		case r == '\'':
			quoted = !quoted
		case r == ' ' && !quoted:
			words = append(words, text[start:i])
			start = i + 1
		}
	}
	words = append(words, text[start:])
	var rows []string
	cur := ""
	have := false
	flush := func() {
		rows = append(rows, cur)
		cur, have = "", false
	}
	for _, word := range words {
		if width(word) > room {
			// Fill what is left of the line first, then continue the word.
			if have {
				cur += " "
				flush()
				rows[len(rows)-1] = strings.TrimSuffix(rows[len(rows)-1], " ") + " \\"
			}
			if strings.ContainsRune(word, '\'') {
				rows = append(rows, word+" \\")
				continue
			}
			var part strings.Builder
			n := 0
			for _, r := range word {
				if n+width(string(r)) > room {
					rows = append(rows, part.String()+"\\")
					part.Reset()
					n = 0
				}
				part.WriteRune(r)
				n += width(string(r))
			}
			cur, have = part.String(), true
			continue
		}
		switch {
		case !have:
			cur, have = word, true
		case width(cur)+1+width(word) <= room:
			cur += " " + word
		default:
			rows = append(rows, cur+" \\")
			cur = word
		}
	}
	if have {
		rows = append(rows, cur)
	}
	// The last row never ends in a continuation.
	if n := len(rows); n > 0 {
		rows[n-1] = strings.TrimSuffix(strings.TrimSuffix(rows[n-1], "\\"), " ")
		if rows[n-1] == "" && n > 1 {
			rows = rows[:n-1]
		}
	}
	return rows
}

// commandOf is the command a screen shows: its own, or, for a screen opened
// as a place that names none itself, its place's, with the tenant and name.
func (m model) commandOf(s screen) string {
	if cm, ok := s.(commander); ok {
		if text := cm.command(m.c); text != "" {
			return text
		}
	}
	if ref, ok := m.c.placeOf(s.sid()); ok {
		if p, ok := placeByID(ref.id); ok {
			return fill(p.Command, ref.args)
		}
	}
	return ""
}

// keyRank orders keys for dropping: the keys that leave a screen or act on the
// row come first, and the quit key last.
func keyRank(k keyHelp) int {
	switch k.key {
	case "esc", "enter", "any key":
		return 0
	case "q":
		return 2
	}
	return 1
}

// fitKeys writes keys into at most w cells, most useful first. When all of them
// (and, with help, the help and quit keys) fit, they are written as they are.
// When not, the keys are chosen by rank, then in the order the screen gave
// them, and shown in that order, the line ending in "? more" where the help
// screen can list the rest, or "…" where it cannot (a screen taking text).
func fitKeys(keys []keyHelp, w int, help bool) string {
	cands := append([]keyHelp(nil), keys...)
	if help {
		cands = append(cands, keyHelp{"q", "quit"})
	}
	texts := make([]string, len(cands))
	for i, k := range cands {
		texts[i] = k.key + " " + k.what
	}
	all := strings.Join(texts, "  ")
	if help {
		if line := all[:len(all)-len("q quit")] + "? help  q quit"; width(line) <= w {
			return line
		}
	} else if width(all) <= w {
		return all
	}
	tail := ellipsis
	if help {
		tail = "? more"
	}
	budget := w - width(tail)
	order := make([]int, len(cands))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool { return keyRank(cands[order[a]]) < keyRank(cands[order[b]]) })
	chosen := make([]bool, len(cands))
	used := 0
	for _, i := range order {
		need := width(texts[i])
		if used > 0 {
			need += 2
		}
		if used+need+2 <= budget {
			chosen[i] = true
			used += need
		}
	}
	var kept []string
	for i, ok := range chosen {
		if ok {
			kept = append(kept, texts[i])
		}
	}
	if len(kept) == 0 {
		return trunc(tail, w)
	}
	return strings.Join(kept, "  ") + "  " + tail
}

// hints is the last line: the screen's keys, cut to the screen's width.
func (m model) hints() string {
	c := m.c
	// The screen that asks before it is left says what each key does itself.
	if m.bar.open {
		return c.st.faint(fitKeys(barKeys(), c.w, false))
	}
	_, guarded := m.top().(guard)
	help := !m.top().editing() && !guarded
	keys := m.top().keys()
	if m.top().editing() && !guarded {
		// A screen taking text has the letters, ? among them, so its help is
		// one key that is no letter.
		keys = append(keys[:len(keys):len(keys)], keyHelp{helpKey, "help"})
	}
	return c.st.faint(fitKeys(keys, c.w, help))
}
