// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// TestNumbersAndBars guards the shared formats: counts with thousands
// separators, a percentage bar whose number says what the bar says, and a group
// of bars scaled to the largest with the count beside each, largest first.
func TestNumbersAndBars(t *testing.T) {
	for n, want := range map[int64]string{0: "0", 999: "999", 1000: "1,000", 12345: "12,345", 1234567: "1,234,567", -4321: "-4,321"} {
		if got := num(n); got != want {
			t.Errorf("num(%d) = %q, want %q", n, got, want)
		}
	}
	if got := percentBar(7, 10, 10); got != "███████░░░ 70%" {
		t.Errorf("percentBar(7, 10) = %q", got)
	}
	if got := percentBar(1, 1000, 10); !strings.HasPrefix(got, "█░░░░░░░░░ ") {
		t.Errorf("a small use is drawn as empty: %q", got)
	}
	if got := percentBar(5, 0, 10); got != "" {
		t.Errorf("a bar with no bound: %q", got)
	}
	if got := percentBar(20, 10, 10); got != "██████████ 100%" {
		t.Errorf("a use past its bound: %q", got)
	}
	rows := barRows([]barItem{{"small", 1}, {"large", 4}, {"mid", 2}}, 8)
	want := []string{"large ████████ 4", "mid   ████░░░░ 2", "small ██░░░░░░ 1"}
	if strings.Join(rows, "|") != strings.Join(want, "|") {
		t.Errorf("barRows = %q, want %q", rows, want)
	}
}

// TestStateWordsAreColoredByMeaning guards the colors of states: the leading
// word is colored good, warning or bad, the word itself stays in the text, and
// with emphasis off the text is returned untouched.
func TestStateWordsAreColoredByMeaning(t *testing.T) {
	on, off := styler{on: true}, styler{on: false}
	for _, w := range []string{"ready", "up", "healthy"} {
		if got := on.state(w + " (sqlite)"); got == w+" (sqlite)" || !strings.Contains(got, w) || !strings.HasSuffix(got, " (sqlite)") {
			t.Errorf("state(%q) = %q", w, got)
		}
	}
	if got := on.state("down (address in use)"); got == "down (address in use)" || !strings.Contains(got, "down") {
		t.Errorf("a bad state is not colored: %q", got)
	}
	if got := on.state("starting"); got == "starting" {
		t.Errorf("a warning state is not colored: %q", got)
	}
	if got := on.state("sqlite"); got != "sqlite" {
		t.Errorf("a word that is no state was colored: %q", got)
	}
	if got := off.state("down (x)"); got != "down (x)" {
		t.Errorf("with emphasis off the text changed: %q", got)
	}
}

// TestRelativeTimes guards the words for how far a time is from now.
func TestRelativeTimes(t *testing.T) {
	now := fixedNow
	for d, want := range map[string]string{"-30s": "just now", "2h": "in 2 hours", "-90m": "1 hour ago", "-72h": "3 days ago", "288h": "in 12 days", "1h": "in 1 hour", "-20m": "20 minutes ago"} {
		dur, _ := time.ParseDuration(d)
		if got := relTime(now.Add(dur), now); got != want {
			t.Errorf("relTime(%s) = %q, want %q", d, got, want)
		}
	}
	if got := plural(1, "day"); got != "1 day" {
		t.Errorf("plural(1) = %q", got)
	}
}

// TestStatusDrawsBarsBesideNumbers guards the graphs of the status screen: the
// receptions in progress by step and the storage's use against its capacity,
// each bar with its numbers beside it, readable without color, in panels.
func TestStatusDrawsBarsBesideNumbers(t *testing.T) {
	r := newRig(t, 100, 40, func(f *fakeserver.Server) {
		addLab(f)
		f.SetStatusCounts("lab1", &v1.TenantCounts{Patients: 2, Studies: 3, Series: 5, Instances: 12345,
			ReceptionsInProgress: []*v1.ReceptionStepCount{
				{Step: v1.ReceptionStep_RECEPTION_STEP_RECEIVING, Receptions: 4},
				{Step: v1.ReceptionStep_RECEPTION_STEP_ARCHIVED, Receptions: 1}}})
		f.SetStorageStatus("lab1", "main", func(s *v1.StorageStatus) { s.UsedBytes, s.CapacityBytes = 70<<30, 100<<30 })
	})
	r.key("enter", "enter", "S")
	r.expect("─ Holds ", "Arriving now, receptions by step", "receiving ██████████ 4", "archived  ███░░░░░░░ 1",
		"─ Space ", "███████░░░ 70%", "70.0 GiB of 100.0 GiB", "Instances  12,345", "$ nopacs tenant status lab1")
}

// TestDetailColorsStateLinesOnly guards which lines of a detail screen are
// colored: a state line gets its leading word colored and keeps the word, a
// line about a name does not.
func TestDetailColorsStateLinesOnly(t *testing.T) {
	c := &ctx{w: 80, st: styler{on: true}}
	d := detailScreen{panels: func(c *ctx, _ any) []panelSpec {
		return []panelSpec{rowsPanel(c, "T", []pair{{"State", "ready"}, {"Receiver scanner1", "down (address in use)"}, {"Name", "ready-lab"}})}
	}}
	// The panel's top edge, its three rows, its bottom edge.
	lines := d.lines(c)
	if len(lines) != 5 || !strings.Contains(lines[1], "\x1b[") || !strings.Contains(lines[1], "ready") || !strings.Contains(lines[2], "\x1b[") {
		t.Errorf("the state lines are not colored: %q", lines)
	}
	name := strings.SplitN(lines[3], "ready-lab", 2)
	if len(name) != 2 || strings.Contains(strings.TrimSuffix(name[1], "│"), "\x1b") {
		t.Errorf("a name line was colored as a state: %q", lines[3])
	}
}
