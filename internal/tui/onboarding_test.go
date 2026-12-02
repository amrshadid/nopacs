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
	r.expect("longer than 4 KiB")
	if r.calls("CreateTenant") != 0 {
		t.Fatal("a tenant was asked for with an address file past the bound")
	}
	for range len(huge) {
		r.key("backspace")
	}
	r.typeText(good)
	r.key("enter")
	if got := r.fake.DatabaseAddress("lab8"); got != address {
		t.Errorf("the address sent is %q, want the file's, trimmed", got)
	}
	for i, f := range r.frames {
		if strings.Contains(f, "hunter3") {
			t.Errorf("frame %d, of %s, shows the database address", i, r.tops[i])
		}
	}
}

// TestStorageAddedThenTested guards the storage flow at three sizes: the
// directory form takes a root, the storage's test opens after with each step,
// and the new row is selected under it; an S3 secret typed is drawn as stars
// on every frame; remove asks for the name.
func TestStorageAddedThenTested(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, addPeers)
		r.key("1", "enter", "o", "a")
		r.expect("Create a storage in lab1", "a directory on the server")
		r.typeText("cold")
		r.key("enter", "enter", "enter")
		r.expect("Add a directory on the server cold", "Root", "Path")
		// The name and kind are the first step's; the second does not offer
		// to change them under a heading that would then be wrong.
		r.refuse("Bucket", "It is", "Name ")
		r.typeText("data")
		r.key("tab")
		r.typeText("lab1/cold")
		r.key("enter")
		r.expect("Test of storage cold", "passed")
		var req v1.CreateStorageRequest
		lastRequest(t, r, "CreateStorage", &req)
		if d := req.GetStorage().GetDirectory(); d.GetRoot() != "data" || d.GetPath() != "lab1/cold" || req.GetStorage().GetName() != "cold" {
			t.Errorf("the storage sent is not what was typed: %v", &req)
		}
		r.key("esc")
		r.expect("Storages of lab1", "cold")
		if sel, ok := r.m.top().(listScreen); ok {
			if row, _ := sel.selected(); row.cells[0] != "cold" {
				t.Errorf("the new storage is not selected: %v", row.cells)
			}
		}
		r.key("a")
		r.typeText("bucket1")
		r.key("tab", "right", "tab", "enter")
		r.expect("Add an S3 bucket bucket1", "Endpoint", "Secret key")
		for range 6 {
			r.key("tab")
		}
		r.typeText("very-secret-words")
		r.expect("*****************")
		r.refuse("very-secret-words")
		r.key("esc", "d")
		r.expect("Delete storage cold")
		r.typeText("cold")
		r.key("enter")
		r.expect("storage cold removed")
		for i, f := range r.frames {
			if strings.Contains(f, "very-secret") {
				t.Errorf("frame %d, of %s, shows the secret key", i, r.tops[i])
			}
		}
	})
}

// TestProfileVersionCheckedThenCreated guards the profile flow at three sizes:
// a document with a problem is checked and the problem shown by its rule,
// nothing stored; a good one is created as the next version, with a key that
// tries it.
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
		r.key("1", "enter", "p", "n")
		r.expect("New profile version in lab1", "research", "[check it only]")
		r.key("tab")
		r.typeText(bad)
		r.key("tab", "tab", "enter")
		r.expect("Check of", "refused")
		if got := r.calls("CreateProfileVersion"); got != 0 {
			t.Errorf("a check stored %d versions", got)
		}
		r.key("esc", "shift+tab", "shift+tab", "ctrl+u")
		r.typeText(good)
		r.key("tab", "tab", "right", "enter")
		r.expect("Profile research version 2", "created", "try it on a file")
		r.key("t")
		r.expect("Try a profile of lab1", "research@2")
	})
}
