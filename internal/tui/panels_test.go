// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// dashSizes are the terminals the dashboards are drawn at in these tests: the
// smallest the program serves well, a middle one and a wide one.
var dashSizes = []struct{ w, h int }{{80, 24}, {100, 30}, {140, 40}}

// forDashSizes runs a test body at each of dashSizes.
func forDashSizes(t *testing.T, body func(t *testing.T, w, h int)) {
	t.Helper()
	for _, s := range dashSizes {
		t.Run(fmt.Sprintf("%dx%d", s.w, s.h), func(t *testing.T) { body(t, s.w, s.h) })
	}
}

// lineWith is the first line of a frame that holds every text, or "".
func lineWith(frame string, texts ...string) string {
	for _, l := range strings.Split(frame, "\n") {
		all := true
		for _, t := range texts {
			all = all && strings.Contains(l, t)
		}
		if all {
			return l
		}
	}
	return ""
}

// TestTenantScreenIsADashboard guards the tenant's screen at three sizes: its
// state on one line, then the Holds, Space, Nodes and Waiting panels, two side
// by side from 78 columns, each storage as a bar with its numbers, the nodes
// with their state, AE title and port, what waits with the key to press, and
// the keys in their groups, every line within the width (the rig checks each
// frame) and the old "of no bound" wording gone.
func TestTenantScreenIsADashboard(t *testing.T) {
	forDashSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, func(f *fakeserver.Server) {
			addPeers(f)
			f.SetStorageStatus("lab1", "main", func(s *v1.StorageStatus) { s.UsedBytes, s.CapacityBytes = 30<<30, 100<<30 })
		})
		r.key("1", "enter")
		r.expect("Tenant lab1", "● ready · sqlite database", "─ Holds ", "─ Space ", "─ Nodes ", "─ Waiting ",
			"Instances  12,345", "main   ███░░░░░░░ 30%", "30.0 GiB of 100.0 GiB",
			"in  scanner1", "out pacs1", "● up",
			"1 file(s) in quarantine", "quarantine below", "Explore", "catalog", "Data out", "senders")
		if h >= tallTenantHeight {
			r.expect("AE NOPACS, port 11199")
		}
		r.refuse("of no bound", "Holds:", "Storage main:")
		frame := r.screen()
		if side := lineWith(frame, "─ Holds ", "─ Space "); side == "" {
			t.Errorf("at %d columns Holds and Space do not stand side by side:\n%s", w, frame)
		}
		if lines := strings.Split(frame, "\n"); len(lines) != h {
			t.Errorf("the frame has %d lines for %d rows", len(lines), h)
		}
	})
}

// TestTenantScreenSaysNoQuotaAndWhenNothingWaits guards the wording of a tenant
// with no quota and nothing waiting: "no quota set" with what is counted, and a
// Waiting panel that says so, never an empty panel.
func TestTenantScreenSaysNoQuotaAndWhenNothingWaits(t *testing.T) {
	r := newRig(t, 120, 40, func(f *fakeserver.Server) {
		f.AddTenant(&v1.Tenant{Name: "t000", DatabaseType: v1.DatabaseType_DATABASE_TYPE_SQLITE, State: v1.TenantState_TENANT_STATE_READY,
			CreateTime: timestamp(-5), Quota: &v1.TenantQuota{UsedBytes: 2048, UsedInstances: 3}})
	})
	r.key("enter", "enter")
	r.expect("Quota  no quota set (2.0 KiB, 3 instances counted)", "no file held in quarantine", "nothing else waits for a decision",
		"no receiver or sender yet: choose nodes below")
}

// TestPanelsStackOnANarrowTerminal guards the grid below 78 columns: the
// panels stand one under the other, the whole width, and none is cut.
func TestPanelsStackOnANarrowTerminal(t *testing.T) {
	c := &ctx{w: 70, h: 40}
	st := &v1.TenantStatus{Counts: &v1.TenantCounts{Patients: 1, Instances: 9}, Storages: []*v1.StorageStatus{{Storage: "main", UsedBytes: 1 << 30, CapacityBytes: 4 << 30}}}
	lines := panelGrid(c, []panelSpec{holdsPanel(c, st), spacePanel(c, st, nil, false)}, c.w)
	frame := strings.Join(lines, "\n")
	if lineWith(frame, "─ Holds ", "─ Space ") != "" {
		t.Errorf("at 70 columns the panels stand side by side:\n%s", frame)
	}
	for _, want := range []string{"─ Holds ", "─ Space ", "███░░░░░░░ 25%", "1.0 GiB of 4.0 GiB"} {
		if !strings.Contains(frame, want) {
			t.Errorf("the stacked panels do not show %q:\n%s", want, frame)
		}
	}
	for _, l := range lines {
		if width(l) > c.w {
			t.Errorf("a line is %d cells wide on %d columns: %q", width(l), c.w, l)
		}
	}
}

// TestPanelWrapsUnderItsLabel guards a value too long for its panel: it wraps
// under itself, never back to the panel's edge, and never past the border.
func TestPanelWrapsUnderItsLabel(t *testing.T) {
	c := &ctx{w: 80, h: 24}
	p := panelSpec{title: "Space", lines: func(inner int) []string {
		return labelRow(c, "Quota", 5, "no quota set (900.0 MiB, 1,234,567 instances counted) and more words to wrap", inner)
	}}
	lines := panelLines(c, 40, p, 0)
	if len(lines) < 4 {
		t.Fatalf("the long value did not wrap:\n%s", strings.Join(lines, "\n"))
	}
	if !strings.HasPrefix(lines[2], "│        ") {
		t.Errorf("the second line of the value is not under the first: %q", lines[2])
	}
	for _, l := range lines {
		if width(l) != 40 {
			t.Errorf("a panel line is %d cells, want 40: %q", width(l), l)
		}
	}
}

// TestSelectedRowIsACard guards the pane of a list without one of its own: the
// selected row's cells as aligned labels and values in a card titled with the
// row's name; on a terminal too short for the border, the rows alone.
func TestSelectedRowIsACard(t *testing.T) {
	r := newRig(t, 120, 40, func(f *fakeserver.Server) { addTenants(f, 2) })
	r.key("enter")
	r.expect("┌─ t000 ", "│ Name      t000", "│ Database  sqlite", "│ State     ● ready", "│ Created   2026-11-17")
	r.refuse("name: t000 db:")

	c := &ctx{w: 80, h: 24}
	ps := []pair{{"Name", "t000"}, {"State", "ready"}}
	if got := paneCard(c, 3, "t000", ps); len(got) != 3 || strings.Contains(strings.Join(got, ""), "┌") {
		t.Errorf("with room for 3 lines the pane is %q; want the title and the rows without a border", got)
	}
	if got := paneCard(c, 4, "t000", ps); len(got) != 4 || !strings.HasPrefix(got[0], "┌─ t000 ") {
		t.Errorf("with room for 4 lines the pane is %q; want the card", got)
	}
}

// TestStorageListCardShowsTheSpaceBar guards the storages list's card and the
// storage's screen: the space as a bar against what is used and free when no
// capacity is set, with the numbers beside it.
func TestStorageListCardShowsTheSpaceBar(t *testing.T) {
	r := newRig(t, 120, 40, func(f *fakeserver.Server) {
		addTenants(f, 1)
		f.CreateStorage("t000", &v1.Storage{Name: "main"})
		f.SetStorageStatus("t000", "main", func(s *v1.StorageStatus) {
			free := int64(3 << 30)
			s.UsedBytes, s.FreeBytes = 1<<30, &free
		})
	})
	r.key("enter", "enter", "o")
	r.expect("┌─ main ", "Space     ███░░░░░░░ 25%  1.0 GiB used, 3.0 GiB free", "Capacity  no limit")
	r.key("enter")
	r.expect("Storage main", "─ Space ", "███░░░░░░░ 25%", "1.0 GiB used, 3.0 GiB free")
}

// TestPercentBarNeverRoundsToNothingOrAll guards the number beside a bar: a
// little used is "<1%", not "0%", and nearly all is ">99%", not "100%".
func TestPercentBarNeverRoundsToNothingOrAll(t *testing.T) {
	if got := percentBar(43<<10, 224<<30, 10); got != "█░░░░░░░░░ <1%" {
		t.Errorf("percentBar(43 KiB of 224 GiB) = %q", got)
	}
	if got := percentBar(999_999, 1_000_000, 10); got != "██████████ >99%" {
		t.Errorf("percentBar(999999 of 1000000) = %q", got)
	}
	if got := percentBar(0, 10, 10); got != "░░░░░░░░░░ 0%" {
		t.Errorf("percentBar(0 of 10) = %q", got)
	}
}

// TestKeysFitAShortTerminal guards the keys of the tenant's screen: in headed
// columns when the terminal is tall enough, one group to a line when it is
// not, so the last group is still on a 24-line screen without scrolling.
func TestKeysFitAShortTerminal(t *testing.T) {
	r := newRig(t, 80, 24, addLab)
	r.key("enter", "enter")
	// The selected place stands behind the marker; the others keep its room.
	r.expect("Admin          grants", "Explore      › catalog   nodes   search")
	r = newRig(t, 140, 40, addLab)
	r.key("enter", "enter")
	if lineWith(r.screen(), "Explore", "Data in", "Admin") == "" {
		t.Errorf("at 140 by 40 the key groups are not headed columns:\n%s", r.screen())
	}
	r.expect("─────────")
}

// TestWaitingPanelColorsWhatWaits guards the dots of the Waiting panel with
// emphasis on: orange for files held, green when nothing waits; the words stay
// beside each dot, so it reads without color too.
func TestWaitingPanelColorsWhatWaits(t *testing.T) {
	c := &ctx{w: 100, h: 30, st: styler{on: true}}
	held := waitingPanel(c, &v1.TenantStatus{Counts: &v1.TenantCounts{QuarantinedFiles: 2, QuarantinedBytes: 10}}, nil, noKeys).lines(60)
	if !strings.Contains(held[0], c.st.warn(dotOn)) || !strings.Contains(held[0], "2 file(s) in quarantine") {
		t.Errorf("files held have no orange dot beside their words: %q", held[0])
	}
	calm := waitingPanel(c, &v1.TenantStatus{Counts: &v1.TenantCounts{}}, nil, noKeys).lines(60)
	if !strings.Contains(calm[0], c.st.good(dotOn)) || !strings.Contains(strings.Join(calm, "\n"), "nothing else waits") {
		t.Errorf("a tenant with nothing waiting has no green dot or no words: %q", calm)
	}
}

// TestStatusIsADashboard guards the status screen's panels at three sizes:
// Holds, Flow, Space with the storage's facts, Nodes, and Waiting, within the
// width.
func TestStatusIsADashboard(t *testing.T) {
	forDashSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, addPeers)
		r.key("1", "enter", "S")
		r.expect("Status of lab1", "Database  ● ready", "─ Holds ", "─ Flow ", "Received", "─ Space ", "online tier")
		r.key("end")
		r.expect("─ Waiting ")
	})
}

// TestFramesFillTheTerminal guards what a screen hands the renderer: exactly
// one line per row of the terminal, none wider than it, on the home screen,
// a list and the dashboards. The renderer compares whole frames, so a frame
// one line short would leave the line under it from the screen before.
func TestFramesFillTheTerminal(t *testing.T) {
	forDashSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, addPeers)
		for _, step := range [][]string{nil, {"1"}, {"enter"}, {"t"}, {"esc", "esc", "esc", "2"}} {
			r.key(step...)
			lines := strings.Split(r.m.View().Content, "\n")
			if len(lines) != h {
				t.Errorf("after %v the frame has %d lines for %d rows", step, len(lines), h)
			}
			for _, l := range lines {
				if width(l) > w {
					t.Errorf("after %v a line is %d cells wide for %d columns: %q", step, width(l), w, l)
				}
			}
		}
	})
}

// TestReplicaScreenDrawsItsStepAsABar guards a replica's screen: the series in
// step as a bar out of all it should hold, with the numbers beside it.
func TestReplicaScreenDrawsItsStepAsABar(t *testing.T) {
	c := &ctx{w: 100, h: 30}
	ps := replicaPairs(c, &v1.ReplicaStatus{Replica: "copy", Primary: "main", SeriesInStep: 3, SeriesPending: 1})
	got := ""
	for _, p := range ps {
		if p.label == "In step" {
			got = p.value
		}
	}
	if got != "████████░░ 75%  3 of 4 series" {
		t.Errorf("the replica's step is %q", got)
	}
}

// TestEveryTimeIsWrittenInTheOneLayout guards the way times read on screen:
// a list cell, an audit row and a detail panel all show the date, the time to
// the second and the offset from UTC, in the person's zone, so a time copied
// from one screen matches the same time on another and on the command line.
func TestEveryTimeIsWrittenInTheOneLayout(t *testing.T) {
	ts := timestamppb.New(time.Date(2026, 11, 17, 12, 0, 5, 0, time.UTC))
	const want = "2026-11-17 15:00:05 +03:00"
	c := &ctx{loc: zone, now: func() time.Time { return fixedNow }}
	for name, got := range map[string]string{
		"list cell":   listTime(ts, zone),
		"audit row":   auditTime(ts, zone),
		"detail time": strings.SplitN(whenText(c, ts), " (", 2)[0],
	} {
		if got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
	if got := listTime(nil, zone); got != "-" {
		t.Errorf("no time is %q, want -", got)
	}
}
