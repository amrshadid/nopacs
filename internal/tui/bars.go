// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"sort"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/amrshadid/nopacs/internal/cli/output"
)

// num writes a count with thousands separators: 12345 as 12,345. Every count a
// screen shows goes through it, so the numbers read the same everywhere.
func num(n int64) string {
	s := strconv.FormatInt(n, 10)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	if len(s) > 3 {
		var b strings.Builder
		pre := len(s) % 3
		if pre > 0 {
			b.WriteString(s[:pre])
		}
		for i := pre; i < len(s); i += 3 {
			if b.Len() > 0 {
				b.WriteByte(',')
			}
			b.WriteString(s[i : i+3])
		}
		s = b.String()
	}
	if neg {
		return "-" + s
	}
	return s
}

// barCells is how wide the bars of a screen are, in cells.
const barCells = 10

// percentBar draws used out of total as a bar and its percentage, such as
// "███████░░░ 70%". The bar and the number say the same thing, so it reads
// without color. A total of zero (no bound) draws no bar.
func percentBar(used, total int64, cells int) string {
	if total <= 0 {
		return ""
	}
	pct := min(max(float64(used)/float64(total), 0), 1)
	// A tenth of a cell rounds up when anything is used, so a small use is
	// never drawn as empty.
	full := int(pct*float64(cells) + 0.5)
	if used > 0 && full == 0 {
		full = 1
	}
	full = min(full, cells)
	// The number never says nothing is used, or all of it, when that is not
	// so: 43 KiB of 224 GiB is "<1%", not "0%".
	text := strconv.Itoa(int(pct*100+0.5)) + "%"
	switch {
	case used > 0 && pct < 0.005:
		text = "<1%"
	case used < total && pct >= 0.995:
		text = ">99%"
	}
	return strings.Repeat("█", full) + strings.Repeat("░", cells-full) + " " + text
}

// barItem is one row of a group of bars: what it counts and how many.
type barItem struct {
	label string
	n     int64
}

// barRows draws each item as its label, a bar scaled to the largest, and its
// count, the count always beside the bar. The rows are sorted from the most to
// the fewest, ties by label, so the largest comes first.
func barRows(items []barItem, cells int) []string {
	items = append([]barItem(nil), items...)
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].n != items[j].n {
			return items[i].n > items[j].n
		}
		return items[i].label < items[j].label
	})
	var top int64
	labelW, numW := 0, 0
	for _, it := range items {
		top = max(top, it.n)
		labelW = max(labelW, width(it.label))
		numW = max(numW, len(num(it.n)))
	}
	out := make([]string, 0, len(items))
	for _, it := range items {
		full := 0
		if top > 0 {
			full = int(float64(it.n)/float64(top)*float64(cells) + 0.5)
			if it.n > 0 && full == 0 {
				full = 1
			}
		}
		out = append(out, padRight(it.label, labelW)+" "+strings.Repeat("█", full)+strings.Repeat("░", cells-full)+" "+
			strings.Repeat(" ", numW-len(num(it.n)))+num(it.n))
	}
	return out
}

// tone is how a state word is meant: good, a warning, bad, or none.
type tone int

const (
	toneNone tone = iota
	toneGood
	toneWarn
	toneBad
	// toneOff is a thing that is switched off, paused or not started.
	toneOff
)

// wordTone classifies the first word of a state, by the words the archive
// uses for states. A word that is none of them has no tone.
func wordTone(text string) (word string, t tone) {
	trimmed := strings.TrimLeft(text, " ")
	// An audit verdict of a log found changed is red; "not" alone is not
	// a state word ("not tried" is neither good nor bad).
	if strings.HasPrefix(trimmed, "NOT intact") {
		return "NOT", toneBad
	}
	end := strings.IndexFunc(trimmed, func(r rune) bool { return r == ' ' || r == ':' || r == ',' || r == '(' })
	if end < 0 {
		end = len(trimmed)
	}
	word = trimmed[:end]
	switch strings.ToLower(word) {
	case "ready", "up", "healthy", "ok", "done", "archived", "whole", "under", "reachable", "verified", "complete", "completed", "released",
		"active", "idle", "serving", "running", "yes", "enabled", "passed":
		return word, toneGood
	case "starting", "warned", "partial", "pending", "waiting", "switching", "held", "importing", "receiving", "storing", "checking",
		"degraded", "suspended", "nearly", "differs", "retrieving", "arriving", "scheduled", "in", "nothing":
		return word, toneWarn
	case "disabled", "paused", "off", "no", "queued":
		return word, toneOff
	case "down", "failed", "unreachable", "quarantined", "refused", "reached", "revoked", "expired", "damaged", "missing", "unhealthy", "error", "rejected", "canceled", "discontinued":
		return word, toneBad
	}
	return word, toneNone
}

// The glyphs that stand before a state word. A filled dot says the thing is
// in a state with a meaning of its own (up, down, waiting); a hollow one says
// it is off, paused or of a kind the program has no word for. The shape differs
// as well as the color, and the word always follows, so color is never the only
// signal.
const (
	dotOn  = "●"
	dotOff = "○"
)

// dotGlyph is the glyph for a tone.
func dotGlyph(t tone) string {
	if t == toneNone || t == toneOff {
		return dotOff
	}
	return dotOn
}

// withDot puts the dot of a state's tone before its text. Text with no state
// (empty, or a dash) is left as it is.
func withDot(text string) string {
	if text == "" || text == "-" || hasDot(text) {
		return text
	}
	_, t := wordTone(text)
	return dotGlyph(t) + " " + text
}

// hasDot says whether text already starts with a state dot.
func hasDot(text string) bool {
	return strings.HasPrefix(text, dotOn+" ") || strings.HasPrefix(text, dotOff+" ")
}

// dotWidth is how many cells a dot and its space take.
const dotWidth = 2

// paint colors text by a tone: green, orange, red, gray, or plain.
func (s styler) paint(t tone, text string) string {
	switch t {
	case toneGood:
		return s.good(text)
	case toneWarn:
		return s.warn(text)
	case toneBad:
		return s.bad(text)
	case toneOff:
		return s.off(text)
	}
	return text
}

// state colors a state's dot and its leading word by the state's meaning. The
// word stays in the text, so color is never the only signal; with emphasis off
// the text comes back as it was.
func (s styler) state(text string) string {
	if !s.on {
		return text
	}
	glyph := ""
	for _, g := range []string{dotOn + " ", dotOff + " "} {
		if rest, ok := strings.CutPrefix(text, g); ok {
			glyph, text = g, rest
			break
		}
	}
	word, t := wordTone(text)
	if word == "" || t == toneNone {
		if glyph != "" {
			return s.faint(strings.TrimSuffix(glyph, " ")) + " " + text
		}
		return text
	}
	idx := strings.Index(text, word)
	out := text[:idx] + s.paint(t, word) + text[idx+len(word):]
	if glyph != "" {
		out = s.paint(t, strings.TrimSuffix(glyph, " ")) + " " + out
	}
	return out
}

// warn marks something that needs attention but is not a failure: orange.
func (s styler) warn(t string) string {
	return s.apply(lipgloss.NewStyle().Foreground(lipgloss.Color("208")), t)
}

// off marks something switched off or paused: gray.
func (s styler) off(t string) string {
	return s.apply(lipgloss.NewStyle().Foreground(lipgloss.Color("8")), t)
}

// heldCount is num of a catalog row's count, or "withheld" when the server
// withheld the row's counts from a key that reads only de-identified data:
// a 0 there would say the row is empty, which it is not.
func heldCount(n int64, withheld bool) string {
	if withheld {
		return output.Withheld
	}
	return num(n)
}

// heldSize is output.Human of a catalog row's size, or "withheld" as
// heldCount says.
func heldSize(n int64, withheld bool) string {
	if withheld {
		return output.Withheld
	}
	return output.Human(n)
}

// heldText is text that words a catalog row's counts, or "counts withheld"
// when the server withheld them from the key (heldCount): one phrase reads
// better there than a "withheld" for each number.
func heldText(withheld bool, text string) string {
	if withheld {
		return "counts " + output.Withheld
	}
	return text
}
