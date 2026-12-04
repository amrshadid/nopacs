// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// TestBarOpenedBeforeTheSecretArrivesIsClosed guards the jump bar: one opened
// while a key is being made would take the next keys and jump away from the
// secret unasked, so the secret's screen closes it as it arrives.
func TestBarOpenedBeforeTheSecretArrivesIsClosed(t *testing.T) {
	r := newRig(t, 120, 40, nil)
	r.key("/")
	if !r.m.bar.open {
		t.Fatal("the bar did not open")
	}
	r.send(pushMsg{s: newSecretScreen(r.m.c, &v1.Key{Id: "k00000000009", Holder: "ci"}, newSecret(testSecret))})
	if r.m.bar.open {
		t.Error("the bar is still open over the secret")
	}
	r.key("o", "t")
	if _, ok := r.m.top().(secretScreen); !ok {
		t.Errorf("typed keys left the secret's screen for %T", r.m.top())
	}
}

// TestResizeNeitherHidesNorLeaksTheSecret guards the secret's screen across
// a change of the terminal's size: narrow, wide and back it is the top
// screen, and it is drawn only where the width holds it whole or cut, never
// as a frame of another screen with the secret in it.
func TestResizeNeitherHidesNorLeaksTheSecret(t *testing.T) {
	r := newRig(t, 120, 40, nil)
	r.send(pushMsg{s: newSecretScreen(r.m.c, &v1.Key{Id: "k00000000009", Holder: "ci"}, newSecret(testSecret))})
	r.expect(testSecret)
	for _, sz := range [][2]int{{40, 12}, {200, 60}, {80, 24}, {120, 40}} {
		r.send(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		if _, ok := r.m.top().(secretScreen); !ok {
			t.Fatalf("after a resize to %v the top screen is %T", sz, r.m.top())
		}
	}
	r.expect(testSecret, "only time")
	for i, f := range r.frames {
		if strings.Contains(f, testSecret) && r.tops[i] != "tui.secretScreen" {
			t.Errorf("frame %d, of %s, shows the secret", i, r.tops[i])
		}
	}
}

// TestKeyActionsAreHiddenFromWhoMayNotUseThem guards the keys of the key
// screens: a reader sees no key to make, and a masked key is offered no
// webhook or key making of a person's.
func TestKeyActionsAreHiddenFromWhoMayNotUseThem(t *testing.T) {
	r := newKeyRig(t, 120, 40, []keyGrant{{tenant: "lab1", role: v1.Role_ROLE_READER}}, func(f *fakeserver.Server) { addPeers(f) })
	r.key("1", "enter", "W")
	r.refuse("a add")
	r.key("a")
	r.refuse("Add a webhook to lab1")
}

// TestKeySummaryCancelSendsNothing guards the summary before a key is made:
// the cancel item and esc both go back without a call.
func TestKeySummaryCancelSendsNothing(t *testing.T) {
	for _, name := range []string{"cancel", "esc"} {
		r := newRig(t, 120, 40, func(f *fakeserver.Server) { addTenants(f, 1) })
		r.key("2", "a")
		r.put(lblKeyHolder, "ci")
		r.submit()
		r.expect("Nothing is made yet")
		if name == "esc" {
			r.key("esc")
		} else {
			r.key("down", "down", "down", "down", "enter")
		}
		if got := r.calls("CreateKey"); got != 0 {
			t.Errorf("%s: %d CreateKey calls", name, got)
		}
		r.refuse("Nothing is made yet")
	}
}
