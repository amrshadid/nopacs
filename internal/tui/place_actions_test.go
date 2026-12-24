// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"slices"
	"strings"
	"testing"
)

// liveActionsOf opens a place against the fixture server and returns the
// actions its screen offers, as the reference page words them.
func liveActionsOf(t *testing.T, p Place, w, h int) []string {
	t.Helper()
	r := newRig(t, w, h, placeFixture)
	r.exec(openPlace(r.m.c, p, argsFor(p)))
	r.record()
	return screenActions(r.m.top())
}

// TestEveryPlacesActionsAreTheOnesItsScreenOffers guards the actions the
// screens reference page prints for each place: a place that opens a list or a
// detail screen names exactly the actions that screen offers (an action added,
// renamed or removed on a screen without the table following fails here), at
// two terminal sizes, and a place whose screen has none names none.
func TestEveryPlacesActionsAreTheOnesItsScreenOffers(t *testing.T) {
	for _, s := range sizes {
		for _, p := range registry() {
			want := placeKeyTable[p.ID]
			got := liveActionsOf(t, p, s.w, s.h)
			if !slices.Equal(got, want) {
				t.Errorf("%dx%d %s: the screen offers %q, the table says %q", s.w, s.h, p.ID, got, want)
			}
		}
	}
	for id := range placeKeyTable {
		if _, ok := placeByID(id); !ok {
			t.Errorf("the table names %q, which is no place", id)
		}
	}
}

// TestPlacesCarryTheirActions guards the copy of the table each place hands
// to the reference page: Places returns the actions of every place that has
// some, as copies a caller may change.
func TestPlacesCarryTheirActions(t *testing.T) {
	n := 0
	for _, p := range Places() {
		if !slices.Equal(p.Actions, placeKeyTable[p.ID]) {
			t.Errorf("%s: Places gives %q, want %q", p.ID, p.Actions, placeKeyTable[p.ID])
		}
		if len(p.Actions) > 0 {
			n++
			p.Actions[0] = "changed"
		}
	}
	if n == 0 || strings.Contains(strings.Join(placeKeyTable["tenants"], ""), "changed") {
		t.Errorf("%d places carry actions; the table must not share their storage", n)
	}
}
