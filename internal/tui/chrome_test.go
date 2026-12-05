// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"
)

// TestHeaderShowsThePathAndTheServer guards the header at every level of a walk
// into the archive: it starts with NoPACs, lists each screen's name in order,
// and ends at the screen being shown; the path wins, so the server's address
// stands beside it on the home screen only; where the path is too long its
// middle becomes an ellipsis and the nearest parts stay.
func TestHeaderShowsThePathAndTheServer(t *testing.T) {
	r := newRig(t, 140, 40, addLab)
	first := func() string { return strings.Split(r.screen(), "\n")[0] }
	if got := first(); !strings.HasPrefix(got, "NoPACs ") || !strings.Contains(got, "server unknown") || !strings.Contains(got, r.m.c.where) {
		t.Errorf("the header of the home screen: %q", got)
	}
	r.key("enter")
	if got := strings.TrimRight(first(), " "); got != "NoPACs › Tenants" {
		t.Errorf("the header of the tenant list: %q", got)
	}
	r.key("enter", "c", "enter", "enter")
	want := "NoPACs › Tenants › lab1 › catalog › pat-u7ltdkd4 › stu-k9w0p4ra"
	if got := strings.TrimRight(first(), " "); got != want {
		t.Errorf("the header of the series: %q, want %q", got, want)
	}
	r.key("enter")
	if got := first(); !strings.HasSuffix(strings.TrimRight(got, " "), "› ser-f1abc") || strings.Contains(got, r.m.c.where) {
		t.Errorf("the header of the instances: %q", got)
	}
	// On a narrow terminal the middle goes and the nearest parts stay.
	r = newRig(t, 60, 24, addLab)
	r.key("enter", "enter", "c", "enter", "enter", "enter")
	got := strings.Split(r.screen(), "\n")[0]
	if !strings.HasPrefix(got, "NoPACs › … › ") || !strings.Contains(got, "› ser-f1abc") || width(got) > 80 {
		t.Errorf("the narrow header: %q", got)
	}
}

// TestFitPath guards the path cut: whole when it fits, the first part and the
// nearest parts with an ellipsis between when not.
func TestFitPath(t *testing.T) {
	parts := []string{"NoPACs", "Tenants", "lab1", "catalog", "pat-aaaa", "stu-bbbb"}
	if got := fitPath(parts, 80); got != strings.Join(parts, pathSep) {
		t.Errorf("fitPath(80) = %q", got)
	}
	got := fitPath(parts, 40)
	if width(got) > 40 || !strings.HasPrefix(got, "NoPACs › … › ") || !strings.HasSuffix(got, "stu-bbbb") {
		t.Errorf("fitPath(40) = %q", got)
	}
}

// TestFooterFitsTheWidth guards the key hints at 80, 100 and 140 columns: never
// wider than the screen, the keys that matter most (enter, esc) kept when
// others are dropped, "? more" ending a line that had to drop keys, and the
// whole list with "? help" when everything fits.
func TestFooterFitsTheWidth(t *testing.T) {
	for _, w := range []int{80, 100, 140} {
		r := newRig(t, w, 30, addLab)
		r.key("enter", "enter")
		for _, l := range r.lines() {
			if width(l) > w {
				t.Errorf("%d columns: a line is %d wide: %q", w, width(l), l)
			}
		}
		foot := r.lines()[len(r.lines())-1]
		if !strings.Contains(foot, "esc back") {
			t.Errorf("%d columns: the footer lost esc: %q", w, foot)
		}
		if w == 80 && !strings.HasSuffix(foot, "? more") {
			t.Errorf("80 columns: a tenant has more keys than fit and the footer must end in \"? more\": %q", foot)
		}
		if w == 80 && !strings.HasPrefix(foot, "up/down choose") {
			t.Errorf("80 columns: the arrows come first, want up/down choose: %q", foot)
		}
	}
	// A list whose keys almost fit keeps every one of its own and drops only
	// quit, which "? more" then lists.
	r := newRig(t, 80, 24, nil)
	r.key("enter")
	r.expect("up/down move  enter open tenant  / filter  d remove  esc back  q quit  ? more")
	r.refuse("pgup")
}

// TestFitKeys guards the cut of the key hints by itself: priority, order kept,
// the marker, and a screen that takes text getting an ellipsis instead of a
// help key it cannot offer.
func TestFitKeys(t *testing.T) {
	keys := []keyHelp{{"up/down", "move"}, {"enter", "open"}, {"/", "filter"}, {"d", "download"}, {"e", "edit headers"}, {"esc", "back"}}
	if got := fitKeys(keys, 100, true); !strings.HasSuffix(got, "esc back  ? help  q quit") {
		t.Errorf("a wide line: %q", got)
	}
	got := fitKeys(keys, 36, true)
	if width(got) > 36 || !strings.HasSuffix(got, "? more") || !strings.Contains(got, "enter open") || !strings.Contains(got, "esc back") {
		t.Errorf("a narrow line: %q", got)
	}
	if i, j := strings.Index(got, "enter"), strings.Index(got, "esc"); i > j {
		t.Errorf("the order of the screen is not kept: %q", got)
	}
	got = fitKeys(keys, 36, false)
	if width(got) > 36 || !strings.HasSuffix(got, ellipsis) || strings.Contains(got, "?") {
		t.Errorf("a screen taking text: %q", got)
	}
}

// TestCommandHintShowsTheCommandLineWay guards the line above the keys: a screen
// names the command that does the same, with its labels, and a screen with none
// keeps its whole body.
func TestCommandHintShowsTheCommandLineWay(t *testing.T) {
	r := newRig(t, 100, 30, addLab)
	r.expect("$ nopacs tenant list")
	r.key("enter", "enter")
	r.expect("$ nopacs tenant show lab1")
	r.key("c")
	r.expect("$ nopacs catalog patients lab1")
	r.key("enter")
	r.expect("$ nopacs catalog studies lab1 pat-u7ltdkd4")
	r.key("enter")
	r.expect("$ nopacs catalog series lab1 pat-u7ltdkd4 stu-k9w0p4ra")
	r.key("enter")
	r.expect("$ nopacs series show lab1 pat-u7ltdkd4/stu-k9w0p4ra/ser-f1abc --metadata")
	r.key("esc", "esc", "esc", "esc", "S")
	r.expect("$ nopacs tenant status lab1")
}

// TestChoiceLineFitsAndKeepsThePickInView guards a choice among many words on a
// narrow terminal: the line is never wider than the room, the picked word is
// always on it, and arrows say that more words are out of sight.
func TestChoiceLineFitsAndKeepsThePickInView(t *testing.T) {
	parts := []string{" is ", " is exactly ", " is not ", " starts with ", "[contains]", " is one of ", " is present ", " is absent "}
	if got := choiceLine(parts, 4, 100); width(got) > 100 || strings.Contains(got, "›") {
		t.Errorf("a wide line: %q", got)
	}
	for sel := range parts {
		got := choiceLine(parts, sel, 40)
		if width(got) > 40 || !strings.Contains(got, strings.TrimSpace(parts[sel])) {
			t.Errorf("sel %d: %q does not fit 40 cells with the pick in it", sel, got)
		}
	}
	if got := choiceLine(parts, 0, 30); !strings.HasSuffix(got, "›") {
		t.Errorf("no arrow for the words out of sight: %q", got)
	}
}
