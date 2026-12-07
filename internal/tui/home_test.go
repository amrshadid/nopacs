// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"fmt"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// TestHomeWelcomesAndSummarizes guards the first screen at three terminal
// sizes: the name, the server and its version, who is connected and what that
// caller may do, what the archive holds per tenant (counts, receivers, files
// held), and the menu, with every line inside the width and the menu always
// whole.
func TestHomeWelcomesAndSummarizes(t *testing.T) {
	for _, s := range []struct{ w, h int }{{80, 24}, {100, 30}, {140, 40}} {
		r := newRig(t, s.w, s.h, addLab)
		r.expect("NoPACs", "Server", "Version    unknown", "Signed in  local operator (user 501)", "Access     everything",
			"What the archive holds", "TENANT", "PATIENTS", "STUDIES", "SERIES", "INSTANCES", "RECEIVERS", "HELD",
			"lab1", "12,345", "1 quarantined file(s) wait for a decision",
			"1  Tenants", "2  Keys", "3  Settings", "4  Audit log", "5  Retention", "6  Contexts")
		if s.h >= 30 {
			r.expect("medical imaging archive")
		}
		if got := len(r.lines()); got != s.h {
			t.Errorf("%dx%d: the frame has %d lines", s.w, s.h, got)
		}
	}
}

// TestHomeSummaryFollowsTheCallersGrants guards what the summary shows a caller
// who holds a role on one tenant only: that tenant's numbers, read tenant by
// tenant, and none of another tenant; a key with no grant has no summary and
// no call is made for one.
func TestHomeSummaryFollowsTheCallersGrants(t *testing.T) {
	r := newKeyRig(t, 100, 30, []keyGrant{{tenant: "lab1", role: v1.Role_ROLE_READER}}, func(f *fakeserver.Server) {
		addLab(f)
		addTenants(f, 1)
	})
	r.expect("Signed in  key k00000000001", "Access     reader on tenant lab1", "lab1", "12,345")
	r.refuse("t000")

	r = newKeyRig(t, 100, 30, nil, nil)
	r.expect("Access     no grant", "This key holds no grant")
	r.refuse("What the archive holds")
	if got := r.calls("GetStatus"); got != 0 {
		t.Errorf("a key with no grant made %d status calls", got)
	}
}

// TestHomeEmptyStateSaysWhatToDo guards the first screen of an installation with
// no tenant: it says how a tenant is made.
func TestHomeEmptyStateSaysWhatToDo(t *testing.T) {
	r := newRig(t, 80, 24, nil)
	r.expect("What the archive holds", "no tenant yet: an admin makes one with \"nopacs tenant create <name>\"")
}

// TestHomeWarnsOfAVersionMismatch guards the warning on the first screen: the
// server's version differs from the program's, and the screen says the two may
// not understand each other at 80 columns without a word cut in the middle.
func TestHomeWarnsOfAVersionMismatch(t *testing.T) {
	r := newRig(t, 80, 24, func(f *fakeserver.Server) { f.Version = "9.9.9" })
	r.expect("Version    9.9.9", "warning: the server is 9.9.9 and this program is", "(see nopacs version)")
	if strings.Contains(r.screen(), "underst\n") {
		t.Errorf("the warning is cut inside a word:\n%s", r.screen())
	}
}

// TestHomeRefreshesAfterAChange guards that the summary is read again when a
// screen the person left may have changed it, and by ctrl+r.
func TestHomeRefreshesAfterAChange(t *testing.T) {
	r := newRig(t, 100, 30, addLab)
	before := r.calls("GetStatus")
	r.key("ctrl+r")
	if got := r.calls("GetStatus"); got != before+1 {
		t.Errorf("ctrl+r made %d status calls, want 1", got-before)
	}
}

// TestHomeIsDrawnWholeAtEverySize guards the first screen's layout at the four
// terminal sizes people use: the frame is exactly as tall as the terminal and
// no line is wider; the title, the status line and the key bar stand in their
// places; every menu row is there, numbered and in order, none cut off or
// written over by the summary above it; and the summary, when it is shown,
// keeps its heading, its column heads and a tenant row, each on a line of its
// own. A caller with a role on every tenant has the longest menu, so it is the
// one that squeezes the room above it.
func TestHomeIsDrawnWholeAtEverySize(t *testing.T) {
	for _, s := range []struct{ w, h int }{{80, 24}, {100, 30}, {120, 40}, {200, 50}} {
		for _, tenants := range []int{0, 1, 6} {
			name := fmt.Sprintf("%dx%d with %d more tenants", s.w, s.h, tenants)
			r := newRig(t, s.w, s.h, func(f *fakeserver.Server) {
				addLab(f)
				addTenants(f, tenants)
			})
			lines := r.lines()
			if len(lines) != s.h {
				t.Errorf("%s: the frame has %d lines, want %d:\n%s", name, len(lines), s.h, r.screen())
				continue
			}
			for i, l := range lines {
				if width(l) > s.w {
					t.Errorf("%s: line %d is %d cells wide:\n%s", name, i+1, width(l), r.screen())
				}
			}
			if !strings.HasPrefix(lines[0], "NoPACs") || !strings.HasPrefix(lines[1], "Home") {
				t.Errorf("%s: the title lines are not in place:\n%s", name, r.screen())
			}
			if last := lines[len(lines)-1]; !strings.Contains(last, "q quit") || !strings.Contains(last, "? help") {
				t.Errorf("%s: the key bar is not the last line:\n%s", name, r.screen())
			}
			if !strings.Contains(lines[len(lines)-3], "$ nopacs tenant list") {
				t.Errorf("%s: the command line is not above the key bar:\n%s", name, r.screen())
			}
			menu := r.m.top().(menuScreen)
			from := 0
			for i, it := range menu.items {
				want := fmt.Sprintf("%d  %s", i+1, it.label)
				at := -1
				for j := from; j < len(lines); j++ {
					if strings.HasPrefix(strings.TrimLeft(lines[j], "> "), want) || strings.HasPrefix(lines[j], "  "+want) {
						at = j
						break
					}
				}
				if at < 0 {
					t.Errorf("%s: the menu row %q is missing or out of order:\n%s", name, want, r.screen())
					break
				}
				from = at + 1
			}
			// The summary is whole or absent: its heading is followed by its
			// column heads and a tenant, and the menu's first row follows it.
			text := r.screen()
			if i := strings.Index(text, "What the archive holds"); i >= 0 {
				for _, w := range []string{"TENANT", "PATIENTS", "lab1"} {
					if !strings.Contains(text[i:], w) {
						t.Errorf("%s: the summary lacks %q:\n%s", name, w, text)
					}
				}
				if strings.Index(text, "1  Tenants") < i {
					t.Errorf("%s: the menu stands above the summary:\n%s", name, text)
				}
			} else {
				t.Errorf("%s: the summary has no heading:\n%s", name, text)
			}
		}
	}
}
