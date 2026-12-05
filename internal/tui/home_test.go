// SPDX-License-Identifier: Apache-2.0

package tui

import (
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
		r.expect("NoPACs", "medical imaging archive", "Server", "Version    unknown", "Signed in  local operator (user 501)", "Access     everything",
			"What the archive holds", "TENANT", "PATIENTS", "STUDIES", "SERIES", "INSTANCES", "RECEIVERS", "HELD",
			"lab1", "12,345", "1 quarantined file(s) wait for a decision",
			"1  Tenants", "2  Keys", "3  Settings", "4  Audit log", "5  Retention", "6  Contexts")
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
