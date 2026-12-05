// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// TestNewTenantIsMadeAndSelected guards the new tenant form at three sizes: a
// SQLite tenant sends no address, the new row is selected after; a Postgres
// tenant's address is read from the variable named and never drawn.
func TestNewTenantIsMadeAndSelected(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		// A made-up address whose password the frames are searched for.
		address := "postgres://u:" + "hunter2-not-real" + "@db.example/lab"
		t.Setenv("LAB_DB_ADDRESS", address)
		r := newRig(t, w, h, func(f *fakeserver.Server) { addTenants(f, 2) })
		r.key("1", "n")
		r.expect("New tenant", "$ nopacs tenant create NAME")
		r.typeText("lab9")
		r.key("shift+tab", "enter")
		r.expect("Next steps for lab9", "Add a storage", "Add a receiver", "Give access", "Open the tenant")
		r.key("esc")
		r.expect("tenant lab9 is", "Tenants")
		if sel, ok := r.m.top().(listScreen); !ok {
			t.Fatalf("the tenants list is not on top: %T", r.m.top())
		} else if row, _ := sel.selected(); row.cells[0] != "lab9" {
			t.Errorf("the new tenant is not selected: %v", row.cells)
		}
		r.key("n")
		r.typeText("lab10")
		r.key("tab", "right", "tab")
		r.typeText("LAB_DB_ADDRESS")
		r.key("enter")
		r.expect("Next steps for lab10")
		if got := r.fake.DatabaseAddress("lab10"); got != address {
			t.Errorf("the address sent is %q, want the variable's", got)
		}
		for i, f := range r.frames {
			if strings.Contains(f, "hunter2") {
				t.Errorf("frame %d, of %s, shows the database address", i, r.tops[i])
			}
		}
	})
}

// TestNewTenantAddressFileIsBounded guards the address read from a file: it
// is read with the command line's bound, so a file past 4 KiB is refused with
// its words and nothing is sent, and one within it is sent trimmed and never
// drawn.
func TestNewTenantAddressFileIsBounded(t *testing.T) {
	dir := t.TempDir()
	huge := filepath.Join(dir, "huge.dsn")
	if err := os.WriteFile(huge, []byte(strings.Repeat("x", 5000)), 0o600); err != nil {
		t.Fatal(err)
	}
	good := filepath.Join(dir, "lab.dsn")
	address := "postgres://u:" + "hunter3-not-real" + "@db.example/lab"
	if err := os.WriteFile(good, []byte(address+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := newRig(t, 120, 40, func(f *fakeserver.Server) { addTenants(f, 1) })
	r.key("1", "n")
	r.typeText("lab8")
	r.key("tab", "right", "right", "tab")
	r.typeText(huge)
	r.key("enter")
	r.expectJoined("holds an address longer than 4 KiB")
	if r.calls("CreateTenant") != 0 {
		t.Fatal("a tenant was asked for with an address file past the bound")
	}
	for range len(huge) {
		r.key("backspace")
	}
	r.typeText(good)
	r.key("enter")
	r.expect("Next steps for lab8")
	if got := r.fake.DatabaseAddress("lab8"); got != address {
		t.Errorf("the address sent is %q, want the file's, trimmed", got)
	}
	for i, f := range r.frames {
		if strings.Contains(f, "hunter3") {
			t.Errorf("frame %d, of %s, shows the database address", i, r.tops[i])
		}
	}
}

// TestProfileVersionCheckedThenCreated guards the profile flow at three sizes:
// a document with a problem is checked and the problem shown by its rule,
// nothing stored; a good one is shown against the latest version, then
// stored with its note as the next version only while that version is still
// the latest, with a key that tries it.
func TestProfileVersionCheckedThenCreated(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		dir := t.TempDir()
		good := filepath.Join(dir, "good.json")
		bad := filepath.Join(dir, "bad.json")
		if err := os.WriteFile(good, []byte(`{"bases":["annex-e/basic:2026d"],"dateShiftDays":30}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(bad, []byte(`{"bases":["no-such-base"]}`), 0o600); err != nil {
			t.Fatal(err)
		}
		r := newRig(t, w, h, addPeers)
		r.key("1", "enter", "p", "a")
		r.expect("New profile version in lab1", "research")
		r.key("tab")
		r.typeText(bad)
		r.key("enter")
		r.expect("Check of", "refused")
		if got := r.calls("CreateProfileVersion"); got != 0 {
			t.Errorf("a check stored %d versions", got)
		}
		// A document the server takes is shown as a preview first: the
		// comparison with the latest version, then the note; only then is it
		// stored.
		r.key("esc", "ctrl+u")
		r.typeText(good)
		r.key("enter")
		r.expect("Store research as its next version", "Changes from research@1", "dateShiftDays")
		if got := r.calls("CreateProfileVersion"); got != 0 {
			t.Errorf("the preview stored %d versions", got)
		}
		r.key("s")
		r.expect("Note for research@2")
		r.typeText("shift dates by 30 days")
		r.key("enter")
		r.expect("Profile research version 2", "created", "try it on a sample")
		stored := &v1.CreateProfileVersionRequest{}
		lastRequest(t, r, "CreateProfileVersion", stored)
		if stored.GetNote() != "shift dates by 30 days" || stored.ExpectedLatestVersion == nil || stored.GetExpectedLatestVersion() != 1 {
			t.Errorf("the version was stored with %v", stored)
		}
		r.key("t")
		r.expect("Try a profile of lab1", "research", "2")
	})
}
