// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// pathLine is the first line of the frame, the path of the screens open.
func (r *rig) pathLine() string { return strings.Split(r.screen(), "\n")[0] }

// TestBarJumpsToAPlaceByItsWords guards the bar at both sizes: "/" then
// "lab1 sto" offers the storages of lab1 with no request made while typing,
// tab completes the word, enter lands with the path through the tenant, and
// esc goes back to the tenant, not to where the bar was opened.
func TestBarJumpsToAPlaceByItsWords(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, addLab)
		r.key("/")
		asked := r.fake.Requests()
		r.typeText("lab1 sto")
		r.expect("Storages of lab1")
		// "storages" and "add storage" agree as far as "storage".
		r.key("tab")
		r.expect("/ lab1 storage", "Storages of lab1", "add storage to lab1")
		if got := r.fake.Requests(); got != asked {
			t.Errorf("typing in the bar made %d requests, want none", got-asked)
		}
		r.key("enter")
		r.expect("Storages of lab1", "main")
		if got := r.pathLine(); !strings.Contains(strings.ToLower(got), "nopacs › tenants › lab1 › storages") {
			t.Errorf("the path after the jump is %q", got)
		}
		r.key("esc")
		r.expect("Tenant lab1")
		r.key("esc")
		r.expect("Tenants  [")
	})
}

// TestBarOffersActionsAndThings guards the other candidates: an action of a
// tenant by its words ("add storage"), and a thing a list has already shown
// by its name, which opens its own screen through its list.
func TestBarOffersActionsAndThings(t *testing.T) {
	r := newRig(t, 120, 30, addLab)
	r.key("/")
	r.typeText("add sto")
	r.expect("add storage to lab1")
	r.key("esc")
	r.refuse("add storage to lab1")
	// The storages list names its rows; the bar remembers them.
	r.key("1", "enter", "o")
	r.expect("Storages of lab1", "main")
	r.key("esc", "esc", "esc", "/")
	r.typeText("main")
	r.expect("storage main of lab1")
	r.key("enter")
	r.expect("Storage main")
	if got := r.pathLine(); !strings.Contains(strings.ToLower(got), "lab1 › storages") {
		t.Errorf("the path to a thing does not pass through its list: %q", got)
	}
}

// TestBarFiltersAListAsTyped guards the bar over a list: its first offer is
// the filter, the rows narrow with each key, enter keeps the filter, and esc
// in the bar puts back the filter the list had.
func TestBarFiltersAListAsTyped(t *testing.T) {
	r := newRig(t, 100, 40, func(f *fakeserver.Server) { addTenants(f, 30) })
	r.key("1")
	r.expect("Tenants  [30 rows]", "t010")
	r.key("/")
	asked := r.fake.Requests()
	r.typeText("t02")
	r.expect("filter: t02", "matching \"t02\"")
	r.refuse("t010")
	if got := r.fake.Requests(); got != asked {
		t.Errorf("filtering made %d requests, want none", got-asked)
	}
	r.key("esc")
	r.expect("Tenants  [30 rows]", "t010")
	r.key("/")
	r.typeText("t01")
	r.key("enter")
	r.expect("matching \"t01\"", "filter: t01 (esc clears)")
	r.key("esc")
	r.expect("Tenants  [30 rows]")
}

// TestBarCannotLeaveTheSecretScreen guards the one screen a jump must never
// leave: the screen that shows a new key once asks before it is left, so "/"
// opens no bar over it.
func TestBarCannotLeaveTheSecretScreen(t *testing.T) {
	r := newRig(t, 100, 30, func(f *fakeserver.Server) { addTenants(f, 1) })
	makeKey(r, "ci")
	if _, ok := r.m.top().(secretScreen); !ok {
		t.Fatalf("the new key's screen is not on top: %T", r.m.top())
	}
	r.key("/")
	if r.m.bar.open {
		t.Fatal("the bar opened over the secret screen")
	}
	r.typeText("tenants")
	if _, ok := r.m.top().(secretScreen); !ok {
		t.Errorf("typing left the secret screen for %T", r.m.top())
	}
}

// TestBarWithNothingTypedOffersTheLastPlaces guards the bar's first offer:
// the places opened last, newest first, and a word that matches nothing says
// so instead of offering what does not fit.
func TestBarWithNothingTypedOffersTheLastPlaces(t *testing.T) {
	r := newRig(t, 100, 30, addLab)
	r.key("1", "enter", "o", "esc", "c", "esc")
	r.key("/")
	frame := r.screen()
	if i, j := strings.Index(frame, "Patients of lab1"), strings.Index(frame, "Storages of lab1"); i < 0 || j < 0 || i > j {
		t.Errorf("the bar does not offer the last places, newest first:\n%s", frame)
	}
	r.typeText("zzz")
	r.expect("nothing matches")
}

// TestMatchWordsAndComplete guards the bar's matching by itself: each typed
// word begins a different word of the candidate, in any order, and tab makes
// the last word as long as every candidate agrees.
func TestMatchWordsAndComplete(t *testing.T) {
	words := wordsOf("Storages of lab1", "storages")
	for _, typed := range []string{"sto", "lab1 sto", "sto lab", "s o l"} {
		if !matchWords(strings.Fields(typed), words) {
			t.Errorf("%q does not match %v", typed, words)
		}
	}
	for _, typed := range []string{"stox", "lab2", "sto sto sto"} {
		if matchWords(strings.Fields(typed), words) {
			t.Errorf("%q matches %v", typed, words)
		}
	}
	cands := []candidate{{kind: candPlace, words: wordsOf("Storages of lab1")}, {kind: candThing, words: wordsOf("storage main of lab1")}}
	if got := complete("lab1 sto", cands); got != "lab1 storage" {
		t.Errorf("complete = %q, want the common prefix \"lab1 storage\"", got)
	}
}

// TestBarFindsAPlaceByTheWordsPeopleUse guards the other words for a place and
// a place under a thing opened with none named: its form opens and asks which.
func TestBarFindsAPlaceByTheWordsPeopleUse(t *testing.T) {
	r := newRig(t, 110, 40, addLab)
	for typed, want := range map[string]string{
		"create tenant": "new tenant", "new key": "make key", "create storage": "add storage to lab1",
		"switch server": "Contexts", "add grant": "set a role: lab1", "tenant settings": "settings",
		"held files": "Quarantine of lab1", "export audit": "Export the audit log", "back up": "backup", "extend key": "Keys",
	} {
		r.send(keyMsg("/"))
		r.typeText(typed)
		r.expect(want)
		r.send(keyMsg("esc"))
	}
	// The local operator holds no key a package could belong to.
	r.send(keyMsg("/"))
	r.typeText("make package")
	r.refuse("make package: lab1")
	r.send(keyMsg("esc"))
}

// TestBarKeepsThePlaceOfAWordInTheHeading guards a word that is only in the
// heading of the screen open: "key" on a key's screen goes to the keys, and does
// not offer every action of that key first.
func TestBarKeepsThePlaceOfAWordInTheHeading(t *testing.T) {
	r := newRig(t, 110, 40, func(f *fakeserver.Server) { addKeys(f, 1) })
	r.key("2", "enter")
	r.send(keyMsg("/"))
	r.typeText("key")
	if cands := r.m.candidates("key"); len(cands) == 0 || cands[0].kind != candPlace {
		t.Errorf("the first offer for key is not a place: %+v", cands)
	}
	r.expect("Keys")
}
