// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/amrshadid/nopacs/internal/cli/output"
)

// This file holds what every detail screen drawn as panels shares: a panel of
// aligned rows that leaves out what is empty, the screen's keys grouped under
// the panels, and times and lengths of time said in words.

// rowsPanel is a panel of aligned label and value rows, a row with no value
// left out, then the lines of more under them (a bar, a list of callers). A
// panel with no row and no line is left out of the screen by nonEmpty.
func rowsPanel(c *ctx, title string, ps []pair, more ...func(inner int) []string) panelSpec {
	ps = present(ps)
	need := 0
	for _, p := range ps {
		// A value's longest word stands under its label at worst, two cells
		// in: the panel needs that much room to show it whole.
		need = max(need, longestWord(clean(p.value))+2)
	}
	return panelSpec{title: title, need: need, lines: func(inner int) []string {
		lines := labeledLines(c, ps, inner)
		for _, m := range more {
			lines = append(lines, m(inner)...)
		}
		return lines
	}}
}

// nonEmpty keeps the panels that have something to say at an inner width, so
// a screen never shows an empty box.
func nonEmpty(ps []panelSpec, inner int) []panelSpec {
	out := ps[:0:0]
	for _, p := range ps {
		if len(p.lines(max(inner, 10))) > 0 {
			out = append(out, p)
		}
	}
	return out
}

// defaultKeyGroup is the heading of the keys of a screen that names none.
const defaultKeyGroup = "Keys"

// keyGroupsOf groups a screen's keys under their headings, each group where
// its first key stands, so the keys read as tasks: what opens related screens
// apart from what changes the thing shown.
func keyGroupsOf(acts []action) []keyColumn {
	var out []keyColumn
	at := map[string]int{}
	for _, a := range acts {
		g := a.group
		if g == "" {
			g = defaultKeyGroup
		}
		i, ok := at[g]
		if !ok {
			i = len(out)
			at[g] = i
			out = append(out, keyColumn{heading: g})
		}
		out[i].keys = append(out[i].keys, keyHelp{a.key, a.help})
	}
	return out
}

// withKeys sets a screen's key groups under its lines: headed columns when
// they fit the height left, one group to a line when they do not, so the keys
// stay on a short terminal without scrolling, and a blank line between when
// there is room for it.
func withKeys(c *ctx, lines []string, groups []keyColumn) []string {
	some := false
	for _, g := range groups {
		some = some || len(g.keys) > 0
	}
	if !some {
		return lines
	}
	keys := keyColumns(c, groups, c.w)
	if len(lines)+1+len(keys) > c.bodyHeight() {
		keys = keyRows(c, groups, c.w)
	}
	if len(lines)+1+len(keys) <= c.bodyHeight() {
		lines = append(lines, "")
	}
	return append(lines, keys...)
}

// panelBodyOf draws a detail screen's panels and its keys: the panels that
// have something to say in the grid, then the keys in their groups.
func panelBodyOf(c *ctx, panels []panelSpec, acts []action) []string {
	return withKeys(c, panelGrid(c, nonEmpty(panels, c.w-4), c.w), keyGroupsOf(acts))
}

// whenText says a time plainly: the date, time and offset in the person's zone,
// then how long ago or how soon in words. It is empty for no time, so the row
// that would hold it is left out.
func whenText(c *ctx, ts *timestamppb.Timestamp) string {
	if ts == nil {
		return ""
	}
	t := ts.AsTime()
	return output.Moment(t, c.loc) + " (" + relTime(t, c.now()) + ")"
}

// spanWords says a length of time in words, in the largest unit that keeps it
// whole enough to read: "45 seconds", "5 minutes", "2 hours 30 minutes",
// "3 days". It is empty for no length.
func spanWords(d time.Duration) string {
	switch {
	case d < time.Second:
		return ""
	case d < time.Minute:
		return plural(int(d/time.Second), "second")
	case d < time.Hour:
		return plural(int(d/time.Minute), "minute")
	case d < 48*time.Hour:
		h, m := int(d/time.Hour), int(d%time.Hour/time.Minute)
		if m == 0 || h >= 10 {
			return plural(h, "hour")
		}
		return plural(h, "hour") + " " + plural(m, "minute")
	}
	return plural(int(d/(24*time.Hour)), "day")
}

// madePairs are when a thing was created and last changed, the change left
// out when it is the creation itself, so a row is not said twice.
func madePairs(c *ctx, created, changed *timestamppb.Timestamp) []pair {
	return madePairsAs(c, "Created", created, changed)
}

// madePairsAs is madePairs with the first row named for what its time is, such
// as "Archived".
func madePairsAs(c *ctx, first string, created, changed *timestamppb.Timestamp) []pair {
	ps := []pair{{first, whenText(c, created)}}
	if changed != nil && (created == nil || changed.AsTime().Sub(created.AsTime()) >= time.Minute) {
		ps = append(ps, pair{"Changed", whenText(c, changed)})
	}
	return ps
}

// measureRows draws a bar line and plain rows under one label column: each
// meter as its bar with its numbers under it, then each pair as a label and
// its value, the labels all padded to the widest so the values line up.
func measureRows(c *ctx, meters []meter, ps []pair, inner int) []string {
	ps = present(ps)
	nameW := 0
	for _, m := range meters {
		nameW = max(nameW, width(m.name))
	}
	for _, p := range ps {
		nameW = max(nameW, width(p.label))
	}
	var lines []string
	for _, m := range meters {
		lines = append(lines, meterRows(c, m.name, nameW, m.bar, m.words, m.t, inner)...)
	}
	for _, p := range ps {
		v := clean(p.value)
		if tonedLabel(p.label) {
			v = c.st.state(withDot(v))
		}
		lines = append(lines, labelRow(c, clean(p.label), nameW, v, inner)...)
	}
	return lines
}

// meter is one measure drawn as a bar: its name, the bar (empty when there is
// nothing to measure against), its numbers in words and its tone.
type meter struct {
	name, bar, words string
	t                tone
}

// durationWords is spanWords of a duration the server sent, empty when it sent
// none.
func durationWords(d *durationpb.Duration) string {
	if d == nil {
		return ""
	}
	return spanWords(d.AsDuration())
}

// orWords is v, or the words that say what an empty value means ("the
// server's default", "none"), so a row says something rather than a dash.
func orWords(v, words string) string {
	if strings.TrimSpace(v) == "" || v == "-" {
		return words
	}
	return v
}

// cut starts a new panel of splitPanels at the first row whose label begins
// with at, or with after set at the row after it, for a list whose rows are
// named by what they list; wide gives that panel the whole width, for long
// lists of rows.
type cut struct {
	at, title   string
	after, wide bool
}

// splitPanels groups the labeled rows of an answer into panels: the rows from
// the start under first, then a new panel at each cut, so a preview or a
// result that already says its rows in order reads in groups. A row without a
// label stays with the row before it.
func splitPanels(c *ctx, first string, ps []pair, cuts ...cut) []panelSpec {
	var panels []panelSpec
	cur, title, wide := []pair(nil), first, false
	flush := func() {
		if len(cur) > 0 {
			p := rowsPanel(c, title, cur)
			p.wide = wide
			panels = append(panels, p)
		}
		cur = nil
	}
	var next *cut
	for _, p := range ps {
		if next != nil {
			flush()
			title, wide, next = next.title, next.wide, nil
		}
		for i, k := range cuts {
			if p.label == "" || !strings.HasPrefix(p.label, k.at) || k.title == title {
				continue
			}
			if k.after {
				next = &cuts[i]
				break
			}
			flush()
			title, wide = k.title, k.wide
			break
		}
		cur = append(cur, p)
	}
	flush()
	return panels
}

// splitBy makes a panels function of a detail screen from a function of
// labeled rows and the cuts that group them.
func splitBy(first string, pairs func(c *ctx, ref any) []pair, cuts ...cut) func(c *ctx, ref any) []panelSpec {
	return func(c *ctx, ref any) []panelSpec { return splitPanels(c, first, pairs(c, ref), cuts...) }
}

// listRows draws items one to a line under a bold heading, each hanging under
// itself when it is too long, so a list of callers or events reads down the
// panel; none draws the words for an empty list instead.
func listRows(c *ctx, heading string, items []string, none string) func(inner int) []string {
	return func(inner int) []string {
		if len(items) == 0 && none == "" {
			return nil
		}
		lines := []string{c.st.bold(heading)}
		if len(items) == 0 {
			return append(lines, hangLines("  ", none, inner)...)
		}
		for _, it := range items {
			lines = append(lines, hangLines("  · ", clean(it), inner)...)
		}
		return lines
	}
}
